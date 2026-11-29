package jstore

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// deletedBit marca en el temporal de Recover que la última marca de Status de un id fue un Delete.
const deletedBit = uint64(1) << 63

// recovery lleva lo que Recover junta mientras lee segmentos y backups.
type recovery struct {
	s      *Store
	tmp    *os.File // 16 B por id: LSN del último registro de datos y de la última marca de Status
	blocks map[uint32]*seenBlock
	nodes  map[uint16]*seenNode
}

// seenBlock es lo que se vio de un bloque: su dueño y su id más alto.
type seenBlock struct {
	node uint16
	max  ID
}

// seenNode es lo que se vio de un nodo: su LSN más alto, su último segmento (y dónde termina) y su último backup.
type seenNode struct {
	maxLSN uint64
	seg    uint32
	segEnd int64
	hasSeg bool
	backup uint32
}

// recoverAll rehace refs, states y los NodeState leyendo todos los segmentos y backups del store: verifica cada
// registro, corta las colas rotas y, por id, gana el LSN mayor. Exclusivo: ningún otro nodo abierto.
func (s *Store) recoverAll() error {
	release, err := s.exclusive()
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	s.waitIdle()
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	s.qmu.Lock()
	s.queue = map[ID]change{}
	s.qmu.Unlock()

	if err := s.refs.f.Truncate(0); err != nil {
		return err
	}
	path := filepath.Join(s.opts.RefsDir, "recover.tmp")
	tmp, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		tmp.Close()
		os.Remove(path)
	}()

	r := &recovery{s: s, tmp: tmp, blocks: map[uint32]*seenBlock{}, nodes: map[uint16]*seenNode{}}
	for _, backup := range []bool{true, false} {
		dir := s.opts.SegmentDir
		if backup {
			dir = s.opts.BackupDir
		}
		keys, err := listFiles(dir, backup)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if err := r.file(k); err != nil {
				return err
			}
		}
	}
	if err := r.rebuildStates(); err != nil {
		return err
	}
	if err := r.rebuildNodes(); err != nil {
		return err
	}
	return s.saveLocked()
}

// file lee un archivo de segmento o de backup, aplica sus registros y corta su cola rota.
func (r *recovery) file(k fileKey) error {
	f, err := r.s.file(k)
	if err != nil {
		return err
	}
	end, err := scanFile(f, fileHeader, func(off int64, rec record, _ []byte) error {
		return r.record(k, off, rec)
	})
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if end < info.Size() {
		if err := f.Truncate(end); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
	}
	n := r.node(k.node)
	switch {
	case k.backup:
		n.backup = max(n.backup, k.num)
	case !n.hasSeg || k.num >= n.seg:
		n.seg, n.segEnd, n.hasSeg = k.num, end, true
	}
	return nil
}

// record aplica un registro a refs si es más nuevo que lo ya visto de su id: un registro de datos da el Ref, una
// lápida o una marca de restauración dan el Status sobre el registro de datos anterior.
func (r *recovery) record(k fileKey, off int64, rec record) error {
	n := r.node(k.node)
	n.maxLSN = max(n.maxLSN, rec.LSN)

	slot := make([]byte, 16)
	at := int64(rec.ID) * 16
	if _, err := r.tmp.ReadAt(slot, at); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	dataLSN := binary.BigEndian.Uint64(slot[0:])
	stat := binary.BigEndian.Uint64(slot[8:])
	statLSN := stat &^ deletedBit

	if rec.Kind == KindData {
		if rec.LSN <= dataLSN {
			return nil
		}
		binary.BigEndian.PutUint64(slot[0:], rec.LSN)
		ref := changeOf(rec, k, off).ref
		if statLSN > rec.LSN {
			ref.Status = statusOf(stat)
		}
		if err := r.s.refs.write(rec.ID, []Ref{ref}); err != nil {
			return err
		}
		r.noteID(rec.ID, k.node)
	} else {
		if rec.LSN <= statLSN {
			return nil
		}
		mark := rec.LSN
		if rec.Kind == KindDelete {
			mark |= deletedBit
		}
		binary.BigEndian.PutUint64(slot[8:], mark)
		if dataLSN != 0 && rec.LSN > dataLSN {
			if err := r.s.refs.writeStatus(rec.ID, statusOf(mark)); err != nil {
				return err
			}
		}
	}
	_, err := r.tmp.WriteAt(slot, at)
	return err
}

