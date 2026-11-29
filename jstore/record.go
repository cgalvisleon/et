package jstore

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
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
	// KindData: un registro con datos (Insert, Update, o una copia de Compact).
	KindData uint8 = 0
	// KindDelete: la lápida de un Delete (sin datos).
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
