package jstore

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"os"
)

const (
	// stateCopy es lo que mide una copia de Fmt 1 y 2 (y el encabezado de un índice).
	stateCopy = 64
	// stateSize es lo que mide cada copia del .state desde el Fmt 3.
	stateSize = 128
	// stateFormat es la versión del formato del .state: 2 agrega Retain y Gone; 3 lleva la copia a 128 B con Active
	// y Clean.
	stateFormat = 3
	// stateClean es el bit de Flags que dice que Close dejó Active exacto.
	stateClean = 1
	// stateTail es el bit de Flags que dice que hubo escrituras diferidas: lo que pase de Tail puede no ser durable.
	stateTail = 2
)

// diskState es una copia del .state (128 B desde el Fmt 3, 64 B antes; big-endian); hay dos y vale la de Seq mayor
// con su CRC bien:
//
//	byte  0  "JSTT"
//	byte  4  CRC     (4) CRC-32C de los bytes 8..127 (8..63 en Fmt 1 y 2)
//	byte  8  Seq     (8) cuál copia es la más nueva
//	byte 16  StoreID (8) el del store
//	byte 24  LimitID (8) tope de ids reservados: al abrir, NextID sigue desde aquí
//	byte 32  LimitOp (8) tope de Op reservados
//	byte 40  Version (4)
//	byte 44  Rsv     (2)
//	byte 46  Fmt     (2) 1 hasta 2026-12-19; 2 con Retain y Gone; 3 con Active y Clean
//	byte 48  Retain  (8) el piso de Retain: Compact no borra ni mueve registros con Op >= Retain (0 = sin piso)
//	byte 56  Gone    (8) ReadOps no puede dar los Op menores: Compact pudo borrarlos o moverlos
//	byte 64  Active  (8) registros activos; vale solo con Clean
//	byte 72  Flags   (4) bit 0 Clean: lo escribió Close (o Doctor), sin escrituras después; bit 1 Tail: hubo
//	                     escrituras diferidas (desde 2026-12-19, antes en cero)
//	byte 76  Engine  (8) el id del motor dueño (0 = un store solo; desde 2026-12-19, antes libre y en cero)
//	byte 84  TailSeg (4) con Tail: el .segment donde empieza lo que puede no ser durable
//	byte 88  TailOff (8) y dónde en él
//	byte 96  TailRec (4) el .recycle
//	byte 100 TailRecOff (8) y dónde en él
//	byte 108 libres  (20) en cero
type diskState struct {
	Seq     uint64
	StoreID uint64
	LimitID uint64
	LimitOp uint64
	Version uint32
	Fmt     uint16
	Retain  uint64
	Gone    uint64
	Active  uint64
	Clean   bool
	Engine  uint64
	Tail    bool     // hubo escrituras diferidas: al abrir se corta lo que pase de TailAt y no rehaga un .wal
	TailAt  position // dónde empiezan en el .segment y el .recycle
}

// stateFile es el .state: se escribe por turnos en una de sus dos copias, con fsync.
type stateFile struct {
	f    *os.File
	last diskState
}

// encode arma una copia de Fmt 3.
func (d diskState) encode() []byte {
	b := make([]byte, stateSize)
	copy(b[0:4], "JSTT")
	binary.BigEndian.PutUint64(b[8:], d.Seq)
	binary.BigEndian.PutUint64(b[16:], d.StoreID)
	binary.BigEndian.PutUint64(b[24:], d.LimitID)
	binary.BigEndian.PutUint64(b[32:], d.LimitOp)
	binary.BigEndian.PutUint32(b[40:], d.Version)
	binary.BigEndian.PutUint16(b[46:], stateFormat)
	binary.BigEndian.PutUint64(b[48:], d.Retain)
	binary.BigEndian.PutUint64(b[56:], d.Gone)
	binary.BigEndian.PutUint64(b[64:], d.Active)
	var flags uint32
	if d.Clean {
		flags |= stateClean
	}
	if d.Tail {
		flags |= stateTail
		binary.BigEndian.PutUint32(b[84:], d.TailAt.Segment)
		binary.BigEndian.PutUint64(b[88:], uint64(d.TailAt.Offset))
		binary.BigEndian.PutUint32(b[96:], d.TailAt.Recycle)
		binary.BigEndian.PutUint64(b[100:], uint64(d.TailAt.RecOffset))
	}
	binary.BigEndian.PutUint32(b[72:], flags)
	binary.BigEndian.PutUint64(b[76:], d.Engine)
	binary.BigEndian.PutUint32(b[4:], checksum(b[8:]))
	return b
}

