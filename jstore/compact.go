package jstore

import (
	"errors"
	"io"
	"os"
)

// compactGroup es cuántos registros copia Compact por turno de escritura: entre turnos, los comandos siguen.
const compactGroup = 1_000

// compact deja solo la última versión de cada id: sella el .segment en curso y copia lo vigente de cada sellado al
// final; con prune descarta los .recycle sellados y deja sus Ref como hueco. Con Retain solo toca los sellados cuyos
// registros tienen todos Op menor que el piso, y antes de tocar nada sube Gone. Al final recupera el espacio libre de
// los índices ordenados que pasan del doble de lo que usan.
func (s *Store) compact(prune bool) error {
	s.compactMu.Lock()
	defer s.compactMu.Unlock()
	sealedSeg, sealedRec, sealOp, err := s.seal(prune)
	if err != nil {
		return err
	}
	if !prune {
		sealedRec = nil
	}
	if sealedSeg, sealedRec, err = s.belowRetain(sealedSeg, sealedRec, sealOp); err != nil {
		return err
	}
	for _, n := range sealedSeg {
		if err := s.compactSegment(uint32(n)); err != nil {
			return err
		}
	}
	for _, n := range sealedRec {
		if err := s.pruneRecycle(uint32(n)); err != nil {
			return err
		}
	}
	return s.shrinkIndexes()
}

/**
* belowRetain deja de los sellados solo los que Compact puede tocar y sube Gone (en el .state) antes de tocarlos: sin
* Retain, todos y Gone pasa de sealOp; con Retain, los que tienen todos sus Op por debajo del piso (leyendo sus
* encabezados) y Gone pasa del Op mayor de ellos. Así todo registro con Op >= Gone sigue en su lugar.
* @param segs, recs []uint64: los sellados (recs vacío sin prune)
* @param sealOp uint64: el NextOp al sellar (ningún sellado tiene uno mayor)
* @return []uint64, []uint64, error
**/
func (s *Store) belowRetain(segs, recs []uint64, sealOp uint64) ([]uint64, []uint64, error) {
	if len(segs)+len(recs) == 0 {
		return segs, recs, nil
	}
	gone := sealOp + 1
	if s.retain != 0 {
		gone = 0
		var err error
		if segs, gone, err = s.filterBelow(segs, s.paths.segment, gone); err != nil {
			return nil, nil, err
		}
		if recs, gone, err = s.filterBelow(recs, s.paths.recycle, gone); err != nil {
			return nil, nil, err
		}
	}
	return segs, recs, s.raiseGone(gone)
}

// filterBelow deja los archivos cuyo Op mayor es menor que el piso de Retain y da el Gone que exigen (top crece).
func (s *Store) filterBelow(nums []uint64, path func(uint32) string, top uint64) ([]uint64, uint64, error) {
	out := []uint64{}
	for _, n := range nums {
		op, ok, err := maxOpOf(path(uint32(n)))
		if err != nil {
			return nil, 0, err
		}
		if ok && op < s.retain {
			out = append(out, n)
			top = max(top, op+1)
		}
	}
	return out, top, nil
}

// raiseGone sube Gone y lo guarda en el .state.
func (s *Store) raiseGone(gone uint64) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if gone <= s.gone.Load() {
		return nil
	}
	s.gone.Store(gone)
	return s.writeState(s.st.LimitID, s.w.st.LimitOp)
}

// seal asegura lo pendiente, abre un .segment (y con prune un .recycle) nuevo y da los sellados y el NextOp.
func (s *Store) seal(prune bool) (segs, recs []uint64, sealOp uint64, err error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return nil, nil, 0, err
	}
	if err := s.settle(); err != nil {
		return nil, nil, 0, err
	}
	sealOp = s.w.st.NextOp
	if s.st.SegmentEnd > 0 {
		s.st.Segment, s.st.SegmentEnd = s.st.Segment+1, 0
	}
	if prune && s.st.RecycleEnd > 0 {
		s.st.Recycle, s.st.RecycleEnd = s.st.Recycle+1, 0
	}
	if segs, err = s.sealed(extSegment, s.st.Segment); err != nil {
		return nil, nil, 0, err
	}
	recs, err = s.sealed(extRecycle, s.st.Recycle)
	return segs, recs, sealOp, err
}

// sealed da los archivos de datos con número menor que el en curso.
func (s *Store) sealed(ext string, current uint32) ([]uint64, error) {
	all, err := s.paths.numbers(dataDir, ext)
	if err != nil {
		return nil, err
	}
	out := []uint64{}
	for _, n := range all {
		if n < uint64(current) {
			out = append(out, n)
		}
	}
	return out, nil
}

