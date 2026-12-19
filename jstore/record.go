package jstore

import (
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
)

const (
	// recordHeader es el encabezado de un registro en el .segment, el .recycle y el .wal.
	recordHeader = 40
	// walHeader es el encabezado del .wal de un lote.
	walHeader = 40
	// walTrailer es el encabezado de la cola de Ref anteriores del .wal (con índices).
	walTrailer = 16
	// statusByte es el byte del Status en el encabezado del registro: Delete lo sobrescribe en el .segment.
	statusByte = 38
)

const (
	// KindInsert: el registro de un Insert.
	KindInsert uint8 = 0
	// KindUpdate: el registro de un Update.
	KindUpdate uint8 = 1
	// KindDelete: la copia que Delete deja en el .recycle.
	KindDelete uint8 = 2
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// checksum es el CRC-32C de b.
func checksum(b []byte) uint32 {
	return crc32.Checksum(b, crcTable)
}

// record es el encabezado de un registro (40 B, big-endian):
//
//	byte  0  "JREC"        para resincronizar tras una zona rota
//	byte  4  HdrCRC    (4) CRC-32C de los bytes 8..39 sin el 38 (el Status, que Delete sobrescribe)
//	byte  8  Op        (8) número de operación: entre dos registros de un id gana el mayor
//	byte 16  ID        (8)
//	byte 24  Version   (4) la del store al escribir
//	byte 28  Length    (4) largo de los datos
//	byte 32  DataCRC   (4) CRC-32C de los datos
//	byte 36  Rsv       (2) reservado
//	byte 38  Status    (1) 0 activo, -1 eliminado
//	byte 39  Kind      (1) 0 Insert, 1 Update, 2 Delete
type record struct {
	Op      uint64
	ID      ID
	Version uint32
	Length  uint32
	DataCRC uint32
	Status  int8
	Kind    uint8
}

// headerCRC es el CRC del encabezado sin el byte del Status.
func headerCRC(b []byte) uint32 {
	sum := crc32.Update(0, crcTable, b[8:statusByte])
	return crc32.Update(sum, crcTable, b[statusByte+1:recordHeader])
}

// encodeHeader escribe en b (40 B) el encabezado de rec para data; calcula Length, DataCRC y HdrCRC.
func encodeHeader(b []byte, rec record, data []byte) {
	copy(b[0:4], "JREC")
	binary.BigEndian.PutUint64(b[8:], rec.Op)
	binary.BigEndian.PutUint64(b[16:], uint64(rec.ID))
	binary.BigEndian.PutUint32(b[24:], rec.Version)
	binary.BigEndian.PutUint32(b[28:], uint32(len(data)))
	binary.BigEndian.PutUint32(b[32:], checksum(data))
	b[36], b[37] = 0, 0
	b[statusByte] = byte(rec.Status)
	b[39] = rec.Kind
	binary.BigEndian.PutUint32(b[4:], headerCRC(b))
}

// decodeHeader lee un encabezado; false si no es un registro o su CRC no coincide.
func decodeHeader(b []byte) (record, bool) {
	if len(b) < recordHeader || string(b[0:4]) != "JREC" || binary.BigEndian.Uint32(b[4:]) != headerCRC(b) {
		return record{}, false
	}
	return record{
		Op:      binary.BigEndian.Uint64(b[8:]),
		ID:      ID(binary.BigEndian.Uint64(b[16:])),
		Version: binary.BigEndian.Uint32(b[24:]),
		Length:  binary.BigEndian.Uint32(b[28:]),
		DataCRC: binary.BigEndian.Uint32(b[32:]),
		Status:  int8(b[statusByte]),
		Kind:    b[39],
	}, true
}

// walHead es el encabezado del .wal de un lote (40 B, big-endian):
//
//	byte  0  "JWAL"
//	byte  4  HdrCRC  (4) CRC-32C de los bytes 8..39
//	byte  8  Batch   (8) el número del lote
//	byte 16  FirstOp (8) el Op del primer registro
//	byte 24  Count   (4) cuántos registros trae
//	byte 28  Segment (4) el .segment donde empiezan sus Insert y Update
//	byte 32  Offset  (8) dónde empiezan en ese .segment: rehacer el lote escribe en el mismo lugar
type walHead struct {
	Batch   uint64
	FirstOp uint64
	Count   uint32
	Segment uint32
	Offset  int64
}

// encode arma los 40 B del encabezado.
func (h walHead) encode() []byte {
	b := make([]byte, walHeader)
	copy(b[0:4], "JWAL")
	binary.BigEndian.PutUint64(b[8:], h.Batch)
	binary.BigEndian.PutUint64(b[16:], h.FirstOp)
	binary.BigEndian.PutUint32(b[24:], h.Count)
	binary.BigEndian.PutUint32(b[28:], h.Segment)
	binary.BigEndian.PutUint64(b[32:], uint64(h.Offset))
	binary.BigEndian.PutUint32(b[4:], checksum(b[8:walHeader]))
	return b
}

// decodeWalHead lee el encabezado de un .wal; false si está roto.
func decodeWalHead(b []byte) (walHead, bool) {
	if len(b) < walHeader || string(b[0:4]) != "JWAL" || binary.BigEndian.Uint32(b[4:]) != checksum(b[8:walHeader]) {
		return walHead{}, false
	}
	return walHead{
		Batch:   binary.BigEndian.Uint64(b[8:]),
		FirstOp: binary.BigEndian.Uint64(b[16:]),
		Count:   binary.BigEndian.Uint32(b[24:]),
		Segment: binary.BigEndian.Uint32(b[28:]),
		Offset:  int64(binary.BigEndian.Uint64(b[32:])),
	}, true
}

/**
* toBytes convierte data en los bytes que se guardan: []byte (o json.RawMessage) tal cual, string como texto, nil vacío
* y cualquier otro valor como JSON.
* @param data any
* @return []byte, error: el de json.Marshal si el valor no se puede codificar
**/
func toBytes(data any) ([]byte, error) {
	switch v := data.(type) {
	case nil:
		return nil, nil
	case []byte:
		return v, nil
	case json.RawMessage:
		return v, nil
	case string:
		return []byte(v), nil
	}
	return json.Marshal(data)
}
