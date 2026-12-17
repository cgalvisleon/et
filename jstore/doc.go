// Package jstore guarda datos binarios por id denso, un store por modelo, sin tener en memoria nada que crezca con los
// ids: lo único en memoria es el struct State, de tamaño fijo (F-64, v4).
//
// # API
//
// Open(Options{Dir, Model, Version}) abre el store de un modelo y Close lo cierra. Insert(data) → id, Update(id,
// data) y Delete(id) escriben; Exists(id), Read(id) y ReadFrom(from, limit) leen sin candados; Compact(prune) y
// Doctor(Options) son mantenimiento. Insert y Update reciben any: []byte (o json.RawMessage) tal cual, string como
// texto, nil vacío y cualquier otro valor (et.Json, un struct) como JSON. Insert toma su id de un contador atómico y
// los ids no se reusan nunca; Update es ciego (no mira si el id existe, solo que ya se entregó); Delete lee el
// registro para copiarlo al .recycle.
//
// # Archivos del paquete
//
//	catalog.go   la API pública (envolturas delgadas)
//	store.go     Options, State, Store, Open (candado, .state, archivos en curso), reserva de ids y Op, Close
//	wal.go       el lote: líder, Op, el .wal con un fsync, aplicar .segment, .recycle y .ref, fsync diferido, y al
//	             abrir rehacer los .wal que quedaron
//	write.go     Insert, Update y Delete
//	read.go      Exists, Read y ReadFrom
//	compact.go   Compact
//	doctor.go    Doctor
//	record.go    el encabezado del registro y el del .wal; toBytes
//	ref.go       ID, Ref, Record y el .ref
//	state.go     el .state
//	files.go     carpetas y nombres
//	lock_*.go    flock (unix) y su versión vacía
//	msg.go       los errores
//
// Pruebas: store_test.go (TestInsertBench solo con JSTORE_BENCH=1).
//
// # Archivos y carpetas
//
//	<Dir>/<model>/data/<model>-<n>.segment   los Insert y Update, solo se anexa
//	<Dir>/<model>/data/<model>-<n>.recycle   la copia de cada eliminado
//	<Dir>/<model>/wal/<model>-<lote>.wal     un lote que aún no tiene fsync en los archivos de datos
//	<Dir>/<model>/refs/<model>.ref           el índice: páginas de 16 KB (16 B de encabezado + 682 entradas de 24 B)
//	<Dir>/<model>/refs/<model>.state         dos copias de 64 B; su flock es el candado del store
//
// # Registro (40 B + datos, big-endian)
//
//	byte  0 «JREC», 4 HdrCRC (CRC-32C de 8..39 sin el byte 38), 8 Op, 16 ID, 24 Version, 28 Length, 32 DataCRC,
//	36 Rsv (2), 38 Status (0 activo, -1 eliminado: Delete lo sobrescribe en el .segment), 39 Kind (0 Insert,
//	1 Update, 2 Delete)
//
// # .wal (40 B + los registros del lote en orden de Op)
//
//	byte  0 «JWAL», 4 HdrCRC (de 8..39), 8 Batch, 16 FirstOp, 24 Count (4), 28 Segment (4), 32 Offset (8)
//
// Segment y Offset dicen dónde empiezan en el .segment los Insert y Update del lote: rehacerlo escribe en el mismo
// lugar, así que rehacer dos veces deja lo mismo.
//
// # Entrada del .ref (24 B)
//
// El id i está en (i / 682) × 16384 + 16 + (i % 682) × 24:
//
//	byte 0 Version (4), 4 Segment (4), 8 Offset (4), 12 Length (4), 16 CRC (4), 20 Rsv (2),
//	22 Status (1), 23 File (1): 0 hueco, 1 .segment, 2 .recycle
//
// # .state (64 B por copia, dos copias por turnos)
//
//	byte 0 «JSTT», 4 CRC (de 8..63), 8 Seq, 16 StoreID, 24 LimitID, 32 LimitOp, 40 Version (4), 44 Rsv (2),
//	46 Fmt (2), 48 libres (16)
//
// Reserva ids y Op por bloques de 10.000 con un fsync por bloque; al abrir, NextID sigue desde LimitID (tras una
// caída queda un hueco de a lo más un bloque) y Close guarda los números exactos.
//
// # Escritura
//
// Los comandos esperan en un lote y el primero es el líder: en orden de llegada asigna los Op, escribe el .wal del
// lote sin búfer (un pwrite por encabezado y otro por datos, desde los datos del comando) y le hace un fsync; después
// escribe los registros en el .segment (o el .recycle), los Ref en el .ref y responde. El fsync del .segment, el
// .recycle y el .ref, y el borrado de sus .wal, se hacen cada 32 lotes y en Close. Un lote que no cabe en el .segment
// en curso se parte: cada tramo tiene su .wal. Open rehace los .wal que quedaron en orden de lote y descarta el roto
// (un lote que nunca se confirmó).
//
// # Lectura
//
// Read lee el Ref y el registro y verifica id, largo y CRC; si no coinciden (Compact lo movió) relee el Ref, y
// tras 8 intentos responde ErrCorrupt. ReadFrom fija el final en NextID, lee los Ref en tramos de 1.000, descarta
// huecos y eliminados sin leer sus datos y trae los registros cercanos de un archivo en un solo pread; next es el from
// de la página siguiente (0 = no hay más).
//
// # Compact y Doctor
//
// Compact(prune) sella el .segment en curso y copia lo vigente de cada sellado al final, por grupos de 1.000 registros
// con un turno de escritura cada uno: cada copia es durable antes que su Ref y el .ref antes de borrar el archivo
// viejo. Con prune, los Ref que apuntan a un .recycle sellado quedan como hueco y el archivo se borra. Doctor, con el
// store cerrado, rehace el .ref desde los .segment y .recycle (por id gana el Op mayor, llevado en un temporal en disco
// de 8 B por id), aplica los .wal, corta las colas rotas y rehace el .state.
package jstore
