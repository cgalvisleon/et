package jstore

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"
)

const (
	// recordHeader es el encabezado de un registro de segmento o de backup.
	recordHeader = 40
	// fileHeader es el encabezado de un archivo de segmento o de backup.
	fileHeader = 32
	// formatVersion es la versión del formato de los archivos.
	formatVersion = 1
)

const (
	// KindData: un registro con datos (Put, Set, o una copia de Compact).
	KindData uint8 = 0
	// KindDelete: la lápida de un Remove (sin datos).
	KindDelete uint8 = 1
	// KindRestore: la marca de un Restore (sin datos).
	KindRestore uint8 = 2
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// checksum es el CRC-32C de b.
func checksum(b []byte) uint32 {
	return crc32.Checksum(b, crcTable)
}

// record es el encabezado de un registro (40 B, big-endian):
//
//	byte  0  "JREC"        resincronizar tras una zona rota
//	byte  4  HeaderCRC (4) CRC-32C de los bytes 8..39
//	byte  8  LSN       (8) número de operación del nodo: entre dos registros de un id gana el mayor
//	byte 16  ID        (8)
//	byte 24  Version   (4) la del store al escribir
//	byte 28  Length    (4) largo de los datos (0 en una marca)
//	byte 32  DataCRC   (4) CRC-32C de los datos
//	byte 36  Node      (2) nodo que escribió
//	byte 38  Status    (1) 0 activo, -1 eliminado
//	byte 39  Kind      (1) 0 datos, 1 lápida, 2 restauración
type record struct {
	LSN     uint64
	ID      ID
	Version uint32
	Length  uint32
	DataCRC uint32
	Node    uint16
	Status  int8
	Kind    uint8
}

// encodeRecord arma el encabezado y los datos de un registro; calcula Length, DataCRC y HeaderCRC.
func encodeRecord(rec record, data []byte) []byte {
	rec.Length = uint32(len(data))
	rec.DataCRC = checksum(data)
	b := make([]byte, recordHeader+len(data))
	copy(b[0:4], "JREC")
	binary.BigEndian.PutUint64(b[8:], rec.LSN)
	binary.BigEndian.PutUint64(b[16:], uint64(rec.ID))
	binary.BigEndian.PutUint32(b[24:], rec.Version)
	binary.BigEndian.PutUint32(b[28:], rec.Length)
	binary.BigEndian.PutUint32(b[32:], rec.DataCRC)
	binary.BigEndian.PutUint16(b[36:], rec.Node)
	b[38] = byte(rec.Status)
	b[39] = rec.Kind
	binary.BigEndian.PutUint32(b[4:], checksum(b[8:recordHeader]))
	copy(b[recordHeader:], data)
	return b
}

// decodeRecord lee un encabezado; false si no es un registro o su CRC no coincide.
func decodeRecord(b []byte) (record, bool) {
	if len(b) < recordHeader || string(b[0:4]) != "JREC" {
		return record{}, false
	}
	if binary.BigEndian.Uint32(b[4:]) != checksum(b[8:recordHeader]) {
		return record{}, false
	}
	return record{
		LSN:     binary.BigEndian.Uint64(b[8:]),
		ID:      ID(binary.BigEndian.Uint64(b[16:])),
		Version: binary.BigEndian.Uint32(b[24:]),
		Length:  binary.BigEndian.Uint32(b[28:]),
		DataCRC: binary.BigEndian.Uint32(b[32:]),
		Node:    binary.BigEndian.Uint16(b[36:]),
		Status:  int8(b[38]),
		Kind:    b[39],
	}, true
}

// fileHead es el encabezado de un archivo de segmento («JSEG») o de backup («JBAK»), 32 B:
//
//	byte  0  magic    (4)
//	byte  4  formato  (2)
//	byte  6  Node     (2)
//	byte  8  Number   (4) el n del nombre
//	byte 12  StoreID  (8) el del store: un archivo de otro store no se abre
//	byte 20  Created  (8) ms Unix
//	byte 28  CRC      (4) CRC-32C de los bytes 0..27
type fileHead struct {
	Key     fileKey
	StoreID uint64
	Created int64
}

// magicOf da el magic de un archivo de segmento o de backup.
func magicOf(backup bool) string {
	if backup {
		return "JBAK"
	}
	return "JSEG"
}

// encode arma los 32 B del encabezado.
func (h fileHead) encode() []byte {
	b := make([]byte, fileHeader)
	copy(b[0:4], magicOf(h.Key.backup))
	binary.BigEndian.PutUint16(b[4:], formatVersion)
	binary.BigEndian.PutUint16(b[6:], h.Key.node)
	binary.BigEndian.PutUint32(b[8:], h.Key.num)
	binary.BigEndian.PutUint64(b[12:], h.StoreID)
	binary.BigEndian.PutUint64(b[20:], uint64(h.Created))
	binary.BigEndian.PutUint32(b[28:], checksum(b[:28]))
	return b
}

// checkFileHead verifica el encabezado de un archivo contra su nombre y el store.
func checkFileHead(b []byte, key fileKey, storeID uint64) error {
	if len(b) < fileHeader || string(b[0:4]) != magicOf(key.backup) || binary.BigEndian.Uint32(b[28:]) != checksum(b[:28]) {
		return fmt.Errorf("%w: encabezado de %s", ErrCorrupt, key.name())
	}
	if binary.BigEndian.Uint16(b[4:]) != formatVersion {
		return fmt.Errorf("%w: formato de %s", ErrCorrupt, key.name())
	}
	if binary.BigEndian.Uint16(b[6:]) != key.node || binary.BigEndian.Uint32(b[8:]) != key.num {
		return fmt.Errorf("%w: %s no coincide con su nombre", ErrCorrupt, key.name())
	}
	if binary.BigEndian.Uint64(b[12:]) != storeID {
		return fmt.Errorf("%w: %s es de otro store", ErrCorrupt, key.name())
	}
	return nil
}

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
