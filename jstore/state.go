package jstore

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"os"
)

const (
	// stateCopy es lo que mide cada copia del .state.
	stateCopy = 64
	// stateFormat es la versión del formato del .state: 2 agrega Retain y Gone (en el 1 eran bytes libres, en cero).
	stateFormat = 2
)

// diskState es una copia del .state (64 B, big-endian); hay dos y vale la de Seq mayor con su CRC bien:
//
//	byte  0  "JSTT"
//	byte  4  CRC     (4) CRC-32C de los bytes 8..63
//	byte  8  Seq     (8) cuál copia es la más nueva
//	byte 16  StoreID (8) el del store
//	byte 24  LimitID (8) tope de ids reservados: al abrir, NextID sigue desde aquí
//	byte 32  LimitOp (8) tope de Op reservados
//	byte 40  Version (4)
//	byte 44  Rsv     (2)
//	byte 46  Fmt     (2) 1 hasta 2026-12-19; 2 con Retain y Gone
//	byte 48  Retain  (8) el piso de Retain: Compact no borra ni mueve registros con Op >= Retain (0 = sin piso)
//	byte 56  Gone    (8) ReadOps no puede dar los Op menores: Compact pudo borrarlos o moverlos
type diskState struct {
	Seq     uint64
	StoreID uint64
	LimitID uint64
	LimitOp uint64
	Version uint32
	Fmt     uint16
	Retain  uint64
	Gone    uint64
}

// stateFile es el .state: se escribe por turnos en una de sus dos copias, con fsync.
type stateFile struct {
	f    *os.File
	last diskState
}

// encode arma una copia.
func (d diskState) encode() []byte {
	b := make([]byte, stateCopy)
	copy(b[0:4], "JSTT")
	binary.BigEndian.PutUint64(b[8:], d.Seq)
	binary.BigEndian.PutUint64(b[16:], d.StoreID)
	binary.BigEndian.PutUint64(b[24:], d.LimitID)
	binary.BigEndian.PutUint64(b[32:], d.LimitOp)
	binary.BigEndian.PutUint32(b[40:], d.Version)
	binary.BigEndian.PutUint16(b[46:], stateFormat)
	binary.BigEndian.PutUint64(b[48:], d.Retain)
	binary.BigEndian.PutUint64(b[56:], d.Gone)
	binary.BigEndian.PutUint32(b[4:], checksum(b[8:]))
	return b
}

// decodeState lee una copia; false si está rota.
func decodeState(b []byte) (diskState, bool) {
	if len(b) < stateCopy || string(b[0:4]) != "JSTT" || binary.BigEndian.Uint32(b[4:]) != checksum(b[8:stateCopy]) {
		return diskState{}, false
	}
	return diskState{
		Seq:     binary.BigEndian.Uint64(b[8:]),
		StoreID: binary.BigEndian.Uint64(b[16:]),
		LimitID: binary.BigEndian.Uint64(b[24:]),
		LimitOp: binary.BigEndian.Uint64(b[32:]),
		Version: binary.BigEndian.Uint32(b[40:]),
		Fmt:     binary.BigEndian.Uint16(b[46:]),
		Retain:  binary.BigEndian.Uint64(b[48:]),
		Gone:    binary.BigEndian.Uint64(b[56:]),
	}, true
}

// read da la copia válida más nueva; empty es true si el archivo no tiene nada.
func (s *stateFile) read() (d diskState, ok, empty bool, err error) {
	buf := make([]byte, 2*stateCopy)
	n, err := s.f.ReadAt(buf, 0)
	if err != nil && err != io.EOF {
		return d, false, false, err
	}
	if n == 0 {
		return d, false, true, nil
	}
	for i := range 2 {
		if c, good := decodeState(buf[i*stateCopy : min(n, (i+1)*stateCopy)]); good && (!ok || c.Seq > d.Seq) {
			d, ok = c, true
		}
	}
	if ok {
		s.last = d
	}
	return d, ok, false, nil
}

// write guarda d como la copia siguiente (la más vieja) y hace fsync.
func (s *stateFile) write(d diskState) error {
	d.Seq = s.last.Seq + 1
	if _, err := s.f.WriteAt(d.encode(), int64(d.Seq%2)*stateCopy); err != nil {
		return err
	}
	if err := s.f.Sync(); err != nil {
		return err
	}
	s.last = d
	return nil
}

// newStoreID da un id al azar para un store nuevo.
func newStoreID() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint64(b[:])
}
