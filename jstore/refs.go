package jstore

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
)

// ID es un id denso del store: 0, 1, 2…; su entrada está en la página id / PerPage.
type ID uint64

// Ref dice dónde están los datos de un id y en qué estado.
type Ref struct {
	Version uint32 // versión del contenido: la define quien guarda
	Segment uint32 // n del archivo segment-n
	Offset  uint32 // inicio del registro en el segmento
	Length  uint32 // largo de los datos
	CRC     uint32 // CRC-32C de los datos
	Node    uint16 // nodo que escribió el registro
	Status  int8   // Active o Deleted
	File    uint8  // dónde está el registro: FileSegment o FileBackup; FileNone = hueco (el id no existe)
}

// Entry es un id con su Ref, lo que devuelve Get.
type Entry struct {
	ID  ID
	Ref Ref
}

const (
	// Active: el registro está vigente.
	Active int8 = 0
	// Deleted: el registro fue eliminado.
	Deleted int8 = -1

	// FileNone: la entrada es un hueco, el id no existe.
	FileNone uint8 = 0
	// FileSegment: el registro está en segment-<Node>-<Segment>.
	FileSegment uint8 = 1
	// FileBackup: el registro está en backup-<Node>-<Segment>.
	FileBackup uint8 = 2

	// EntrySize es lo que mide una entrada en el archivo.
	EntrySize = 24
	// PageSize es el tamaño de una página del archivo (16 KB).
	PageSize = 16 << 10
	// PerPage es cuántas entradas caben en una página: 682 (16 B de encabezado + 682 × 24 = 16 KB).
	PerPage = (PageSize - pageHeader) / EntrySize
	// MaxCount es el máximo de refs por Put o Get (unos 1,5 MB de entradas).
	MaxCount = 1 << 16

	pageHeader = 16 // número de página (8) + 8 reservados
	statusAt   = 22 // byte del Status dentro de la entrada
	fileAt     = 23 // byte del archivo: 0 hueco, 1 segmento, 2 backup
	maxID      = ID(math.MaxInt64/PageSize)*PerPage - MaxCount
)

// Refs es el archivo de referencias.
type Refs struct {
	f *os.File
}

/**
* OpenRefs abre el archivo de referencias, o lo crea si no existe.
* @param path string
* @return *Refs, error
**/
func OpenRefs(path string) (*Refs, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	return &Refs{f: f}, nil
}

/**
* Close cierra el archivo.
* @return error
**/
func (r *Refs) Close() error {
	return r.f.Close()
}

/**
* Put escribe a ciegas refs en los ids continuos desde id (sin leer lo que había) y hace un fsync.
* @param id ID: el id del primer ref
* @param refs ...Ref: refs[i] queda en id + i
* @return error
**/
func (r *Refs) Put(id ID, refs ...Ref) error {
	if err := r.write(id, refs); err != nil {
		return err
	}
	return r.f.Sync()
}

/**
* Get lee n ids continuos desde id con una sola lectura; devuelve solo los que tienen entrada.
* @param id ID: el primer id
* @param n int: cuántos ids leer
* @return []Entry, error
**/
func (r *Refs) Get(id ID, n int) ([]Entry, error) {
	if n <= 0 || n > MaxCount {
		return nil, ErrCount
	}
	if id > maxID {
		return nil, ErrID
	}
	start, end := spanOf(id, n)
	buf, err := r.readAt(start, end-start)
	if err != nil {
		return nil, err
	}

	result := []Entry{}
	for i := 0; i < n; i++ {
		ref, ok := entryAt(buf, offsetOf(id+ID(i))-start)
		if ok {
			result = append(result, Entry{ID: id + ID(i), Ref: ref})
		}
	}
	return result, nil
}

// write valida y escribe refs continuos desde id con un solo pwrite, sin fsync.
func (r *Refs) write(id ID, refs []Ref) error {
	if len(refs) == 0 || len(refs) > MaxCount {
		return ErrCount
	}
	if id > maxID {
		return ErrID
	}
	start, buf := encodeRun(id, refs)
	_, err := r.f.WriteAt(buf, start)
	return err
}

