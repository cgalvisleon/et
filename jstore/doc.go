// Package jstore guarda datos binarios por id denso, un store por modelo, sin tener en memoria nada que crezca con los
// ids: lo único en memoria es el struct State, de tamaño fijo, y el encabezado de cada índice (F-64, v4).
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
// Índices: CreateIndex(IndexDef{Name, Fields, Kind, Unique}), DropIndex(name), Indexes(), Find(name, value, limit),
// Range(name, from, to, limit, after) y Count(name, value). Dos tipos detrás de una misma interfaz privada (method:
// add, remove, admit, commit, find, countOf, holder, build, ready, sync, shrink): el ordenado (IndexSorted, B+tree
// copy-on-write de uno o varios campos, opcionalmente único) y el bitmap (IndexBitmap, un campo de a lo más 256
// valores distintos). Field es una ruta en el JSON («a.b»).
//
// # Archivos del paquete
//
//	catalog.go   la API pública (envolturas delgadas)
//	store.go     Options, State, Store, Open (candado, .state, archivos en curso), reserva de ids y Op, Close
//	wal.go       el lote: líder, Op, el .wal con un fsync, aplicar .segment, .recycle y .ref, fsync diferido, y al
//	             abrir rehacer los .wal que quedaron
//	write.go     Insert, Update y Delete
//	read.go      Exists, Read y ReadFrom
//	index.go     IndexDef, la interfaz method, las definiciones (.index), CreateIndex en línea, DropIndex, Find,
//	             Range, Count y lo que el camino de escritura hace con los índices (claves, únicos, rehacer)
//	value.go     valores indexados: rutas, normalización y codificación que conserva el orden
//	btree.go     el índice ordenado (B+tree copy-on-write en disco)
//	bitmap.go    el índice bitmap
//	compact.go   Compact
//	doctor.go    Doctor
//	record.go    el encabezado del registro y el del .wal; toBytes
//	ref.go       ID, Ref, Record y el .ref
//	state.go     el .state
//	files.go     carpetas y nombres
//	lock_*.go    flock (unix) y su versión vacía
//	msg.go       los errores
//
// Pruebas: store_test.go e index_test.go (TestInsertBench y TestIndexBench solo con JSTORE_BENCH=1).
//
// # Archivos y carpetas
//
//	<Dir>/<model>/data/<model>-<n>.segment   los Insert y Update, solo se anexa
//	<Dir>/<model>/data/<model>-<n>.recycle   la copia de cada eliminado
//	<Dir>/<model>/wal/<model>-<lote>.wal     un lote que aún no tiene fsync en los archivos de datos
//	<Dir>/<model>/refs/<model>.ref           el índice: páginas de 16 KB (16 B de encabezado + 682 entradas de 24 B)
//	<Dir>/<model>/refs/<model>.state         dos copias de 64 B; su flock es el candado del store
//	<Dir>/<model>/index/<model>.index        las definiciones de los índices listos (JSON, se reemplaza con rename)
//	<Dir>/<model>/index/<model>-<name>.btree un índice ordenado
//	<Dir>/<model>/index/<model>-<name>.bitmap un índice bitmap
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
// lugar, así que rehacer dos veces deja lo mismo. Con índices, si el tramo tiene un Update, después de los registros
// va una cola: «JOLD» (4), CRC-32C de lo que sigue (4), Count (4), libre (4) y Count Ref de 24 B, el de la versión
// anterior de cada Update (cero en los demás): rehacer los índices la lee para quitar la clave vieja.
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
// escribe los registros en el .segment (o el .recycle), los Ref en el .ref y responde. El líder escribe un solo
// lote y pasa el turno al primer comando que llegó mientras tanto: con escritura constante nadie queda escribiendo
// lotes ajenos. El fsync del .segment, el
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
// # Índices
//
// Clave: los valores de los campos codificados uno tras otro (null 0x01; booleano 0x02 + 0/1; número 0x03 + 8 B del
// float64 con el bit de signo invertido si es positivo o todos invertidos si es negativo; texto 0x04 + sus bytes con
// 0x00 escrito 0x00 0xFF + 0x00 0x01), así comparar bytes es comparar valores (null < booleanos < números < textos),
// y al final el id (8 B), así los valores repetidos no chocan. Las fechas van como texto ISO 8601. Un campo ausente o
// null, un objeto o una lista no entran: en un índice de un campo el registro no entra; en uno de varios entra con
// null en ese lugar si al menos un campo tiene valor, y un único no compara las claves con null. Tope: 1.024 B por
// clave en el ordenado, 200 B por valor en el bitmap (ErrIndexKey).
//
// Encabezado de .btree y .bitmap: dos copias de 64 B como el .state, «JBTR»/«JBMP» (4), CRC-32C de 8..63 (4), Seq
// (8) y el cuerpo. Ordenado: 16 Applied (8), 24 Root (4), 28 Pages (4), 32 Live (4), 36 Count (8), 44 Fmt (2).
// Bitmap: 16 Applied (8), 24 Values (2), 26 Fmt (2). Applied es el último Op aplicado al índice.
//
// .btree: la página 0 tiene el encabezado; las demás, de 4 KB: byte 0 kind (1 hoja, 2 rama), 2 n (2), 4 CRC-32C de
// 8..4095 (4), 8 las n posiciones de sus entradas (2 B cada una) y las entradas (hoja: largo (2) y clave; rama: hijo
// (4), largo (2) y la clave menor de ese hijo; la de la primera no se usa). El líder copia cada página que cambia
// (copy-on-write) y al final de cada tramo publica la raíz nueva con un puntero atómico; el lector toma la raíz y
// recorre sin candados. Una página liberada se reusa cuando ningún lector tiene una versión que la vea y la raíz del
// encabezado asegurado ya no la usa; tras cerrar o caerse, las libres se pierden hasta compactar. Las hojas vacías se
// quitan pero no se juntan hojas medio vacías. Compact reescribe el árbol denso (hojas al 90 %) en un archivo nuevo
// cuando pasa del doble de páginas de las que usa, en un turno de escritura; el archivo viejo lo siguen leyendo
// quienes lo tengan.
//
// .bitmap: 128 la lista de valores (largo (2) y valor, en orden de llegada: su posición es su bloque), hasta 64 KB;
// desde 64 KB las páginas de bits: la del tramo t (32.768 ids) y el valor v está en 64 KB + (t × 256 + v) × 4 KB y el
// bit del id i es el bit i % 8 del byte (i % 32.768) / 8. Un valor que no aparece en un tramo es un hueco del archivo.
//
// Escritura: quien llama saca los valores de los campos (de su et.Json o map sin leer JSON) y, en Update y Delete,
// lee el registro vigente y sus claves; el líder solo revisa que el Ref no haya cambiado (si cambió, lee el registro
// él), rechaza antes de dar el Op el comando que choca en un único (ErrDuplicate, también contra otro del mismo lote)
// o no cabe en el bitmap (ErrIndexFull), y después de escribir cada tramo ordena sus claves y las escribe en cada
// índice una vez. Sin WAL propio: los índices se aseguran (fsync de las páginas y luego del encabezado) en el mismo
// settle que el .ref, antes de borrar los .wal; Open rehace en cada índice los registros de los .wal con Op mayor que
// su Applied, y un índice con el encabezado dañado o atrasado se reconstruye desde los datos al abrir. CreateIndex
// pone el índice en la lista (el líder ya le aplica cada lote) y agrega los registros existentes por grupos de 1.000,
// cada uno en un turno de escritura; el índice entra al .index al terminar (si el proceso cae antes, Open borra su
// archivo). DropIndex lo saca de la lista y del .index y borra su archivo.
//
// # Compact y Doctor
//
// Compact(prune) sella el .segment en curso y copia lo vigente de cada sellado al final, por grupos de 1.000 registros
// con un turno de escritura cada uno: cada copia es durable antes que su Ref y el .ref antes de borrar el archivo
// viejo. Con prune, los Ref que apuntan a un .recycle sellado quedan como hueco y el archivo se borra. Doctor, con el
// store cerrado, rehace el .ref desde los .segment y .recycle (por id gana el Op mayor, llevado en un temporal en disco
// de 8 B por id), aplica los .wal, corta las colas rotas, rehace el .state y reconstruye los índices definidos.
package jstore
