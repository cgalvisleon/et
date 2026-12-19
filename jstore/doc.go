// Package jstore guarda datos binarios por id denso, un store por modelo, sin tener en memoria nada que crezca con los
// ids: lo único en memoria es el struct State, de tamaño fijo, y el encabezado de cada índice (F-64, v4).
//
// # API
//
// Open(Options{Dir, Model, Version}) abre el store de un modelo y Close lo cierra. Insert(data) → id,
// InsertMany(datas) → ids, Update(id, data), Delete(id), Batch(ops) → ids, UpdateIf(id, data, op) y DeleteIf(id, op)
// escriben; Exists(id), Read(id), ReadMany(ids) y ReadFrom(from, limit) leen sin candados (cada Record trae su Op);
// Len() y Empty() dan los registros activos en O(1) (un contador en memoria, guardado en el .state por Close);
// ReadOps(from, limit), Retain(op) y Gone() dan los cambios en orden de Op para replicar; Compact(prune) y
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
//	store.go     Options, State, Store, Open (candado, .state, archivos en curso), reserva de ids y Op, Close, el
//	             contador de activos (Len, Empty)
//	wal.go       el lote: líder, Op, el .wal con un fsync, aplicar .segment, .recycle y .ref, fsync diferido, y al
//	             abrir rehacer los .wal que quedaron
//	write.go     Insert, InsertMany, Update, Delete, Batch, UpdateIf y DeleteIf
//	read.go      Exists, Read, ReadMany y ReadFrom
//	seq.go       el seqlock (gate): las lecturas de varios registros no ven a medias un InsertMany o un Batch
//	ops.go       ReadOps, Retain y Gone: el recorrido en orden de Op de los .segment y .recycle y el .ops
//	index.go     IndexDef, la interfaz method, las definiciones (.index), CreateIndex (el bitmap en línea), DropIndex,
//	             Find, Range, Count y lo que el camino de escritura hace con los índices (claves, únicos, rehacer)
//	build.go     el ordenado en bloque: corte, recorrido en paralelo, orden por tramos, árbol de abajo hacia arriba,
//	             bitácora del líder y puesta al día (CreateIndex, reconstruir al abrir y Doctor)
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
// Pruebas: store_test.go, index_test.go, many_test.go, bulk_test.go, batch_test.go, seq_test.go y ops_test.go
// (TestInsertBench, TestIndexBench, TestManyBench, TestCreateIndexBench, TestBatchBench, TestReadManyBench y
// TestReadOpsBench solo con JSTORE_BENCH=1).
//
// # Archivos y carpetas
//
//	<Dir>/<model>/data/<model>-<n>.segment   los Insert y Update, solo se anexa
//	<Dir>/<model>/data/<model>-<n>.recycle   la copia de cada eliminado
//	<Dir>/<model>/wal/<model>-<lote>.wal     un lote que aún no tiene fsync en los archivos de datos
//	<Dir>/<model>/refs/<model>.ref           el índice: páginas de 16 KB (16 B de encabezado + 682 entradas de 24 B)
//	<Dir>/<model>/refs/<model>.state         dos copias de 64 B; su flock es el candado del store
//	<Dir>/<model>/refs/<model>.ops           índice disperso Op → posición de ReadOps (entradas de 40 B)
//	<Dir>/<model>/index/<model>.index        las definiciones de los índices listos (JSON, se reemplaza con rename)
//	<Dir>/<model>/index/<model>-<name>.btree un índice ordenado
//	<Dir>/<model>/index/<model>-<name>.bitmap un índice bitmap
//	<Dir>/<model>/index/<model>-<name>*.run   temporal de CreateIndex: un tramo de claves ordenadas
//	<Dir>/<model>/index/<model>-<name>*.build temporal de CreateIndex: el árbol en bloque antes de su rename
//
// # Registro (40 B + datos, big-endian)
//
//	byte  0 «JREC», 4 HdrCRC (CRC-32C de 8..39 sin el byte 38), 8 Op, 16 ID, 24 Version, 28 Length, 32 DataCRC,
//	36 Flags (1), 37 Rsv (1), 38 Status (0 activo, -1 eliminado: Delete lo sobrescribe en el .segment), 39 Kind
//	(0 Insert, 1 Update, 2 Delete)
//
// Flags (desde 2026-12-19; antes era reservado y vale 0): bit 0 flagMore, el comando (InsertMany o Batch) sigue en el
// registro de Op siguiente; el último registro de un comando, y uno suelto, lo llevan en 0. Está dentro del HdrCRC.
//
// # .wal (56 B + los registros del lote en orden de Op)
//
//	byte  0 «JWL2», 4 HdrCRC (de 8..55), 8 Batch, 16 FirstOp, 24 Count (4), 28 Segment (4), 32 Offset (8),
//	40 Recycle (4), 44 RecOffset (8), 52 libre (4)
//
// Segment y Offset dicen dónde empiezan en el .segment los Insert y Update del lote, y Recycle y RecOffset dónde
// empiezan en el .recycle sus Delete: rehacerlo escribe en el mismo lugar (place repite la rotación del .recycle desde
// ese punto con el mismo SegmentSize), así que rehacer dos veces deja lo mismo y un Delete nunca queda dos veces en el
// .recycle. El «JWAL» de antes (40 B, hasta Offset) se sigue leyendo; sus Delete se rehacen al final del .recycle si
// su Ref no apunta ya a su copia. Con índices, si el tramo tiene un Update, después de los registros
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
// # .state (128 B por copia desde el Fmt 3, dos copias por turnos)
//
//	byte 0 «JSTT», 4 CRC (de 8..127), 8 Seq, 16 StoreID, 24 LimitID, 32 LimitOp, 40 Version (4), 44 Rsv (2),
//	46 Fmt (2), 48 Retain (8), 56 Gone (8), 64 Active (8), 72 Flags (4: bit 0 Clean), 76..127 libres
//
// Las copias van en 0 y 128. El Fmt 1 y el 2 tenían copias de 64 B (en 0 y 64, CRC de 8..63); read mira las tres
// posiciones y vale la copia válida de Seq mayor. Al pasar a Fmt 3, la primera copia va a 128 (Seq impar) y no pisa las
// dos viejas. Fmt 2 desde 2026-12-19 (en el 1 los bytes 48..63 eran libres, en cero): Open de un store de Fmt 1 toma
// Retain 0 y, si están todos los .segment y .recycle desde el 1 (Compact nunca borró uno), Gone 0; si no, Gone =
// NextOp + 1 (la historia de antes no se puede dar). Fmt 3 desde 2026-12-19. La primera reserva del bloque al abrir lo
// guarda ya en Fmt 3.
//
// # Registros activos (Len, Empty)
//
// El Store lleva en memoria cuántos registros activos hay (insertados y no eliminados). El líder sabe en plan si el id
// estaba activo antes de cada comando (Delete y el Update estricto ya lo exigieron; Insert y el Update ciego leen su
// Ref o lo que el lote ya escribió del id: un Update ciego revive un eliminado o un hueco y puede entrar antes que el
// Insert de su id) y publish suma la diferencia de cada tramo al escribir sus Ref. Un comando que falla (un Batch o un
// InsertMany revertido) no llega a un tramo: no cuenta. Compact no cambia la cuenta (mueve activos; prune deja huecos
// donde había eliminados).
//
// Active vale solo con Clean: lo escriben Close, con todo asegurado, y Doctor, que cuenta desde el .ref que reconstruyó.
// Open quita Clean en la primera reserva, antes de cualquier escritura. Si al abrir el .state no tiene Clean (una
// caída), es de antes del Fmt 3 o hubo .wal que rehacer, Open cuenta recorriendo el .ref después de rehacer los .wal:
// O(NextID), 24 B por id en preads de 1 MB (unos 24 MB por millón de ids). Contar desde el .ref ya rehecho hace la
// recuperación idempotente: no suma deltas de los .wal.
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
// en curso se parte: cada tramo tiene su .wal, pero un comando nunca se parte (si no cabe en el .segment en curso,
// su tramo empieza en uno nuevo). Open rehace los .wal que quedaron en orden de lote y descarta el roto (un lote que
// nunca se confirmó).
//
// InsertMany(datas) es un solo comando con un registro por dato: entra a un lote, va entero en un tramo (un .wal) y
// espera un solo fsync. Todo o nada:
//   - quien llama codifica cada dato, saca sus valores indexados y revisa que juntos quepan en un .segment vacío
//     (ErrTooLarge), que no sean más de MaxCount (ErrCount) y que no repitan entre ellos un valor de un índice único
//     (ErrDuplicate); si algo falla no se toma ningún id;
//   - después toma n ids seguidos del contador (consecutivos, en el orden de datas) y entra al lote; el líder revisa
//     todos los registros contra los índices (único contra lo guardado y contra otros comandos del lote, tope del
//     bitmap) antes de dar ningún Op: si uno falla, el comando entero responde el error y sus ids quedan como hueco;
//   - un .wal roto no se rehace, así que tras una caída el comando queda entero o no queda.
//
// Con datas vacío responde nil, nil.
//
// # Batch y control optimista
//
// Batch(ops) es, como InsertMany, un solo comando con un registro por op (BatchOp{Kind, ID, Data, IfOp}; Kind es
// KindInsert, KindUpdate o KindDelete): entra a un lote, va entero en un tramo (un .wal, nunca partido entre .segment)
// y espera un solo fsync. Devuelve los ids de los Insert, consecutivos y en el orden de ops. Todo o nada:
//   - quien llama codifica cada Data, saca sus valores indexados y, en Update y Delete, lee el registro vigente y sus
//     claves; rechaza antes de tomar ids un tipo inválido (ErrOpKind), un id que no se ha entregado (ErrNotFound), un
//     registro que no cabe o que juntos no caben en un .segment vacío (ErrTooLarge), el error de json.Marshal, un id
//     repetido entre los Update y Delete (ErrRepeated) y más de MaxCount ops (ErrCount);
//   - el líder, bajo writeMu, planea las ops en orden: cada Update y Delete exige su id activo (ErrNotFound) y, con
//     IfOp distinto de 0, que su Op vigente sea IfOp (ErrConflict); cada clave nueva se revisa contra los únicos
//     (lo guardado, los comandos del lote ya planeados y las ops anteriores del Batch: un valor que soltó una op
//     anterior se puede tomar) y el tope del bitmap. Si una op falla, el líder devuelve el NextOp y lo que el grupo
//     anotó de los únicos del lote (batchIndex.save/restore), así que no queda ningún Op dado ni ningún valor tomado
//     o suelto; el comando responde *OpError{Index, Err} y los ids de sus Insert quedan como hueco;
//   - un .wal roto no se rehace y, con índices, su cola «JOLD» lleva el Ref anterior de cada Update, así que tras una
//     caída el Batch queda entero o no queda, también en los índices.
//
// Ops repetidas: un id puede aparecer una sola vez entre los Update y Delete de un Batch (ErrRepeated). Aplicarlas en
// orden encadenando la versión no sirve: quien llama no conoce el Op que dará la primera, así que un IfOp en la segunda
// siempre chocaría; una transacción escribe el estado final de cada id.
//
// Versión de un registro: es su Op, el número de la operación que lo escribió (único y creciente en el store; Compact
// y Doctor lo conservan porque copian el registro tal cual). Read, ReadMany y ReadFrom lo dan en Record.Op;
// UpdateIf(id, data, op) y DeleteIf(id, op) son un comando suelto con esa condición (0 en UpdateIf solo exige el id
// activo, a diferencia de Update, que es ciego). Para comparar, el líder lee el Op del encabezado (40 B) del registro
// del Ref vigente, o el de lo que el mismo lote ya escribió de ese id; un comando sin condición no lee nada de más.
//
// Visibilidad: las lecturas no toman candados. Mientras el líder escribe un tramo, primero van los registros al
// .segment y al .recycle (los lectores no los ven: ningún Ref apunta a ellos) y las páginas nuevas de los índices
// (stage: el ordenado escribe sus páginas copy-on-write sin publicar la raíz, el bitmap prepara en memoria los bytes
// que cambia); después se publica (publish): los Ref en el .ref, un pwrite por cada tramo de ids seguidos, la raíz de
// cada ordenado (un puntero atómico) y los bytes del bitmap (expose). Si el tramo tiene un comando de varios registros
// (InsertMany o Batch), la publicación va dentro de una ventana impar de un seqlock (gate, seq.go): el líder pone el
// contador en impar y toma mu, publica, y lo deja en par y suelta mu. La ventana solo cubre la publicación (no el
// fsync del .wal ni la escritura de datos ni las páginas del árbol).
//
// ReadMany y ReadFrom leen los Ref dentro del seqlock: leen el contador antes y después y repiten si era impar o
// cambió; tras stableTries (4) intentos toman mu en lectura, así esperan a lo más una publicación y no giran sin fin
// bajo escritura constante (un lector con mu tomado detiene al líder solo lo que dura su lectura de Ref). Los registros
// se traen después, fuera del seqlock: un registro no cambia en su lugar (solo el byte de Status, que no se usa al
// leer), así que basta con que los Ref sean de un mismo momento. Si uno no coincide con su Ref (Compact lo movió o
// borró su archivo) se repite todo con mu tomado, y ahí sí se relee con Read. Find, Range y Count corren enteros dentro
// del seqlock (la raíz y los bits). Resultado: ninguna de esas lecturas ve un comando a medias, y cuando Batch responde
// todo está visible para cualquier lectura que empiece después. No es una foto: dos lecturas seguidas pueden ver
// estados distintos, y Find seguido de ReadMany no es atómico.
//
// Read (y Exists) de un id no usa el seqlock: lee un Ref y su registro, y un comando nunca deja dos versiones del mismo
// id (un id va una sola vez entre los Update y Delete de un Batch), así que ve la versión anterior o la nueva entera; no
// hay «medio comando» que ver con un solo id. Los comandos de un registro (Insert, Update, Delete) no abren la ventana.
//
// Una foto de verdad (leer en un Op fijo) necesita además llegar a la versión anterior de un id, que hoy solo está en
// el .segment sin nada que apunte a ella: un Ref anterior en el encabezado del registro o en la cola del .wal, o un
// .ref por versión.
//
// # Lectura
//
// Read lee el Ref y el registro y verifica id, largo y CRC; si no coinciden (Compact lo movió) relee el Ref, y
// tras 8 intentos responde ErrCorrupt. ReadFrom fija el final en NextID, lee los Ref en tramos de 1.000, descarta
// huecos y eliminados sin leer sus datos y trae los registros cercanos de un archivo en un solo pread; next es el from
// de la página siguiente (0 = no hay más).
//
// ReadMany(ids) (a lo más MaxCount) ordena los ids sin repetir y lee sus Ref en un pread por tramo de ids cercanos (a
// menos de 64 entre uno y otro, hasta 1.000 por tramo); ordena los activos por archivo y posición y trae en un pread
// los de un archivo que están a menos de 4 KB, sin pasar de 1 MB por pread (un registro más grande va solo); verifica
// cada uno como Read (si no coincide, lo lee con Read) y responde uno por id pedido, en ese orden. El que no existe,
// es un hueco o está eliminado va con Status Deleted y Data nil; un repetido lleva su propia copia de Data. ReadFrom
// usa el mismo agrupado con 64 KB de distancia (sus ids suelen estar seguidos).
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
// CreateIndex del ordenado (y su reconstrucción al abrir y en Doctor) es en bloque (build.go):
//  1. bajo writeMu fija el corte (NextID), pone el índice en la lista en construcción y le da una bitácora: desde
//     ahí el líder no escribe su árbol sino que anota cada cambio (clave y si se agrega o quita) y, al planear, los
//     ids menores que el corte que cambian;
//  2. sin writeMu recorre con ReadFrom los activos de ids menores que el corte; las claves se sacan del JSON en
//     paralelo (una goroutine por procesador) y se ordenan en memoria hasta sortLimit (64 MB: la clave + 8 B); lo que
//     pasa va a tramos ordenados en <model>-<name>*.run (largo (2) y clave, uno tras otro) que después se mezclan
//     (k vías con un montículo);
//  3. escribe el árbol de abajo hacia arriba, hojas al 90 % como Compact, en <model>-<name>*.build. En un único, dos
//     claves seguidas con el mismo valor (sin null) son ErrDuplicate, salvo que uno de los dos ids haya cambiado desde
//     el corte (el recorrido no es una foto): ese valor se revisa al final;
//  4. aplica sin writeMu lo anotado, unas rondas, hasta que queda poco; después, bajo writeMu, lo último, revisa en
//     un único cada valor anotado (los repetidos pasajeros y los que agregaron los escritores: más de un id con el
//     valor es ErrDuplicate y CreateIndex falla sin dejar el índice), asegura el árbol, lo renombra sobre el archivo
//     del índice y lo agrega al .index.
//
// Aplicar la bitácora en orden deja cada id con su clave final aunque el recorrido haya leído una versión posterior
// al corte: la cadena de quitar y agregar de ese id pasa por la clave que se leyó. Mientras se construye, el líder no
// rechaza un repetido en ese único (no hay árbol contra qué revisarlo): el escritor responde bien y el que falla es
// CreateIndex. Una caída a mitad deja el índice fuera del .index: Open borra su archivo y los temporales. El bitmap
// sigue en línea.
//
// # Cambios para replicar: ReadOps, Retain y Gone
//
// Cada cambio queda en los archivos de datos con su Op, en orden de Op, sin guardar los .wal:
//   - Insert y Update: un registro nuevo al final del .segment con su Op y su Kind; un Update deja la versión anterior
//     en su lugar hasta que corre Compact;
//   - Delete: una copia del registro eliminado al final del .recycle con el Op del Delete (Kind 2, Status -1) y,
//     además, el byte de Status del registro del .segment en -1 (ese byte no tiene Op; la copia sí);
//   - InsertMany y Batch: sus registros tienen Op seguidos, van en un tramo y llevan flagMore menos el último.
//
// Así el .segment (y el .recycle) es una secuencia creciente de Op, salvo las copias que deja Compact al final del en
// curso, que siempre tienen Op menor que Gone. ReadOps(from, limit) mezcla las dos secuencias en orden de Op: lee los
// registros con Op en [from, publicado], salta los menores que from (las copias, los ya entregados) y los repetidos
// (Op <= el último del flujo: un Delete que un .wal «JWAL» rehízo dos veces) y termina cada flujo en el primero mayor
// que el último Op publicado (el líder lo fija tras publicar cada tramo, así ReadOps nunca da un comando a medias ni
// algo que una lectura aún no ve). Una zona sin registro válido en medio de un archivo se salta buscando el próximo
// «JREC» (como Doctor); en la cola del último archivo (un registro que se está escribiendo) el flujo termina. Nunca
// corta un comando: si el último cambio lleva More (flagMore), sigue hasta el final del comando aunque pase de limit
// (también pasa de unos 16 MB solo para terminar un comando). next es el Op siguiente al último entregado, o el mismo
// from si no hubo cambios (quien replica vuelve a pedir desde ahí). Desde un from que cae en medio de un comando entrega
// desde ahí: con los next de ReadOps eso no pasa. Change.Data es una copia (no comparte memoria con el store).
//
// .ops (índice disperso, entradas de 40 B: 0 Op (8), 8 Segment (4), 12 Recycle (4), 16 Offset (8), 24 RecOffset (8),
// 32 CRC-32C de 0..31 (4), 36 libre (4)): el líder anota la posición en los dos archivos del primer tramo cuyo
// FirstOp pasa de un múltiplo de opsEvery (4.096), después de publicarlo; el fsync va en el settle con el .ref. Todo
// registro con Op >= el de la entrada (y >= Gone) está en esa posición o después (en su archivo o en uno de número
// mayor; si Compact borró ese archivo, el flujo sigue en el siguiente que exista). ReadOps busca con búsqueda binaria
// la última entrada con Op <= from y recorre desde ahí: a lo más unos 4.096 registros de más (medido: una página de
// 100 desde un Op al azar en 200.000, unos 0,2 ms). Open valida el .ops: una última entrada a medias se corta, una
// dañada en medio o un .ops que falta (un store de antes) se reconstruye desde los datos (recorre todo una vez);
// Doctor siempre lo reconstruye.
//
// Retain(op) es un piso persistente (en el .state): Compact no borra ni mueve ningún registro con Op >= op. Retain(0)
// lo quita; Retain por debajo de Gone es ErrOpGone; Retain espera a que termine un Compact en curso (compactMu). Gone
// (persistente, en el .state) es el Op desde el que ReadOps responde: ReadOps con from < Gone es ErrOpGone (también si
// Compact sube Gone mientras ReadOps lee: lo revisa al terminar). Compact sube Gone antes de tocar ningún archivo: sin
// Retain, a NextOp + 1 del momento de sellar (todo lo sellado se puede borrar); con Retain, solo compacta los .segment
// (y con prune los .recycle) sellados cuyos registros tienen todos Op menor que el piso (lee sus encabezados) y Gone
// pasa del Op mayor de ellos. Así todo registro con Op >= Gone sigue una sola vez y en su lugar, y las copias que deja
// Compact tienen Op < Gone.
//
// # Compact y Doctor
//
// Compact(prune) sella el .segment en curso y copia lo vigente de cada sellado al final, por grupos de 1.000 registros
// con un turno de escritura cada uno: cada copia es durable antes que su Ref y el .ref antes de borrar el archivo
// viejo. Con prune, los Ref que apuntan a un .recycle sellado quedan como hueco y el archivo se borra. Con Retain solo
// toca los sellados por debajo del piso (ver arriba). Un Compact a la vez (compactMu). Doctor, con el store cerrado,
// rehace el .ref desde los .segment y .recycle (por id gana el Op mayor, llevado en un temporal en disco de 8 B por
// id), aplica los .wal, corta las colas rotas, rehace el .state (conserva Retain y Gone), reconstruye los índices
// definidos y el .ops.
package jstore
