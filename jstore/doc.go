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
// Escrituras diferidas: Store.Deferred() → DeferredWriter (Insert, InsertMany, Update, UpdateIf, Delete, DeleteIf,
// Batch), Engine.BatchDeferred(ops) y Txn.CommitDeferred() publican y responden sin esperar el fsync; WaitDurable(),
// WaitOp(op) y DurableOp() de Store y Engine esperan o dan lo durable. Ver «Escrituras diferidas».
//
// El Op de un comando: Store.BatchOps, DeferredWriter.BatchOps, Engine.BatchOps, Engine.BatchDeferredOps,
// Txn.CommitOps y Txn.CommitDeferredOps son las mismas llamadas que además dan Ops{First, Last}: el Op de la primera
// op y el de la última (cada op toma uno, en orden, también las de IndexRaw; en una Txn, los documentos en el orden
// en que los tocó primero y después las ops de IndexRaw). WaitOp(Last) asegura solo ese comando.
//
// Índices: CreateIndex(IndexDef{Name, Fields, Kind, Unique}), DropIndex(name), Indexes(), Find(name, value, limit),
// Range(name, from, to, limit, after) y Count(name, value). Dos tipos detrás de una misma interfaz privada (method:
// add, remove, admit, commit, find, countOf, holder, build, ready, sync, shrink): el ordenado (IndexSorted, B+tree
// copy-on-write de uno o varios campos, opcionalmente único) y el bitmap (IndexBitmap, un campo de a lo más 256
// valores distintos). Field es una ruta en el JSON («a.b»). Un tercer tipo, IndexRaw, no se saca de los datos: sus
// claves en bytes las calcula quien llama y las escribe con IndexPut e IndexDel (sueltos o como ops de Batch y
// Engine.Batch, en el mismo comando que los documentos); se lee con ScanRaw, RawGet, RawValue, RawOwner y RawCount, y
// RawReset y RawReady lo llenan de nuevo cuando quedó perdido (ErrIndexLost). Ver «Índice de claves crudas (IndexRaw)».
//
// Motor: OpenEngine(EngineOptions{Dir, Version, SegmentSize}) abre varios stores que comparten un líder de escritura,
// un Op (el LSN del motor) y un .wal por lote; Engine.Open(model) abre o crea un store dentro (con la misma API de
// Store), Stores(), Close(), Batch(ops) entre stores, ReadMany(keys) y Lens() en un mismo momento, ReadOps, Retain y
// Gone del motor, y DoctorEngine(opts, model). Ver «Motor (Engine)».
//
// Fotos y transacciones: Engine.Snapshot() y Store.Snapshot() → *Snap, fija en el último Op publicado (Read,
// ReadMany, ReadFrom, Len, Find, Range, Count, ScanRaw, RawGet, RawValue, RawOwner, RawCount, Close); Engine.Begin() y
// BeginWith(TxnOptions{CheckReads}) → *Txn, que lee de una foto, guarda Insert, Update, Delete, IndexPut, IndexDel y
// Batch en un búfer (Mark, RollbackTo) y Commit los confirma en un solo comando. Ver «Fotos (Snap) y transacciones
// (Txn)».
//
// # Archivos del paquete
//
//	catalog.go   la API pública (envolturas delgadas)
//	store.go     Options, State, Store, Open (candado, .state, archivos en curso, en dos fases: loadFiles y
//	             finishLoad), reserva de ids y Op, Close, el contador de activos (Len, Empty)
//	writer.go    el líder de escritura (propio de un Store solo o común de un motor): cola, turno, Op, tramos, el
//	             .wal con un fsync, publicar con el seqlock y el fsync diferido (settle)
//	wal.go       lo de cada store en el lote: planear, ubicar, aplicar .segment, .recycle y .ref, su .wal «JWL2» y
//	             al abrir rehacer los .wal propios (replayChunk, que también usa el motor)
//	engine.go    el motor: engine.state, OpenEngine (rehace sus .wal en todos los stores), Engine.Open (adoptar un
//	             store solo), Close, el Op común, el .wal «JEWL» y DoctorEngine
//	engine_ops.go Engine.Batch, ReadMany, Lens, ReadOps, Retain y Gone
//	write.go     Insert, InsertMany, Update, Delete, Batch, UpdateIf y DeleteIf
//	read.go      Exists, Read, ReadMany y ReadFrom
//	seq.go       el seqlock (gate): las lecturas de varios registros no ven a medias un InsertMany o un Batch
//	ops.go       ReadOps, Retain y Gone: el recorrido en orden de Op de los .segment y .recycle y el .ops
//	snap.go      la foto (Snap): el registro de fotos del líder (Ref viejos por id, tope, archivos retenidos de
//	             Compact) y las lecturas de documentos
//	snap_index.go las lecturas de índices en una foto (versiones retenidas del árbol, bitmap corregido) y lo propio
//	             de una Txn en un IndexRaw
//	txn.go       Txn: el búfer, lo propio, Mark y RollbackTo, Commit (un comando con maxOp y las lecturas a revisar)
//	raw.go       IndexRaw: claves escapadas, planear IndexPut e IndexDel en el lote, ScanRaw y las demás lecturas,
//	             perder y volver a llenar (RawReset, RawReady) y la cola «JRAW» del .wal
//	index.go     IndexDef, la interfaz method, las definiciones (.index), CreateIndex (el bitmap en línea), DropIndex,
//	             Find, Range, Count y lo que el camino de escritura hace con los índices (claves, únicos, rehacer)
//	build.go     el ordenado en bloque: corte, recorrido en paralelo, orden por tramos, árbol de abajo hacia arriba,
//	             bitácora del líder y puesta al día (CreateIndex, reconstruir al abrir y Doctor)
//	value.go     valores indexados: rutas, normalización y codificación que conserva el orden
//	btree.go     el índice ordenado (B+tree copy-on-write en disco)
//	bitmap.go    el índice bitmap
//	deferred.go  las escrituras diferidas: marcos «JDEF», asegurarlos (syncDeferred), WaitDurable, el Tail y cortar al
//	             abrir lo que nunca fue durable (cutTail), y rehacer los .wal hasta el primer tramo roto (replayWals)
//	compact.go   Compact
//	doctor.go    Doctor
//	record.go    el encabezado del registro y el del .wal; toBytes
//	ref.go       ID, Ref, Record y el .ref
//	state.go     el .state
//	files.go     carpetas y nombres
//	lock_*.go    flock (unix) y su versión vacía
//	msg.go       los errores
//
// Pruebas: store_test.go, index_test.go, many_test.go, bulk_test.go, batch_test.go, seq_test.go, ops_test.go,
// len_test.go, engine_test.go, raw_test.go, snap_test.go, txn_test.go y deferred_test.go (TestInsertBench,
// TestIndexBench, TestManyBench, TestCreateIndexBench, TestBatchBench, TestReadManyBench, TestReadOpsBench,
// TestEngineBench, TestRawBench, TestTxnBench y TestDeferredBench solo con JSTORE_BENCH=1).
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
//	<Dir>/<model>/index/<model>-<name>.raw    un IndexRaw (el mismo formato que .btree)
//	<Dir>/<model>/index/<model>-<name>*.run   temporal de CreateIndex: un tramo de claves ordenadas
//	<Dir>/<model>/index/<model>-<name>*.build temporal de CreateIndex: el árbol en bloque antes de su rename
//
// Un motor agrega, en su Dir (los stores siguen en <Dir>/<model>/ con los mismos archivos):
//
//	<Dir>/engine.state                       dos copias de 64 B; su flock es el candado del motor
//	<Dir>/wal/engine-<lote>.wal              un lote del motor (registros de varios stores) sin fsync en los datos
//
// En un store de un motor su carpeta wal/ queda vacía (solo la usa un store solo que se adopta, al abrirlo).
//
// # Registro (40 B + datos, big-endian)
//
//	byte  0 «JREC», 4 HdrCRC (CRC-32C de 8..39 sin el byte 38), 8 Op, 16 ID, 24 Version, 28 Length, 32 DataCRC,
//	36 Flags (1), 37 Rsv (1), 38 Status (0 activo, -1 eliminado: Delete lo sobrescribe en el .segment), 39 Kind
//	(0 Insert, 1 Update, 2 Delete)
//
// Flags (desde 2026-12-19; antes era reservado y vale 0): bit 0 flagMore, el comando (InsertMany o Batch) sigue en el
// registro de Op siguiente; el último registro de un comando, y uno suelto, lo llevan en 0. Está dentro del HdrCRC.
// Un Engine.Batch que cruza stores pone además en todos sus registros el bit 1 flagCross y, en los que tienen otro
// registro del comando después en su mismo store, el bit 2 flagMoreHere: Store.ReadOps da como More flagMoreHere en
// esos registros y flagMore en los demás; Engine.ReadOps da siempre flagMore.
//
// # .wal (56 B + los registros del lote en orden de Op)
//
//	byte  0 «JWL2», 4 HdrCRC (de 8..55), 8 Batch, 16 FirstOp, 24 Count (4), 28 Segment (4), 32 Offset (8),
//	40 Recycle (4), 44 RecOffset (8), 52 Raws (4)
//
// Segment y Offset dicen dónde empiezan en el .segment los Insert y Update del lote, y Recycle y RecOffset dónde
// empiezan en el .recycle sus Delete: rehacerlo escribe en el mismo lugar (place repite la rotación del .recycle desde
// ese punto con el mismo SegmentSize), así que rehacer dos veces deja lo mismo y un Delete nunca queda dos veces en el
// .recycle. El «JWAL» de antes (40 B, hasta Offset) se sigue leyendo; sus Delete se rehacen al final del .recycle si
// su Ref no apunta ya a su copia. Con índices, si el tramo tiene un Update, después de los registros
// va una cola: «JOLD» (4), CRC-32C de lo que sigue (4), Count (4), libre (4) y Count Ref de 24 B, el de la versión
// anterior de cada Update (cero en los demás): rehacer los índices la lee para quitar la clave vieja.
//
// Raws (desde 2026-12-19, F-65; antes libre y en cero) es cuántas ops de IndexRaw trae el tramo. Si no es 0, después
// de los registros y de la cola «JOLD» (si la hay) va la cola «JRAW»: «JRAW» (4), CRC-32C de lo que sigue (4), Count (4),
// Length (4, la cola entera) y por op: Op (8), Row (2: la fila del store en un .wal del motor, 0 en el de un store),
// largo del nombre del índice (1), el nombre, Changes (2) y por cambio: Add (1: 1 agregar, 0 quitar), largo (2) y la
// entrada del árbol. Si el encabezado dice Raws y la cola falta, está rota o no cuenta Raws ops, el lote no se rehace
// (nunca se confirmó), aunque sus registros estén enteros. Un tramo puede no tener registros (Count 0: solo ops de
// IndexRaw); FirstOp es el menor Op del tramo, sea de un registro o de una op.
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
//	46 Fmt (2), 48 Retain (8), 56 Gone (8), 64 Active (8), 72 Flags (4: bit 0 Clean, bit 1 Tail), 76 Engine (8),
//	84 TailSeg (4), 88 TailOff (8), 96 TailRec (4), 100 TailRecOff (8), 108..127 libres
//
// Tail (bit 1 y los bytes 84..107, desde 2026-12-19; antes libres y en cero, y un .state de antes abre igual) dice que
// hubo escrituras diferidas y desde dónde, en el .segment y el .recycle, lo escrito puede no ser durable (ver
// «Escrituras diferidas»).
//
// Engine (desde 2026-12-19, antes libre y en cero) es el id del motor dueño; 0 = un store solo. Open de un store con
// Engine distinto de 0 responde ErrEngine (también si el motor lo tiene abierto: mira el .state sin candado para
// elegir el error), y Doctor también (para él está DoctorEngine). En un store de un motor LimitOp solo informa: el tope
// de Op es el del engine.state.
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
// Bitmap: 16 Applied (8), 24 Values (2), 26 Fmt (2). Applied es el último Op aplicado al índice. Ordenado e IndexRaw:
// 46 Flags (1; antes libre y en cero): bit 0 Lost, un IndexRaw perdido o vaciándose (ver IndexRaw).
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
// # Motor (Engine)
//
// josefina necesita muchos stores (uno por modelo, más índices, system, tx) con un Op global y un lote todo o nada
// entre stores. OpenEngine(EngineOptions{Dir, Version, SegmentSize}) da un *Engine con un solo writer (writer.go): una
// cola, un turno de escritura (el writeMu de todos sus stores), un contador de Op, un seqlock y un fsync por lote. Cada
// store del motor es un *Store de siempre (Engine.Open(model)) cuyo writer es el del motor: sus comandos (Insert,
// InsertMany, Batch, UpdateIf, Delete…) entran a la misma cola, y un lote del líder puede llevar comandos de varios
// stores. Compact, CreateIndex, Retain y DropIndex de un store toman el turno del motor (por grupos, como siempre).
//
// engine.state (64 B por copia, dos copias por turnos en 0 y 64, como el .state de Fmt 2):
//
//	byte  0 «JENG», 4 CRC (de 8..63), 8 Seq, 16 EngineID, 24 LimitOp, 32 Retain, 40 Fmt (2) = 1, 42..63 libres
//
// LimitOp reserva Op por bloques de 10.000 con un fsync por bloque (tras una caída NextOp sigue desde LimitOp: un
// hueco de a lo más un bloque); Close guarda el NextOp exacto. Los ids siguen siendo de cada store (LimitID en su
// .state). Retain es el piso del motor, que toma cada store que se abre después.
//
// .wal del motor (<Dir>/wal/engine-<lote>.wal): un tramo de un lote con registros de varios stores, en orden de Op:
//
//	byte  0 «JEWL», 4 HdrCRC (de 8..Length-1, la tabla incluida), 8 Batch, 16 FirstOp, 24 Count (4), 28 Stores (2),
//	30 libre (2), 32 Length (4), 36 Raws (4, antes libre), 40 la tabla: por store Segment (4), Offset (8), Recycle (4),
//	RecOffset (8), largo del nombre (2) y el nombre (el modelo)
//
// y después cada registro con un prefijo de 4 B (la fila de su store en la tabla (2) y libre (2)), su encabezado de
// 40 B y sus datos; con índices, la misma cola «JOLD» del «JWL2» (un Ref por registro) y, con Raws, la misma cola
// «JRAW» (cada op con la fila de su store; una cola rota descarta el .wal en todos los stores). La fila de cada store dice
// dónde empieza su parte en su .segment y su .recycle, así rehacer cada parte es rehacer un tramo de ese store
// (replayChunk), idempotente como siempre. Un tramo se corta cuando un comando no cabe en el .segment en curso de uno
// de sus stores (ese store abre uno nuevo); un comando nunca se parte entre .wal.
//
// Escritura: el líder planea cada comando en su store (cada store del lote con lo ya escrito por id y su batchIndex)
// dando Op del contador común; escribe el .wal del tramo con un fsync (y el de la carpeta); después, por store, sus
// registros, los Ref y los índices (stage) y publica todo el tramo dentro de una sola ventana del seqlock del motor
// si tiene un comando de varios registros. Cada store fija su published y su entrada del .ops; el motor, su
// published. Cada 32 lotes (settle) asegura los archivos de los stores escritos y después borra los .wal.
//
// Engine.Batch(ops []EngineOp{Store, Kind, ID, Data, IfOp}) es un Batch con sus ops en varios stores: las mismas
// revisiones antes de tomar ids (en cada store) y en el líder (id activo, IfOp, únicos, tope del bitmap), todo o
// nada (planGroup devuelve el Op y lo anotado en el lote de cada store), un solo tramo, un .wal y un fsync. Los ids de
// sus Insert van en el orden de ops, consecutivos en cada store. Un id puede ir una sola vez entre los Update y Delete
// de su store (ErrRepeated); un *Store que no es del motor es ErrEngine.
//
// Recuperación (OpenEngine): toma el flock del engine.state; abre cada carpeta de Dir cuyo .state es de este motor
// (primera fase: .state, .ref, archivos en curso, índices y sus .wal propios); rehace los .wal del motor en orden de
// lote, cada parte en su store (datos, Ref, índices desde su Applied con la cola «JOLD»); un .wal roto no se aplica
// en ningún store (nunca se confirmó: el lote queda en todos o en ninguno); fija de nuevo los archivos en curso,
// asegura los stores, borra los .wal y termina de abrir cada store (Len se cuenta desde el .ref si hubo qué rehacer,
// el .ops se valida o reconstruye, el .state se marca del motor y sin Clean) y reconstruye los índices dañados. Un
// .wal del motor que nombra un store que no es suyo es ErrCorrupt.
//
// Lecturas: ReadMany, ReadFrom, Find, Range y Count de un store usan el seqlock del motor; Engine.ReadMany(keys) lee
// los Ref de todos los stores en una sola ventana y Engine.Lens() los Len de todos, así no ven a medias un Batch del
// motor (no son una foto: dos llamadas pueden ver estados distintos). Read de un id no usa el seqlock, como siempre.
//
// ReadOps: Engine.ReadOps(from, limit) mezcla los flujos de todos los stores (cada uno desde su .ops) en orden del Op
// del motor hasta el published del motor; Change.Store dice el modelo y nunca corta un comando (flagMore).
// Store.ReadOps da los de su store (Change.Store también) con More = el comando sigue en su store. Retain y Gone: cada
// store tiene los suyos como siempre; Engine.Retain(op) fija el piso en todos (y en el engine.state) y Engine.Gone() es
// el mayor Gone de sus stores (Compact de un store sin Retain lo sube para todo el motor).
//
// Abrir y adoptar: Engine.Open(model) toma el turno del motor mientras abre (no escribe nadie: el Op del store
// adoptado puede subir el del motor) y reconstruye los índices dañados después. Un store solo (Engine 0 en su .state)
// en la carpeta se adopta: rehace sus .wal propios, el Op del motor sube hasta su LimitOp y su .state queda con el
// motor; desde ahí Open responde ErrEngine (no hay vuelta atrás). Un store de otro motor es ErrEngine. Store.Close de
// un store del motor es ErrEngine: se cierra con Engine.Close, que asegura todo, guarda en cada .state su NextID y
// Active (Clean) y en el engine.state el NextOp exacto.
//
// Doctor: Doctor de un store de un motor responde ErrEngine; DoctorEngine(opts, model), con el motor cerrado (ErrBusy
// si no), hace Doctor del store y rehace su parte de los .wal del motor, que quedan para el próximo OpenEngine
// (rehacerlos otra vez deja lo mismo); conserva el motor en el .state.
//
// Convivencia: un store creado con Open sigue igual (mismo formato, su .wal «JWL2» en su carpeta, su propio writer);
// el motor solo agrega engine.state y wal/ en su Dir, y el campo Engine del .state (bytes antes libres, en cero).
//
// Pendiente (F-65): llevar las ops de IndexRaw a ReadOps.
//
// # Fotos (Snap) y transacciones (Txn)
//
// Sin cambio de formato: todo lo de las fotos vive en memoria y se pierde al cerrar (una foto no sobrevive al proceso).
//
// Foto: Snapshot toma, bajo snaps.mu, el Op publicado (snaps.at, que publish sube dentro de la misma sección) y por
// store su NextID, su Len y una versión adquirida (acquire) del árbol de cada índice ordenado e IndexRaw listo; los
// bitmap no se retienen (se escriben en su lugar). Cuesta un candado y unas operaciones atómicas por índice.
//
// Ref viejos (snapRegistry, uno por writer: el del motor o el de un store solo): mientras haya fotos abiertas, publish
// guarda en memoria, antes de escribir los Ref de cada tramo, el Ref que pisa de cada id menor que el NextID de la foto
// más nueva (un id nacido después no lo ve ninguna): undo[store, id] = lista de {Op del cambio, Ref anterior}, más una
// cola en orden de Op. El Ref anterior sale de lo que el líder ya tiene (la entrada: hueco si el id no estaba activo,
// el viejo de un Delete o de un Update con índices) o se lee del .ref; dentro del tramo, de la escritura anterior del
// mismo id. Sin fotos abiertas no se guarda nada (publish solo mira un contador). Al cerrar la foto más vieja se sueltan
// las entradas con Op <= el de la que queda más vieja.
//
// Leer en una foto de Op S: el Ref vivo y después la lista del id; si hay un cambio con Op > S, el Ref de la foto es el
// anterior del primero de ellos. Lo que el Ref apunta no cambia: los registros nunca se pisan (un Delete solo cambia el
// byte Status, y la foto lo lee como activo si en S lo era). ReadMany y ReadFrom leen los Ref y la lista dentro del
// seqlock y los registros después; un id >= el NextID de la foto no existe para ella; Len es el contador al tomarla.
//
// Índices en una foto: el ordenado y el IndexRaw responden desde la versión que retuvo (el árbol es copy-on-write y
// las páginas de una versión con lectores no se reusan; si Compact o RawReset cambian el árbol a un archivo nuevo, la
// versión vieja conserva su *os.File). Un bitmap se lee vivo y se corrige: los ids con cambios desde la foto (las listas
// de undo) se sacan del resultado y se revisan leyendo su versión de la foto. Un índice creado después de la foto
// responde ErrIndexNotFound; uno borrado después: el ordenado y el IndexRaw siguen respondiendo desde su versión, el
// bitmap ErrIndexNotFound.
//
// Compact: el piso de Op no alcanza (una versión vieja que la foto necesita puede tener Op < S, y la vigente ya otro
// Ref), así que Compact sigue moviendo lo vigente como siempre y, si hay fotos abiertas, no cierra los archivos que
// suelta: los borra de la carpeta (en Unix siguen legibles por el descriptor abierto) y deja el descriptor en
// Store.files hasta que cierren todas las fotos abiertas en ese momento (en Windows el borrado se reintenta entonces).
// El piso de Retain para ReadOps no cambia.
//
// Memoria: cada entrada de undo son unos 50 B. Con más de EngineOptions.SnapUndo entradas (por omisión 2^21) caducan
// las fotos más viejas (ErrSnapExpired en su próxima lectura) y se sueltan sus entradas, versiones y archivos. Una foto
// que nadie cierra la cierra el recolector de Go (runtime.AddCleanup) cuando el *Snap queda sin referencias; cerrar el
// store o el motor cierra todas (ErrClosed). Close es idempotente.
//
// Txn: Begin toma una foto. Insert toma el id ya (si la Txn no confirma queda como hueco); Update y Delete exigen que
// la Txn vea el id activo; IndexPut e IndexDel validan el índice y el tamaño. Todo lo que no depende del orden (tamaño,
// json.Marshal, claves de índice, MaxCount) se revisa al escribir en el búfer. Lo propio: Read y ReadMany ven la última
// versión propia (Op 0) o la de la foto; ScanRaw, RawGet, RawValue, RawOwner y RawCount mezclan las entradas propias
// (clave escapada + id → valor, nil = quitada) con las de la foto; Find, Range y Count de los índices de datos responden
// solo desde la foto (no ven lo propio). Mark da la posición en el búfer y RollbackTo la deshace.
//
// Commit: el búfer se junta (una op por id en orden de primer uso: el último dato, o Delete; un id nacido y eliminado
// en la Txn no se escribe) más las ops de IndexRaw en su orden, y va al líder como un solo comando de grupo con maxOp =
// el Op de la foto. Bajo el turno de escritura, antes de dar Op, cada Update o Delete exige el id activo con Op <=
// maxOp (si no, ErrConflict: gana la primera que confirma); IfOp de una op se compara con el Op que el id tenía en la
// foto. Con TxnOptions.CheckReads, cada id leído con Read o ReadMany debe seguir igual (activo con Op <= maxOp, o
// ausente). Después es un Engine.Batch: un .wal, un fsync, todo o nada también tras una caída (la recuperación es la del
// motor). Un *OpError lleva la posición en el búfer (Mark) de la op que falló.
//
// Aislamiento: snapshot isolation (por foto) por omisión: no hay lecturas sucias ni no repetibles ni actualizaciones
// perdidas, pero sí write skew (dos Txn leen lo mismo y escriben ids distintos). CheckReads lo evita para lo leído por
// id; las lecturas por índice, rango o IndexRaw no se validan (fantasmas): quien necesite eso escribe una clave que
// choque (un IndexPut en un único). Se validan solo las escrituras por omisión porque revisar lecturas cuesta un opAt
// por id leído en el turno del líder y la mayoría de las Txn no lo necesitan.
//
// # Índice de claves crudas (IndexRaw)
//
// CreateIndex(IndexDef{Name, Kind: IndexRaw, Unique}) sin Fields crea un índice vacío y listo cuyas claves calcula quien
// llama (josefina: sus índices de igualdad, ordenados y únicos, y la llave primaria, que lleva la llave al id del
// documento). jstore no interpreta la clave. Cada entrada es (clave, id) con un valor opcional, en orden de bytes de la
// clave y luego de id; con Unique la clave tiene un solo dueño. En el árbol (el B+tree del ordenado, archivo .raw) la
// entrada es la clave escapada (0x00 → 0x00 0xFF, más 0x00 0x01 al final: ninguna clave es prefijo de otra, así comparar
// bytes es comparar (clave, id)), el id (8 B) y el valor. Tope: MaxRawSize = 1.300 B entre la clave (cada 0x00 cuenta
// doble) y el valor (ErrTooLarge); así caben al menos tres entradas por página.
//
// Escritura: BatchOp y EngineOp con Kind KindIndexPut (Index, Key, ID, Value) o KindIndexDel (Index, Key, ID), en el mismo
// comando que los documentos; Of = n toma el id que el Batch le da al Insert de ops[n-1]. Store.IndexPut y Store.IndexDel
// son comandos de una op. Semántica: IndexPut crea la entrada o cambia su valor; en un único, si la clave es de otro id
// el comando entero falla con ErrDuplicate (*OpError). IndexDel quita la entrada si está (IndexDel suelto dice si
// estaba); en un único eso es soltar la clave solo si su dueño es ese id (Release). El líder planea cada op bajo
// writeMu contra el árbol publicado y lo que el lote ya planeó (rawLot: la entrada vigente por (clave, id) y el dueño
// por clave; planGroup lo guarda y lo deshace si el comando falla, como los únicos de los índices de datos), le da un Op
// (una op de IndexRaw consume Op aunque no va al .segment: ReadOps ve un hueco) y anota los cambios exactos del árbol
// (quitar la entrada vieja, agregar la nueva). Esos cambios van en la cola «JRAW» del .wal del tramo y se escriben con
// stage/expose junto con los demás índices, en la misma ventana del seqlock si el comando tiene más de una parte.
//
// Lectura, dentro del seqlock como Find (una lectura nunca ve un Batch a medias): ScanRaw(name, RawQuery{Ranges,
// Reverse, Limit, After}) da RawEntry{Key, ID, Value} de rangos [From, To) (nil = sin tope) o Prefix, ordenados y
// juntados si se tocan, hacia adelante o al revés, a lo más Limit (1..MaxCount), con el cursor next (la última entrada
// del árbol entregada; nil = no hay más). RawGet (clave exacta = [k, k+0x00)), RawValue (una entrada), RawOwner (la
// primera entrada de una clave) y RawCount (sin rangos en O(1): cada versión publicada del árbol lleva su conteo).
//
// Recuperación: rehacer un .wal aplica en cada IndexRaw sano los cambios de las ops con Op mayor que su Applied
// (agregar lo que ya está o quitar lo que no está no cambia nada). Las páginas se aseguran en settle con los demás
// índices, antes de borrar los .wal.
//
// Perdido: las claves no se sacan de los datos, así que si el encabezado del .raw está dañado (o adelantado) al abrir,
// y en todo IndexRaw después de Doctor o DoctorEngine (que rehacen los datos, quizá con colas cortadas), el índice queda
// vacío con el bit Lost asegurado; jstore no inventa claves. Consultas y escrituras responden ErrIndexLost. Quien llama
// lo llena en línea: RawReset(name) lo vacía (en un archivo nuevo, como Compact: los lectores en curso siguen con el
// viejo), le deja Applied = NextOp (lo de los .wal de antes no se rehace en él) y desde ahí acepta escrituras (las
// consultas responden ErrIndexBuilding); RawReady(name) quita el bit Lost y lo asegura. Si el proceso cae entre los dos,
// al abrir sigue perdido. Evitar carreras entre el relleno y los escritores (que un escritor quite una clave que el
// relleno pone después con datos viejos) es de quien llama.
//
// Compact lo reescribe cuando crece, como al ordenado; DropIndex lo borra. Los índices sacados de los datos no cambian
// (Find, Range y Count sobre un IndexRaw responden ErrIndexKind, y ScanRaw sobre otro tipo también).
//
// # Escrituras diferidas
//
// Store.Deferred() da un DeferredWriter con Insert, InsertMany, Update, UpdateIf, Delete, DeleteIf y Batch; el motor
// tiene Engine.BatchDeferred y la Txn CommitDeferred. Son los mismos comandos (las mismas revisiones, todo o nada) con
// otra durabilidad: el comando queda publicado (lo ven las lecturas, ReadOps y las fotos) y responde sin esperar el
// fsync de su .wal; su Op queda pendiente. Se eligió un escritor aparte (como el Writer diferido de josefina) en lugar
// de una opción por comando: la API normal no cambia y un vistazo a la llamada dice qué durabilidad tiene.
//
// .wal de marcos: un lote del líder que solo trae comandos diferidos escribe cada tramo como un marco al final del
// .wal abierto de los diferidos, en un pwrite y sin fsync: «JDEF» (4), Length (4), CRC-32C de Length (4) y el tramo
// tal cual («JWL2» o «JEWL»). El archivo se llama como el lote de su primer marco. Un fsync de ese archivo asegura
// todos sus marcos (la carpeta se asegura una vez, con el primero). WaitDurable y WaitOp lo hacen fuera del turno de
// escritura (2026-12-20, F-65 tarea 11): toman el candado del fsync (fmu), leen hasta qué Op hay marcos escritos y
// hacen el fsync mientras el líder sigue publicando marcos en el mismo archivo; quienes llegan durante uno lo esperan
// y casi siempre ya están cubiertos (group commit), y una espera no cierra el .wal. Lo cierran (fsync bajo el turno)
// cualquier lote con una escritura normal (antes de su .wal: lo durable es un prefijo), cada 1.024 marcos o 64 MB
// (deferEvery, deferBytes), el settle (cada 32 .wal) y Close. Un lote mixto (diferidos y normales) se escribe como uno
// normal. Los .wal de un tramo normal también van en un solo pwrite (memAt), y los registros de un tramo que caen
// seguidos en un mismo .segment o .recycle, en otro (applyEntries): en macOS un F_FULLFSYNC detiene los pwrite de
// todo el volumen mientras dura, así que el líder escribe lo menos posibles veces. DurableOp() da el último Op durable (en un motor, el del motor):
// una réplica no debería mandar los Op que pasan de él, porque ReadOps y las fotos sí entregan lo publicado no durable.
//
// Delete diferido: la copia va al .recycle como siempre, pero el Status del registro eliminado en el .segment (byte
// 38) se marca cuando su tramo es durable (el líder lo hace en su siguiente lote o al cerrar el .wal); así un Status marcado siempre es de un Delete durable.
//
// Qué se pierde en una caída: si cae el proceso, nada (todo lo publicado ya está en su .wal y se rehace). Si cae la
// máquina (o la luz), los tramos diferidos cuyo .wal no alcanzó su fsync. Garantías: lo que queda es un prefijo en orden
// de Op (al abrir, los .wal se rehacen en orden de lote hasta el primer tramo roto o el primer lote que falta, y lo
// que sigue no se aplica: replayWals) y ningún comando queda a medias (un tramo entra entero o no entra, también entre
// stores de un motor y con IndexRaw). Lo que fue durable (respondido sin diferir, o cubierto por un WaitDurable que
// volvió) no se pierde.
//
// Cortar lo que nunca fue durable: los datos y los Ref de un tramo diferido llegan a sus archivos antes del fsync de
// su .wal, así que un corte de luz puede dejar en ellos parte de un tramo perdido. Antes de escribir el primer tramo
// diferido en un store, el líder guarda en su .state el Tail (dónde empieza eso en su .segment y su .recycle) con un
// fsync; cada settle lo mueve al final (lo de antes ya está asegurado) y Close lo quita. Al abrir, si hay Tail, el
// corte es el más adelantado entre el Tail y el final de lo que rehicieron los .wal; cutTail vuelve a su versión
// anterior (la de Op mayor que queda en los datos, o hueco) cada Ref que apunta al corte o después (recorre el .ref,
// y los datos solo si hay alguno), corta los .segment y .recycle ahí y borra los que siguen, borra el .ops (se
// reconstruye) y deja los bitmap para reconstruir (escriben sus bits en su lugar: con Tail se reconstruyen tras
// cualquier caída). Los índices ordenados y los IndexRaw no lo necesitan: son copia sobre escritura y su raíz durable
// solo avanza en el settle. Compact, CreateIndex y lo demás no cambian: el settle con que empiezan asegura antes los
// diferidos. Doctor y DoctorEngine también cortan antes de reconstruir.
//
// Medido en macOS (TestDeferredBench, 256 B por registro, store solo): 1 escritor ≈ 227 Insert/s normales y 62.000
// diferidos; 16 ≈ 1.850 y 106.000; 256 ≈ 20.700 y 53.000. El modo normal no cambia (TestInsertBench ≈ 23.000 con 256).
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
