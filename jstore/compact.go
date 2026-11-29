package jstore

import "os"

// compactor lleva el backup activo mientras Compact copia los eliminados.
type compactor struct {
	s      *Store
	backup bool
	bk     *os.File
	bkEnd  int64
}

// compact es el mantenimiento a demanda y exclusivo: deja en los segmentos del nodo solo la última versión de cada
// id, trae del backup los restaurados y, con backup, manda los eliminados al backup (sin backup los descarta y su
// entrada queda como hueco, sin reasignar ids). Cada copia es durable antes que su Ref, y el Ref antes de borrar el
// segmento viejo: una caída a mitad deja todo legible y Compact se puede repetir.
func (s *Store) compact(backup bool) error {
	release, err := s.exclusive()
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	if err := s.checkpointLocked(); err != nil {
		return err
	}
	s.viewMu.Lock()
	defer s.viewMu.Unlock()

	all, err := listFiles(s.opts.SegmentDir, false)
	if err != nil {
		return err
	}
	old := filesOf(all, s.opts.Node)
	if err := s.rotateLocked(); err != nil {
		return err
	}
	c := &compactor{s: s, backup: backup}
	if backup {
		if err := c.openBackup(); err != nil {
			return err
		}
	}
	for _, k := range old {
		if err := c.segment(k); err != nil {
			s.fail(err)
			return err
		}
	}
	bks, err := listFiles(s.opts.BackupDir, true)
	if err != nil {
		return err
	}
	for _, k := range filesOf(bks, s.opts.Node) {
		if err := c.restored(k); err != nil {
			s.fail(err)
			return err
		}
	}
	return s.saveLocked()
}

// segment compacta un segmento viejo: copia lo vigente, aplica los Ref nuevos y lo borra.
func (c *compactor) segment(k fileKey) error {
	s := c.s
	f, err := s.file(k)
	if err != nil {
		return err
	}
	moved := map[ID]Ref{}
	_, err = scanFile(f, fileHeader, func(off int64, rec record, data []byte) error {
		ref, live, err := c.live(k, off, rec)
		if err != nil || !live {
			return err
		}
		switch {
		case ref.Status == Active:
			moved[rec.ID], err = c.copy(rec, data, Active, false)
		case c.backup:
			moved[rec.ID], err = c.copy(rec, data, Deleted, true)
		default:
			moved[rec.ID] = Ref{}
		}
		return err
	})
	if err != nil {
		return err
	}
	if err := c.apply(moved); err != nil {
		return err
	}
	return s.removeFile(k)
}

// restored trae al segmento los registros restaurados que siguen en un archivo del backup.
func (c *compactor) restored(k fileKey) error {
	s := c.s
	f, err := s.file(k)
	if err != nil {
		return err
	}
	moved := map[ID]Ref{}
	_, err = scanFile(f, fileHeader, func(off int64, rec record, data []byte) error {
		ref, live, err := c.live(k, off, rec)
		if err != nil || !live || ref.Status != Active {
			return err
		}
		moved[rec.ID], err = c.copy(rec, data, Active, false)
		return err
	})
	if err != nil {
		return err
	}
	return c.apply(moved)
}

// live dice si el registro en off de k es el que apunta el Ref de su id (lo demás quedó viejo).
func (c *compactor) live(k fileKey, off int64, rec record) (Ref, bool, error) {
	if rec.Kind != KindData {
		return Ref{}, false, nil
	}
	ref, ok, err := c.s.refs.entry(rec.ID)
	if err != nil || !ok {
		return Ref{}, false, err
	}
	file := FileSegment
	if k.backup {
		file = FileBackup
	}
	live := ref.File == file && ref.Node == k.node && ref.Segment == k.num && int64(ref.Offset) == off
	return ref, live, nil
}

// copy anexa una copia del registro, con un LSN nuevo, al segmento activo o al backup; devuelve su Ref.
func (c *compactor) copy(rec record, data []byte, status int8, toBackup bool) (Ref, error) {
	nrec := record{ID: rec.ID, Version: rec.Version, Status: status, Kind: KindData}
	var key fileKey
	var off int64
	var err error
	if toBackup {
		key, off, err = c.appendBackup(&nrec, data)
	} else {
		key, off, err = c.s.appendLocked(&nrec, data)
	}
	if err != nil {
		return Ref{}, err
	}
	return changeOf(nrec, key, off).ref, nil
}

// apply hace durables las copias, escribe sus Ref (un Ref vacío deja la entrada como hueco) y hace fsync de refs.
func (c *compactor) apply(moved map[ID]Ref) error {
	s := c.s
	if err := s.seg.Sync(); err != nil {
		return err
	}
	if c.bk != nil {
		if err := c.bk.Sync(); err != nil {
			return err
		}
	}
	for id, ref := range moved {
		var err error
		if ref.File == FileNone {
			err = s.refs.clear(id)
		} else {
			err = s.refs.write(id, []Ref{ref})
		}
		if err != nil {
			return err
		}
	}
	return s.refs.f.Sync()
}

// openBackup abre el último backup del nodo (cortando su cola rota) o crea el primero.
func (c *compactor) openBackup() error {
	s := c.s
	all, err := listFiles(s.opts.BackupDir, true)
	if err != nil {
		return err
	}
	keys := filesOf(all, s.opts.Node)
	if len(keys) == 0 {
		return c.newBackup(0)
	}
	last := keys[len(keys)-1]
	f, err := s.file(last)
	if err != nil {
		return err
	}
	end, err := scanFile(f, fileHeader, func(int64, record, []byte) error { return nil })
	if err != nil {
		return err
	}
	if err := f.Truncate(end); err != nil {
		return err
	}
	c.bk, c.bkEnd, s.ns.Backup = f, end, last.num
	return nil
}

// newBackup crea el backup num del nodo y lo deja activo.
func (c *compactor) newBackup(num uint32) error {
	f, err := c.s.createFile(fileKey{backup: true, node: c.s.opts.Node, num: num})
	if err != nil {
		return err
	}
	c.bk, c.bkEnd, c.s.ns.Backup = f, fileHeader, num
	return nil
}

// appendBackup anexa un registro al backup activo con el próximo LSN del nodo (rota el backup si no cabe).
func (c *compactor) appendBackup(rec *record, data []byte) (fileKey, int64, error) {
	s := c.s
	size := int64(recordHeader + len(data))
	if size > s.opts.SegmentSize-fileHeader {
		return fileKey{}, 0, ErrTooLarge
	}
	rec.LSN = s.ns.NextLSN
	s.ns.NextLSN++
	rec.Node = s.opts.Node
	buf := encodeRecord(*rec, data)
	rec.Length, rec.DataCRC = uint32(len(data)), checksum(data)
	if c.bkEnd+size > s.opts.SegmentSize {
		if err := c.bk.Sync(); err != nil {
			return fileKey{}, 0, err
		}
		if err := c.newBackup(s.ns.Backup + 1); err != nil {
			return fileKey{}, 0, err
		}
	}
	off := c.bkEnd
	if _, err := c.bk.WriteAt(buf, off); err != nil {
		return fileKey{}, 0, err
	}
	c.bkEnd += size
	return fileKey{backup: true, node: s.opts.Node, num: s.ns.Backup}, off, nil
}