// statusOf da el Status que guarda una marca del temporal.
func statusOf(mark uint64) int8 {
	if mark&deletedBit != 0 {
		return Deleted
	}
	return Active
}

// noteID anota el id más alto visto de su bloque y su dueño.
func (r *recovery) noteID(id ID, node uint16) {
	k := blockOf(id)
	b, ok := r.blocks[k]
	if !ok {
		r.blocks[k] = &seenBlock{node: node, max: id}
		return
	}
	b.max = max(b.max, id)
}

// node da lo visto de un nodo.
func (r *recovery) node(node uint16) *seenNode {
	n, ok := r.nodes[node]
	if !ok {
		n = &seenNode{}
		r.nodes[node] = n
	}
	return n
}

// rebuildStates escribe en states el dueño y los ids usados de cada bloque visto; los bloques registrados sin
// registros quedan como estaban.
func (r *recovery) rebuildStates() error {
	s := r.s
	for k, b := range r.blocks {
		count := uint32(b.max - blockStart(k) + 1)
		status := stateOpen
		if count == uint32(blockSize) {
			status = stateFull
		}
		if err := s.states.write(k, block{Status: status, Node: b.node, Count: count}); err != nil {
			return err
		}
	}
	s.own = map[uint32]uint8{}
	err := s.states.each(func(k uint32, b block) {
		if b.Node == s.opts.Node {
			s.own[k] = b.Status
		}
	})
	if err != nil {
		return err
	}
	return s.refreshStates()
}

// rebuildNodes rehace el NodeState de cada nodo visto (y el de este): LSN, bloque actual, segmento y backup.
func (r *recovery) rebuildNodes() error {
	s := r.s
	r.node(s.opts.Node)
	for node, seen := range r.nodes {
		var ns nodeState
		var f *os.File
		if node == s.opts.Node {
			ns, f = s.ns, s.nodeFile
		} else {
			var err error
			if f, err = os.OpenFile(filepath.Join(s.opts.RefsDir, nodeName(node)), os.O_RDWR|os.O_CREATE, 0o644); err != nil {
				return err
			}
			defer f.Close()
			old, found, err := loadNodeState(f)
			if err != nil {
				return err
			}
			ns = newNodeState(s.opts)
			if found {
				ns = old
			}
		}
		r.fillNode(&ns, node, seen)
		if node == s.opts.Node {
			s.ns = ns
			if err := s.reopenActive(seen); err != nil {
				return err
			}
			for k, st := range s.own {
				if k < s.ns.State && st == stateOpen {
					s.markFull(k)
				}
			}
			continue
		}
		if err := saveNodeState(f, &ns); err != nil {
			return err
		}
	}
	return nil
}

// fillNode pone en ns lo visto de su nodo.
func (r *recovery) fillNode(ns *nodeState, node uint16, seen *seenNode) {
	ns.NextLSN = max(ns.NextLSN, seen.maxLSN+1)
	ns.State, ns.Spare = noBlock, noBlock
	for k, b := range r.blocks {
		if b.node == node && (ns.State == noBlock || k > ns.State) {
			ns.State, ns.NextID = k, b.max+1
		}
	}
	ns.Backup = seen.backup
	if seen.hasSeg {
		ns.Segment = seen.seg
		ns.AppliedSeg, ns.AppliedOff = seen.seg, uint32(seen.segEnd)
	}
}

// reopenActive deja como activo el último segmento de este nodo, donde terminan sus registros válidos.
func (s *Store) reopenActive(seen *seenNode) error {
	if !seen.hasSeg {
		return nil
	}
	f, err := s.file(fileKey{node: s.opts.Node, num: seen.seg})
	if err != nil {
		return err
	}
	s.posMu.Lock()
	s.seg, s.segEnd = f, seen.segEnd
	s.posMu.Unlock()
	return nil
}
