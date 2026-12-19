package jstore

import (
	"errors"
	"io"
	"os"
)

// compactGroup es cuántos registros copia Compact por turno de escritura: entre turnos, los comandos siguen.
const compactGroup = 1_000

// compact deja solo la última versión de cada id: sella el .segment en curso y copia lo vigente de cada sellado al
// final; con prune descarta los .recycle sellados y deja sus Ref como hueco. Al final recupera el espacio libre de los
// índices ordenados que pasan del doble de lo que usan.
func (s *Store) compact(prune bool) error {
	sealedSeg, sealedRec, err := s.seal(prune)
	if err != nil {
		return err
	}
	for _, n := range sealedSeg {
		if err := s.compactSegment(uint32(n)); err != nil {
			return err
		}
	}
	if prune {
		for _, n := range sealedRec {
			if err := s.pruneRecycle(uint32(n)); err != nil {
				return err
			}
		}
	}
	return s.shrinkIndexes()
}

// seal asegura lo pendiente, abre un .segment (y con prune un .recycle) nuevo y da los sellados.
func (s *Store) seal(prune bool) (segs, recs []uint64, err error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.writable(); err != nil {
		return nil, nil, err
	}
	if err := s.settle(); err != nil {
		return nil, nil, err
	}
	if s.st.SegmentEnd > 0 {
		s.st.Segment, s.st.SegmentEnd = s.st.Segment+1, 0
	}
	if prune && s.st.RecycleEnd > 0 {
		s.st.Recycle, s.st.RecycleEnd = s.st.Recycle+1, 0
	}
	if segs, err = s.sealed(extSegment, s.st.Segment); err != nil {
		return nil, nil, err
	}
	recs, err = s.sealed(extRecycle, s.st.Recycle)
	return segs, recs, err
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
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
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
		s.writeMu.Lock()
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
		s.writeMu.Unlock()
		if err != nil {
			return err
		}
	}
	return s.drop(path)
}

// drop asegura el .ref y borra un archivo de datos que ya nadie referencia.
func (s *Store) drop(path string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.refs.f.Sync(); err != nil {
		return err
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