// decodeState lee una copia de cualquier Fmt (su largo sale del Fmt); false si está rota.
func decodeState(b []byte) (diskState, bool) {
	if len(b) < stateCopy || string(b[0:4]) != "JSTT" {
		return diskState{}, false
	}
	format := binary.BigEndian.Uint16(b[46:])
	n := stateCopy
	if format >= 3 {
		n = stateSize
	}
	if len(b) < n || binary.BigEndian.Uint32(b[4:]) != checksum(b[8:n]) {
		return diskState{}, false
	}
	d := diskState{
		Seq:     binary.BigEndian.Uint64(b[8:]),
		StoreID: binary.BigEndian.Uint64(b[16:]),
		LimitID: binary.BigEndian.Uint64(b[24:]),
		LimitOp: binary.BigEndian.Uint64(b[32:]),
		Version: binary.BigEndian.Uint32(b[40:]),
		Fmt:     format,
		Retain:  binary.BigEndian.Uint64(b[48:]),
		Gone:    binary.BigEndian.Uint64(b[56:]),
	}
	if format >= 3 {
		d.Active = binary.BigEndian.Uint64(b[64:])
		flags := binary.BigEndian.Uint32(b[72:])
		d.Clean = flags&stateClean != 0
		d.Engine = binary.BigEndian.Uint64(b[76:])
		if d.Tail = flags&stateTail != 0; d.Tail {
			d.TailAt = position{
				Segment: binary.BigEndian.Uint32(b[84:]), Offset: int64(binary.BigEndian.Uint64(b[88:])),
				Recycle: binary.BigEndian.Uint32(b[96:]), RecOffset: int64(binary.BigEndian.Uint64(b[100:])),
			}
		}
	}
	return d, true
}

// read da la copia válida más nueva; empty es true si el archivo no tiene nada. Mira las copias de Fmt 3 (0 y 128) y
// las de antes (0 y 64): tras pasar a Fmt 3 la vieja de 64 queda hasta que la pisa la copia 0.
func (s *stateFile) read() (d diskState, ok, empty bool, err error) {
	buf := make([]byte, 2*stateSize)
	n, err := s.f.ReadAt(buf, 0)
	if err != nil && err != io.EOF {
		return d, false, false, err
	}
	if n == 0 {
		return d, false, true, nil
	}
	for _, at := range []int{0, stateCopy, stateSize} {
		if at >= n {
			break
		}
		if c, good := decodeState(buf[at:n]); good && (!ok || c.Seq > d.Seq) {
			d, ok = c, true
		}
	}
	if ok {
		s.last = d
	}
	return d, ok, false, nil
}

// write guarda d como la copia siguiente (la más vieja) en Fmt 3 y hace fsync. Si la vigente es de antes, la primera
// copia nueva va a la de 128 (Seq impar): no pisa las dos viejas, así una escritura rota no deja el .state sin copia.
func (s *stateFile) write(d diskState) error {
	d.Seq = s.last.Seq + 1
	if s.last.Fmt < 3 && d.Seq%2 == 0 {
		d.Seq++
	}
	d.Fmt = stateFormat
	if _, err := s.f.WriteAt(d.encode(), int64(d.Seq%2)*stateSize); err != nil {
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