// writeStatus escribe a ciegas solo el byte Status de la entrada de id.
func (r *Refs) writeStatus(id ID, status int8) error {
	_, err := r.f.WriteAt([]byte{byte(status)}, offsetOf(id)+statusAt)
	return err
}

// clear deja la entrada de id como hueco.
func (r *Refs) clear(id ID) error {
	_, err := r.f.WriteAt(make([]byte, EntrySize), offsetOf(id))
	return err
}

// entry lee la entrada de un id; false si es un hueco.
func (r *Refs) entry(id ID) (Ref, bool, error) {
	buf, err := r.readAt(offsetOf(id), EntrySize)
	if err != nil {
		return Ref{}, false, err
	}
	ref, ok := entryAt(buf, 0)
	return ref, ok, nil
}

// readAt lee size bytes desde off; el final del archivo no es error: devuelve lo leído.
func (r *Refs) readAt(off, size int64) ([]byte, error) {
	buf := make([]byte, size)
	n, err := r.f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

// pageOf da la página de un id.
func pageOf(id ID) int64 {
	return int64(id / PerPage)
}

// offsetOf da la posición de la entrada de un id: su página, el encabezado y su lugar en ella.
func offsetOf(id ID) int64 {
	return pageOf(id)*PageSize + pageHeader + int64(id%PerPage)*EntrySize
}

// spanOf da los bytes [start, end) que cubren las entradas de id a id + n - 1.
func spanOf(id ID, n int) (int64, int64) {
	return offsetOf(id), offsetOf(id+ID(n)-1) + EntrySize
}

// encodeRun arma los bytes de refs continuos desde id, con los encabezados de las páginas que cruza.
func encodeRun(id ID, refs []Ref) (int64, []byte) {
	start, end := spanOf(id, len(refs))
	buf := make([]byte, end-start)
	for page := start/PageSize + 1; page*PageSize < end; page++ {
		binary.BigEndian.PutUint64(buf[page*PageSize-start:], uint64(page))
	}
	for i, ref := range refs {
		encode(buf[offsetOf(id+ID(i))-start:], ref)
	}
	return start, buf
}

// entryAt lee la entrada en off de buf; false si no alcanza o es un hueco.
func entryAt(buf []byte, off int64) (Ref, bool) {
	if off+EntrySize > int64(len(buf)) {
		return Ref{}, false
	}
	entry := buf[off : off+EntrySize]
	if entry[fileAt] == FileNone {
		return Ref{}, false
	}
	return decode(entry), true
}

// encode escribe un Ref en una entrada de EntrySize bytes (sin File, la entrada queda en el segmento).
func encode(b []byte, ref Ref) {
	binary.BigEndian.PutUint32(b[0:], ref.Version)
	binary.BigEndian.PutUint32(b[4:], ref.Segment)
	binary.BigEndian.PutUint32(b[8:], ref.Offset)
	binary.BigEndian.PutUint32(b[12:], ref.Length)
	binary.BigEndian.PutUint32(b[16:], ref.CRC)
	binary.BigEndian.PutUint16(b[20:], ref.Node)
	b[statusAt] = byte(ref.Status)
	b[fileAt] = ref.File
	if ref.File == FileNone {
		b[fileAt] = FileSegment
	}
}

// decode lee un Ref de una entrada.
func decode(b []byte) Ref {
	return Ref{
		Version: binary.BigEndian.Uint32(b[0:]),
		Segment: binary.BigEndian.Uint32(b[4:]),
		Offset:  binary.BigEndian.Uint32(b[8:]),
		Length:  binary.BigEndian.Uint32(b[12:]),
		CRC:     binary.BigEndian.Uint32(b[16:]),
		Node:    binary.BigEndian.Uint16(b[20:]),
		Status:  int8(b[statusAt]),
		File:    b[fileAt],
	}
}
