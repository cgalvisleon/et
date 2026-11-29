package jstore

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const nodeStateSize = 64

// nodeState son los contadores de un nodo de escritura, en node-<nn> con dos copias de 64 B que se escriben por turnos
// (solo en el checkpoint). Big-endian:
//
//	byte  0  Seq        (8) qué copia es la más nueva
//	byte  8  NextLSN    (8) el próximo número de operación del nodo
//	byte 16  NextID     (8) el próximo id del bloque actual
//	byte 24  State      (4) el bloque actual (noBlock = ninguno)
//	byte 28  Spare      (4) el bloque de reserva (noBlock = ninguno)
//	byte 32  ReadPage   (4)
//	byte 36  WritePage  (4)
//	byte 40  AppliedSeg (4) segmento hasta donde refs es durable…
//	byte 44  AppliedOff (4) …y su offset: Open relee desde aquí
//	byte 48  Segment    (4) segmento activo
//	byte 52  Backup     (4) backup activo
//	byte 56  —          (4) reservado
//	byte 60  CRC        (4) CRC-32C de los bytes 0..59
type nodeState struct {
	Seq        uint64
	NextLSN    uint64
	NextID     ID
	State      uint32
	Spare      uint32
	ReadPage   uint32
	WritePage  uint32
	AppliedSeg uint32
	AppliedOff uint32
	Segment    uint32
	Backup     uint32
}

// nodeName da el nombre del archivo de un nodo.
func nodeName(node uint16) string {
	return fmt.Sprintf("node-%02d", node)
}

// newNodeState da los contadores de un nodo que todavía no escribió nada.
func newNodeState(o Options) nodeState {
	return nodeState{
		NextLSN:    1,
		State:      noBlock,
		Spare:      noBlock,
		ReadPage:   uint32(o.ReadPage),
		WritePage:  uint32(o.WritePage),
		AppliedOff: fileHeader,
	}
}

// encode arma una copia de 64 B.
func (n nodeState) encode() []byte {
	b := make([]byte, nodeStateSize)
	binary.BigEndian.PutUint64(b[0:], n.Seq)
	binary.BigEndian.PutUint64(b[8:], n.NextLSN)
	binary.BigEndian.PutUint64(b[16:], uint64(n.NextID))
	binary.BigEndian.PutUint32(b[24:], n.State)
	binary.BigEndian.PutUint32(b[28:], n.Spare)
	binary.BigEndian.PutUint32(b[32:], n.ReadPage)
	binary.BigEndian.PutUint32(b[36:], n.WritePage)
	binary.BigEndian.PutUint32(b[40:], n.AppliedSeg)
	binary.BigEndian.PutUint32(b[44:], n.AppliedOff)
	binary.BigEndian.PutUint32(b[48:], n.Segment)
	binary.BigEndian.PutUint32(b[52:], n.Backup)
	binary.BigEndian.PutUint32(b[60:], checksum(b[:60]))
	return b
}

// decodeNodeState lee una copia; false si está vacía o su CRC no coincide.
func decodeNodeState(b []byte) (nodeState, bool) {
	if len(b) < nodeStateSize || binary.BigEndian.Uint32(b[60:]) != checksum(b[:60]) || binary.BigEndian.Uint64(b[0:]) == 0 {
		return nodeState{}, false
	}
	return nodeState{
		Seq:        binary.BigEndian.Uint64(b[0:]),
		NextLSN:    binary.BigEndian.Uint64(b[8:]),
		NextID:     ID(binary.BigEndian.Uint64(b[16:])),
		State:      binary.BigEndian.Uint32(b[24:]),
		Spare:      binary.BigEndian.Uint32(b[28:]),
		ReadPage:   binary.BigEndian.Uint32(b[32:]),
		WritePage:  binary.BigEndian.Uint32(b[36:]),
		AppliedSeg: binary.BigEndian.Uint32(b[40:]),
		AppliedOff: binary.BigEndian.Uint32(b[44:]),
		Segment:    binary.BigEndian.Uint32(b[48:]),
		Backup:     binary.BigEndian.Uint32(b[52:]),
	}, true
}

// loadNodeState lee las dos copias y devuelve la sana con Seq mayor; false si no hay ninguna.
func loadNodeState(f *os.File) (nodeState, bool, error) {
	buf := make([]byte, 2*nodeStateSize)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nodeState{}, false, err
	}
	buf = buf[:n]
	best, found := nodeState{}, false
	for i := 0; i+nodeStateSize <= len(buf); i += nodeStateSize {
		if ns, ok := decodeNodeState(buf[i:]); ok && (!found || ns.Seq > best.Seq) {
			best, found = ns, true
		}
	}
	return best, found, nil
}

// saveNodeState escribe la copia que no es la última (por turnos) y hace fsync.
func saveNodeState(f *os.File, n *nodeState) error {
	n.Seq++
	if _, err := f.WriteAt(n.encode(), int64(n.Seq%2)*nodeStateSize); err != nil {
		return err
	}
	return f.Sync()
}
