package jstore

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"
)

const (
	// BlockSize es cuántos ids tiene un bloque (un State): 150 páginas de refs, así ningún bloque comparte página.
	BlockSize = 150 * PerPage

	statesHeader = 32
	stateSize    = 16
	stateOpen    = uint8(1)
	stateFull    = uint8(2)
	noBlock      = uint32(math.MaxUint32)
)

// blockSize es BlockSize como ID; las pruebas lo achican (siempre múltiplo de PerPage).
var blockSize = ID(BlockSize)

// blockOf da el número del bloque (State) de un id.
func blockOf(id ID) uint32 {
	return uint32(id / blockSize)
}

// blockStart da el primer id del bloque k.
func blockStart(k uint32) ID {
	return ID(k) * blockSize
}

// block es una entrada del catálogo states (16 B en 32 + k × 16):
//
//	byte 0  usada  (1) 1 = el bloque está registrado
//	byte 1  Status (1) 1 abierto, 2 lleno
//	byte 2  Node   (2) el nodo dueño
//	byte 4  Count  (4) ids usados (al llenarse y en el checkpoint)
//	byte 8  —      (4) reservado
//	byte 12 CRC    (4) CRC-32C de los bytes 0..11
type block struct {
	Status uint8
	Node   uint16
	Count  uint32
}

// encode arma los 16 B de la entrada.
func (b block) encode() []byte {
	buf := make([]byte, stateSize)
	buf[0] = 1
	buf[1] = b.Status
	binary.BigEndian.PutUint16(buf[2:], b.Node)
	binary.BigEndian.PutUint32(buf[4:], b.Count)
	binary.BigEndian.PutUint32(buf[12:], checksum(buf[:12]))
	return buf
}

// decodeBlock lee una entrada; false si no está registrada o su CRC no coincide.
func decodeBlock(buf []byte) (block, bool) {
	if len(buf) < stateSize || buf[0] != 1 || binary.BigEndian.Uint32(buf[12:]) != checksum(buf[:12]) {
		return block{}, false
	}
	return block{Status: buf[1], Node: binary.BigEndian.Uint16(buf[2:]), Count: binary.BigEndian.Uint32(buf[4:])}, true
}

// states es el catálogo de bloques del store: encabezado de 32 B («JSTA», formato, id del store, fecha, CRC) y una
// entrada de 16 B por bloque. Se reparte con un flock exclusivo sobre el archivo.
type states struct {
	f       *os.File
	storeID uint64
}

// openStates abre el catálogo, o lo crea con un id de store nuevo.
func openStates(dir string) (*states, error) {
	f, err := os.OpenFile(filepath.Join(dir, "states"), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := lockWait(f, true); err != nil {
		f.Close()
		return nil, err
	}
	defer unlockFile(f)

	st := &states{f: f}
	head := make([]byte, statesHeader)
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		f.Close()
		return nil, err
	}
	if n == 0 {
		if err := st.create(dir); err != nil {
			f.Close()
			return nil, err
		}
		return st, nil
	}
	if n < statesHeader || string(head[0:4]) != "JSTA" || binary.BigEndian.Uint32(head[28:]) != checksum(head[:28]) {
		f.Close()
		return nil, fmt.Errorf("%w: encabezado de states", ErrCorrupt)
	}
	st.storeID = binary.BigEndian.Uint64(head[8:])
	return st, nil
}

// create escribe el encabezado de un catálogo nuevo con un id de store al azar.
func (st *states) create(dir string) error {
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	st.storeID = binary.BigEndian.Uint64(id[:])
	head := make([]byte, statesHeader)
	copy(head[0:4], "JSTA")
	binary.BigEndian.PutUint16(head[4:], formatVersion)
	binary.BigEndian.PutUint64(head[8:], st.storeID)
	binary.BigEndian.PutUint64(head[16:], uint64(time.Now().UnixMilli()))
	binary.BigEndian.PutUint32(head[28:], checksum(head[:28]))
	if _, err := st.f.WriteAt(head, 0); err != nil {
		return err
	}
	if err := st.f.Sync(); err != nil {
		return err
	}
	return syncDir(dir)
}

// count da cuántos bloques hay registrados (el NextState del store).
func (st *states) count() (uint32, error) {
	info, err := st.f.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() <= statesHeader {
		return 0, nil
	}
	return uint32((info.Size() - statesHeader) / stateSize), nil
}

// read lee la entrada del bloque k; false si no está registrado.
func (st *states) read(k uint32) (block, bool, error) {
	buf := make([]byte, stateSize)
	_, err := st.f.ReadAt(buf, statesHeader+int64(k)*stateSize)
	if errors.Is(err, io.EOF) {
		return block{}, false, nil
	}
	if err != nil {
		return block{}, false, err
	}
	b, ok := decodeBlock(buf)
	return b, ok, nil
}

// write escribe a ciegas la entrada del bloque k, sin fsync.
func (st *states) write(k uint32, b block) error {
	_, err := st.f.WriteAt(b.encode(), statesHeader+int64(k)*stateSize)
	return err
}

// allocate registra el próximo bloque a nombre de node, con fsync antes de entregarlo; un número nunca se reusa.
func (st *states) allocate(node uint16) (uint32, error) {
	if err := lockWait(st.f, true); err != nil {
		return 0, err
	}
	defer unlockFile(st.f)
	k, err := st.count()
	if err != nil {
		return 0, err
	}
	if blockStart(k+1)-1 > maxID {
		return 0, ErrID
	}
	if err := st.write(k, block{Status: stateOpen, Node: node}); err != nil {
		return 0, err
	}
	return k, st.f.Sync()
}

// each recorre las entradas registradas del catálogo.
func (st *states) each(fn func(k uint32, b block)) error {
	n, err := st.count()
	if err != nil {
		return err
	}
	buf := make([]byte, int64(n)*stateSize)
	if _, err := st.f.ReadAt(buf, statesHeader); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	for k := uint32(0); k < n; k++ {
		if b, ok := decodeBlock(buf[int64(k)*stateSize:]); ok {
			fn(k, b)
		}
	}
	return nil
}
