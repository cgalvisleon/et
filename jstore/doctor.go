package jstore

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
)

// doctor reconstruye el .ref, el .state, los índices y el .ops de un store solo y cerrado a partir de sus .segment y
// .recycle: aplica los .wal que quedaron, corta las colas rotas y, por id, se queda con el registro de Op mayor.
// Conserva Retain y Gone del .state (no borra registros: Retain no corre peligro).
func doctor(opts Options) error {
	return doctorWith(opts, 0, nil)
}

/**
* doctorWith es Doctor de un store solo (engineID 0) o de uno de un motor cerrado (DoctorEngine): engineID es el motor
* dueño, que se conserva en el .state, y wals rehace en el store, después de sus .wal propios, su parte de los .wal del
* motor (que quedan para el próximo OpenEngine: rehacerlos otra vez deja lo mismo).
* @param opts Options
* @param engineID uint64
* @param wals func(*Store) error: nil en un store solo
* @return error: ErrBusy, ErrEngine (un store de un motor con Doctor, o de otro motor)
**/
func doctorWith(opts Options, engineID uint64, wals func(*Store) error) error {
	s, err := newStore(opts, nil)
	if err != nil {
		return err
	}
	s.engineID = engineID
	if err := s.lock(ErrBusy); err != nil {
		return err
	}
	defer s.release()
	d, ok, _, err := s.state.read()
	if err != nil {
		return err
	}
	if ok && d.Engine != engineID {
		return ErrEngine
	}
	s.version = d.Version
	s.tailSet, s.tail = d.Tail, d.TailAt
	if opts.Version != 0 {
		s.version = opts.Version
	}
	unknown, err := s.floors(d, ok)
	if err != nil {
		return err
	}
	if err := s.rebuild(wals); err != nil {
		return err
	}
	if unknown { // sin un .state válido y ya compactado: la historia que había no se puede dar
		s.gone.Store(s.w.st.NextOp + 1)
		if err := s.writeState(s.st.NextID.Load(), s.w.st.NextOp+1); err != nil {
			return err
		}
	}
	if err := s.rebuildIndexes(); err != nil {
		return err
	}
	return s.doctorOps()
}

// doctorOps reescribe el .ops desde los datos ya reparados.
func (s *Store) doctorOps() error {
	f, err := openFile(s.paths.ops())
	if err != nil {
		return err
	}
	s.ops.f = f
	s.published.Store(s.w.st.NextOp)
	return s.rebuildOps()
}

// rebuildIndexes reconstruye todos los índices definidos desde los datos ya reparados.
func (s *Store) rebuildIndexes() error {
	if err := s.openIndexes(); err != nil {
		return err
	}
	for _, ix := range s.indexes().list {
		if err := s.rebuildIndex(ix, ID(s.st.NextID.Load()), s.w.st.NextOp); err != nil {
			return err
		}
	}
	return nil
}

// rebuild rehace el .ref desde los archivos de datos, aplica los .wal (los propios y, con wals, los del motor) y lo
// rehace otra vez con lo aplicado.
func (s *Store) rebuild(wals func(*Store) error) error {
	ref, err := os.OpenFile(s.paths.ref(), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	s.refs = refFile{ref}
	if s.walDir, err = os.Open(s.paths.dir(walDir)); err != nil {
		return err
	}
	if _, _, err := s.scanAll(); err != nil {
		return err
	}
	segs, err := s.paths.numbers(dataDir, extSegment)
	if err != nil {
		return err
	}
	if err := s.current(segs); err != nil {
		return err
	}
	if err := s.recover(wals == nil); err != nil {
		return err
	}
	if wals != nil {
		if err := wals(s); err != nil {
			return err
		}
		if err := s.syncFiles(); err != nil {
			return err
		}
	}
	if err := ref.Truncate(0); err != nil {
		return err
	}
	maxID, maxOp, err := s.scanAll()
	if err != nil {
		return err
	}
	if err := ref.Sync(); err != nil {
		return err
	}
	s.st.NextID.Store(uint64(maxID))
	s.w.st.NextOp = maxOp
	active, err := s.countActive()
	if err != nil {
		return err
	}
	s.active.Store(int64(active))
	s.clean, s.tailSet = true, false // el .ref quedó entero y asegurado: Active es exacto
	return s.writeState(uint64(maxID), maxOp+1)
}

// scanAll recorre los .segment y los .recycle y escribe, por id, el Ref del registro de Op mayor; da el id
// siguiente al mayor visto y el Op mayor. El Op de cada id se lleva en un temporal en disco de 8 B por id.
func (s *Store) scanAll() (ID, uint64, error) {
	tmp, err := os.CreateTemp(s.paths.dir(refsDir), s.paths.model+"-doctor-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	var next ID
	var maxOp uint64
	for _, kind := range []uint8{FileSegment, FileRecycle} {
		ext := map[uint8]string{FileSegment: extSegment, FileRecycle: extRecycle}[kind]
		nums, err := s.paths.numbers(dataDir, ext)
		if err != nil {
			return 0, 0, err
		}
		for _, n := range nums {
			err := s.scanFile(kind, uint32(n), func(rec record, ref Ref) error {
				var b [8]byte
				if _, err := tmp.ReadAt(b[:], int64(rec.ID)*8); err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				if rec.Op+1 <= binary.BigEndian.Uint64(b[:]) {
					return nil
				}
				binary.BigEndian.PutUint64(b[:], rec.Op+1)
				if _, err := tmp.WriteAt(b[:], int64(rec.ID)*8); err != nil {
					return err
				}
				next, maxOp = max(next, rec.ID+1), max(maxOp, rec.Op)
				return s.refs.put(rec.ID, ref)
			})
			if err != nil {
				return 0, 0, err
			}
		}
	}
	return next, maxOp, nil
}

// scanFile entrega cada registro válido de un archivo de datos con el Ref que lo apunta; una zona rota se salta
// buscando el siguiente «JREC» y una cola rota se corta.
func (s *Store) scanFile(kind uint8, n uint32, fn func(record, Ref) error) error {
	path := s.paths.segment(n)
	if kind == FileRecycle {
		path = s.paths.recycle(n)
	}
	f, err := s.file(path, false)
	if err != nil {
		return err
	}
	end, err := sizeOf(f)
	if err != nil {
		return err
	}
	var off, good int64
	for off < end {
		rec, buf, err := scanAt(f, off)
		if err != nil {
			if off = resync(f, off+1, end); off < 0 {
				break
			}
			continue
		}
		status := rec.Status
		if kind == FileSegment {
			status = int8(buf[statusByte]) // Delete pudo marcarlo después
		}
		ref := Ref{Version: rec.Version, Segment: n, Offset: uint32(off), Length: rec.Length, CRC: rec.DataCRC, Status: status, File: kind}
		if err := fn(rec, ref); err != nil {
			return err
		}
		off += int64(len(buf))
		good = off
	}
	if good < end {
		return f.Truncate(good)
	}
	return nil
}

// resync busca desde off el siguiente «JREC» con un registro válido; -1 si no hay.
func resync(f *os.File, off, end int64) int64 {
	buf := make([]byte, 64<<10)
	for off < end {
		n, _ := f.ReadAt(buf, off)
		if n == 0 {
			return -1
		}
		for i := 0; ; {
			j := bytes.Index(buf[i:n], []byte("JREC"))
			if j < 0 {
				break
			}
			if _, _, err := scanAt(f, off+int64(i+j)); err == nil {
				return off + int64(i+j)
			}
			i += j + 1
		}
		off += int64(max(n-3, 1))
	}
	return -1
}
