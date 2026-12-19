package jstore

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
)

// ID es un id denso del store: 0, 1, 2…; su entrada está en la página id / PerPage del .ref.
type ID uint64

// Ref dice dónde están los datos de un id y en qué estado (24 B en el .ref, big-endian).
type Ref struct {
	Version uint32 // la Version del store al escribir el registro
	Segment uint32 // n del .segment o del .recycle
	Offset  uint32 // inicio del registro en ese archivo
	Length  uint32 // largo de los datos
	CRC     uint32 // CRC-32C de los datos
	Rsv     uint16 // reservado
	Status  int8   // Active o Deleted
	File    uint8  // FileNone (hueco), FileSegment o FileRecycle
}

// Record es lo que entregan Read, ReadMany y ReadFrom.
type Record struct {
	ID      ID
	Op      uint64 // el número de la operación que escribió esta versión: lo que UpdateIf, DeleteIf e IfOp comparan
	Version uint32 // la Version del store al escribirlo
	Status  int8
	Data    []byte
}

const (
	// Active: el registro está vigente.
	Active int8 = 0
	// Deleted: el registro fue eliminado.
	Deleted int8 = -1

	// FileNone: la entrada es un hueco, el id no existe.
	FileNone uint8 = 0
	// FileSegment: el registro está en <model>-<Segment>.segment.
	FileSegment uint8 = 1
	// FileRecycle: el registro está en <model>-<Segment>.recycle.
	FileRecycle uint8 = 2

	// EntrySize es lo que mide una entrada en el .ref.
	EntrySize = 24
	// PageSize es el tamaño de una página del .ref (16 KB).
	PageSize = 16 << 10
	// PerPage es cuántas entradas caben en una página: 682 (16 B de encabezado + 682 × 24).
	PerPage = (PageSize - pageHeader) / EntrySize
	// MaxCount es el máximo de registros por ReadFrom.
	MaxCount = 1 << 16

	pageHeader = 16 // número de página (8) + 8 reservados
	maxID      = ID(math.MaxInt64/PageSize)*PerPage - MaxCount
)

// refFile es el .ref: una entrada de 24 B por id en su posición calculada; nada en memoria.
type refFile struct {
	f *os.File
}

// offsetOf da la posición de la entrada de un id: su página, el encabezado y su lugar en ella.
func offsetOf(id ID) int64 {
	return int64(id/PerPage)*PageSize + pageHeader + int64(id%PerPage)*EntrySize
}

// get lee los Ref de n ids seguidos desde id con un pread; un id sin entrada es un hueco.
func (r refFile) get(id ID, n int) ([]Ref, error) {
	start, end := offsetOf(id), offsetOf(id+ID(n)-1)+EntrySize
	buf := make([]byte, end-start)
	m, err := r.f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	buf = buf[:m]
	out := make([]Ref, n)
	for i := range out {
		at := offsetOf(id+ID(i)) - start
		if at+EntrySize <= int64(len(buf)) {
			out[i] = decodeRef(buf[at : at+EntrySize])
		}
	}
	return out, nil
}

// one lee el Ref de un id.
func (r refFile) one(id ID) (Ref, error) {
	refs, err := r.get(id, 1)
	if err != nil {
		return Ref{}, err
	}
	return refs[0], nil
}

// put escribe los Ref de ids seguidos desde id, con los encabezados de las páginas que cruza: un pwrite.
func (r refFile) put(id ID, refs ...Ref) error {
	start, end := offsetOf(id), offsetOf(id+ID(len(refs))-1)+EntrySize
	buf := make([]byte, end-start)
	for page := start/PageSize + 1; page*PageSize < end; page++ {
		binary.BigEndian.PutUint64(buf[page*PageSize-start:], uint64(page))
	}
	if start%PageSize == pageHeader {
		var head [8]byte
		binary.BigEndian.PutUint64(head[:], uint64(start/PageSize))
		if _, err := r.f.WriteAt(head[:], start-pageHeader); err != nil {
			return err
		}
	}
	for i, ref := range refs {
		encodeRef(buf[offsetOf(id+ID(i))-start:], ref)
	}
	_, err := r.f.WriteAt(buf, start)
	return err
}

// encodeRef escribe un Ref en una entrada de EntrySize bytes.
func encodeRef(b []byte, ref Ref) {
	binary.BigEndian.PutUint32(b[0:], ref.Version)
	binary.BigEndian.PutUint32(b[4:], ref.Segment)
	binary.BigEndian.PutUint32(b[8:], ref.Offset)
	binary.BigEndian.PutUint32(b[12:], ref.Length)
	binary.BigEndian.PutUint32(b[16:], ref.CRC)
	binary.BigEndian.PutUint16(b[20:], ref.Rsv)
	b[22] = byte(ref.Status)
	b[23] = ref.File
}

// decodeRef lee un Ref de una entrada.
func decodeRef(b []byte) Ref {
	return Ref{
		Version: binary.BigEndian.Uint32(b[0:]),
		Segment: binary.BigEndian.Uint32(b[4:]),
		Offset:  binary.BigEndian.Uint32(b[8:]),
		Length:  binary.BigEndian.Uint32(b[12:]),
		CRC:     binary.BigEndian.Uint32(b[16:]),
		Rsv:     binary.BigEndian.Uint16(b[20:]),
		Status:  int8(b[22]),
		File:    b[23],
	}
}

// active dice si el Ref es de un registro vigente.
func (r Ref) active() bool {
	return r.File != FileNone && r.Status == Active
}