// compactSegment copia los registros vigentes de un .segment sellado al final del en curso, por grupos; cada copia es
// durable antes que su Ref, y los Ref antes de borrar el archivo.
func (s *Store) compactSegment(n uint32) error {
	path := s.paths.segment(n)
	var off int64
	for {
		next, done, err := s.copyGroup(path, n, off)
		if err != nil {
			return err
		}
		if done {
			break
		}
		off = next
	}
	return s.drop(path)
}

// copyGroup copia hasta compactGroup registros desde off, en un turno de escritura; done al llegar al final.
func (s *Store) copyGroup(path string, n uint32, off int64) (int64, bool, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return 0, false, err
	}
	src, err := s.file(path, false)
	if err != nil {
		return 0, false, err
	}
	type moved struct {
		id  ID
		ref Ref
	}
	group := []moved{}
	done := false
	for range compactGroup {
		rec, buf, err := scanAt(src, off)
		if err != nil {
			if err = atEnd(src, off); err != nil {
				return 0, false, err
			}
			done = true
			break
		}
		at := off
		off += int64(len(buf))
		ref, err := s.refs.one(rec.ID)
		if err != nil {
			return 0, false, err
		}
		if ref.File != FileSegment || ref.Segment != n || int64(ref.Offset) != at || !ref.active() {
			continue
		}
		if s.st.SegmentEnd > 0 && s.st.SegmentEnd+int64(len(buf)) > s.segSize {
			s.st.Segment, s.st.SegmentEnd = s.st.Segment+1, 0
		}
		ref.Segment, ref.Offset = s.st.Segment, uint32(s.st.SegmentEnd)
		dst, err := s.file(s.paths.segment(ref.Segment), true)
		if err != nil {
			return 0, false, err
		}
		if _, err := dst.WriteAt(buf, s.st.SegmentEnd); err != nil {
			return 0, false, err
		}
		s.markDirty(dst.Name())
		s.st.SegmentEnd += int64(len(buf))
		group = append(group, moved{rec.ID, ref})
	}
	if err := s.settle(); err != nil {
		return 0, false, err
	}
	for _, m := range group {
		if err := s.refs.put(m.id, m.ref); err != nil {
			return 0, false, err
		}
	}
	return off, done, nil
}

// pruneRecycle deja como hueco los Ref que apuntan a un .recycle sellado y lo borra.
func (s *Store) pruneRecycle(n uint32) error {
	path := s.paths.recycle(n)
	var off int64
	for done := false; !done; {
		s.w.mu.Lock()
		src, err := s.file(path, false)
		for i := 0; err == nil && i < compactGroup; i++ {
			rec, buf, serr := scanAt(src, off)
			if serr != nil {
				err, done = atEnd(src, off), true
				break
			}
			ref, rerr := s.refs.one(rec.ID)
			if rerr == nil && ref.File == FileRecycle && ref.Segment == n && int64(ref.Offset) == off {
				rerr = s.refs.put(rec.ID, Ref{})
			}
			err = rerr
			off += int64(len(buf))
		}
		s.w.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return s.drop(path)
}

// drop asegura el .ref y borra un archivo de datos que ya nadie referencia; con fotos abiertas lo borra del directorio
// pero lo deja abierto para ellas (snapRegistry.hold).
func (s *Store) drop(path string) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.refs.f.Sync(); err != nil {
		return err
	}
	if s.w.snaps.hold(s, path) { // una foto abierta pudo ver algo suyo: queda abierto hasta que se cierre
		return syncDir(s.paths.dir(dataDir))
	}
	s.forget(path)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.forget(path) // un lector pudo abrirlo otra vez entre forget y Remove
	return syncDir(s.paths.dir(dataDir))
}

// atEnd responde ErrCorrupt si off no es el final del archivo: un sellado con una zona rota pide Doctor, no se borra.
func atEnd(f *os.File, off int64) error {
	n, err := sizeOf(f)
	if err != nil {
		return err
	}
	if off < n {
		return ErrCorrupt
	}
	return nil
}

// errEnd: no hay un registro válido en esa posición (fin del archivo o zona rota).
var errEnd = errors.New("jstore: sin registro")

// scanAt lee el registro completo (encabezado y datos) que empieza en off y lo verifica.
func scanAt(f *os.File, off int64) (record, []byte, error) {
	var hdr [recordHeader]byte
	if _, err := f.ReadAt(hdr[:], off); err != nil {
		return record{}, nil, errEnd
	}
	rec, ok := decodeHeader(hdr[:])
	if !ok {
		return record{}, nil, errEnd
	}
	buf := make([]byte, size(nil)+int64(rec.Length))
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return record{}, nil, err
	} else if err != nil {
		return record{}, nil, errEnd
	}
	if checksum(buf[recordHeader:]) != rec.DataCRC {
		return record{}, nil, errEnd
	}
	return rec, buf, nil
}
