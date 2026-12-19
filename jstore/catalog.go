package jstore

// Catálogo de la API pública del store (v4): envolturas delgadas; la implementación vive en los demás archivos con
// el mismo nombre en minúscula. Ver doc.go para el formato y la semántica.

// ---------------------------------------------------------------------------------------------------------------
// Abrir y cerrar
// ---------------------------------------------------------------------------------------------------------------

/**
* Open abre (o crea) el store de un modelo: toma su candado, lee el .state, rehace los .wal que quedaron y reserva
* el bloque siguiente de ids.
* @param opts Options: Dir y Model obligatorios
* @return *Store, error: ErrLocked si otro lo tiene abierto, ErrCorrupt si el .state no sirve (ver Doctor)
**/
func Open(opts Options) (*Store, error) {
	return open(opts)
}

/**
* Close asegura lo pendiente, borra los .wal, guarda en el .state el NextID y el NextOp exactos y suelta el candado.
* @return error: ErrClosed si ya estaba cerrado
**/
func (s *Store) Close() error {
	return s.close()
}

// ---------------------------------------------------------------------------------------------------------------
// Escrituras: entran a un lote; responden con su .wal durable y su Ref escrito
// ---------------------------------------------------------------------------------------------------------------

/**
* Insert guarda data con el id siguiente, que da el Store.
* @param data any: []byte o json.RawMessage tal cual, string como texto, nil vacío, otro valor como JSON
* @return ID, error: ErrTooLarge si no cabe en un .segment, el de json.Marshal
**/
func (s *Store) Insert(data any) (ID, error) {
	return s.insert(data)
}

/**
* InsertMany guarda varios registros en un solo comando: un lote, un .wal y un fsync. Todo o nada: si uno falla no
* entra ninguno. Nunca se parte entre dos .segment (abre uno nuevo si no cabe en el que va).
* @param datas []any: como en Insert, a lo más MaxCount; vacío responde nil, nil
* @return []ID, error: ids consecutivos en el orden de datas; ErrTooLarge si juntos no caben en un .segment vacío,
* ErrCount, el de json.Marshal, ErrDuplicate (contra lo guardado o entre ellos), ErrIndexKey, ErrIndexFull
**/
func (s *Store) InsertMany(datas []any) ([]ID, error) {
	return s.insertMany(datas)
}

/**
* Update escribe una versión nueva de un id, a ciegas: no comprueba si existe.
* @param id ID: uno ya entregado por Insert
* @param data any: como en Insert
* @return error: ErrNotFound si el id no se ha entregado
**/
func (s *Store) Update(id ID, data any) error {
	return s.update(id, data, 0, false)
}

/**
* UpdateIf escribe una versión nueva de un id solo si está activo y su Op vigente es op (control optimista: lea con
* Read, decida y escriba con el Record.Op que leyó). El líder lo compara bajo su candado, antes de dar el Op nuevo.
* @param id ID
* @param data any: como en Insert
* @param op uint64: el Record.Op que se espera; 0 solo exige que el id esté activo
* @return error: ErrNotFound si no está activo, ErrConflict si otro lo cambió desde op
**/
func (s *Store) UpdateIf(id ID, data any, op uint64) error {
	return s.update(id, data, op, true)
}

/**
* Delete copia el registro del id al .recycle y lo marca eliminado.
* @param id ID
* @return error: ErrNotFound si el id no está activo
**/
func (s *Store) Delete(id ID) error {
	return s.delete(id, 0)
}

/**
* DeleteIf elimina un id solo si su Op vigente es op (control optimista, como UpdateIf).
* @param id ID
* @param op uint64: el Record.Op que se espera; 0 = como Delete
* @return error: ErrNotFound si no está activo, ErrConflict si otro lo cambió desde op
**/
func (s *Store) DeleteIf(id ID, op uint64) error {
	return s.delete(id, op)
}

/**
* Batch escribe varias ops (Insert, Update, Delete, IndexPut e IndexDel) en un solo comando: un lote, un .wal y un
* fsync. Todo o nada:
* si una falla no se aplica ninguna, y tras una caída queda entero o no queda, también en los índices. Nunca se parte
* entre dos .segment. Update y Delete exigen el id activo y, con IfOp, que su Op vigente sea ese. Un id no puede
* repetirse entre los Update y Delete del Batch. ReadMany, ReadFrom, Find, Range, Count y ReadOps no lo ven a medias
* (un Read de un id ve su versión anterior o la nueva).
* @param ops []BatchOp: a lo más MaxCount; vacío responde nil, nil
* @return []ID, error: los ids de los Insert en el orden de ops (consecutivos); *OpError{Index, Err} con la op que
* falló (ErrNotFound, ErrConflict, ErrDuplicate, ErrRepeated, ErrOpKind, ErrTooLarge, ErrIndexKey, ErrIndexFull, el de
* json.Marshal; en IndexPut e IndexDel también ErrOpOf, ErrIndexNotFound, ErrIndexKind, ErrIndexLost), o sin posición
* ErrCount, ErrClosed, ErrFailed
**/
func (s *Store) Batch(ops []BatchOp) ([]ID, error) {
	return s.batch(ops)
}

// ---------------------------------------------------------------------------------------------------------------
// Lecturas: sin candados; verifican el registro contra su Ref
// ---------------------------------------------------------------------------------------------------------------

/**
* Exists dice si un id tiene un registro activo (false para un eliminado o un hueco).
* @param id ID
* @return bool, error: el de leer el .ref
**/
func (s *Store) Exists(id ID) (bool, error) {
	return s.exists(id)
}

/**
* Read lee el registro activo de un id.
* @param id ID
* @return Record, error: ErrNotFound si no existe o está eliminado, ErrCorrupt si no coincide con su Ref
**/
func (s *Store) Read(id ID) (Record, error) {
	return s.read(id)
}

/**
* ReadMany lee varios ids: junta sus Ref cercanos y los registros de un archivo a menos de 4 KB en un pread (hasta 1 MB
* cada uno) y responde en el orden pedido.
* @param ids []ID: en cualquier orden, con repetidos, a lo más MaxCount; vacío responde nil, nil
* @return []Record, error: uno por id; el que no existe, es un hueco o está eliminado va con Status Deleted y Data nil
* (lo que en Read es ErrNotFound); ErrCount si son demasiados
**/
func (s *Store) ReadMany(ids []ID) ([]Record, error) {
	return s.readMany(ids)
}

/**
* Len da los registros activos (insertados y no eliminados), en O(1): un contador en memoria que cambia cada tramo al
* publicar sus Ref. Se llama Len y no Count porque Count cuenta un valor de un índice. Close lo guarda en el .state; al
* abrir tras una caída (o un .state de antes del Fmt 3) se cuenta una vez recorriendo el .ref (24 B por id).
* @return uint64
**/
func (s *Store) Len() uint64 {
	return s.length()
}

/**
* Empty dice si el store no tiene registros activos (Len() == 0).
* @return bool
**/
func (s *Store) Empty() bool {
	return s.length() == 0
}

/**
* ReadFrom lee una página de registros activos desde un id, en orden de id (a lo más unos 16 MB de datos).
* @param from ID: el primero que se mira
* @param limit int: cuántos registros, 1..MaxCount
* @return []Record, ID, error: next es el from de la página siguiente, 0 si no hay más; ErrCount si limit no sirve
**/
func (s *Store) ReadFrom(from ID, limit int) ([]Record, ID, error) {
	return s.readFrom(from, limit)
}

// ---------------------------------------------------------------------------------------------------------------
// Índices: en disco, se escriben en el lote del líder; las consultas no toman candados
// ---------------------------------------------------------------------------------------------------------------

/**
* CreateIndex crea un índice con los registros que ya existen, sin detener las escrituras, que también entran: el
* ordenado en bloque (ordena las claves y escribe el árbol denso), el bitmap en línea por grupos de 1.000. Hasta
* terminar, sus consultas responden ErrIndexBuilding. Un único falla si al terminar un valor lo tienen dos registros,
* también si el repetido lo escribió alguien durante la construcción.
* @param def IndexDef: Name, Fields (rutas «a.b»), Kind (IndexSorted, IndexBitmap o IndexRaw) y Unique (el ordenado y
* el IndexRaw). Un IndexRaw no lleva Fields y nace vacío y listo: no se llena desde los datos
* @return error: ErrIndexDef, ErrIndexExists, ErrDuplicate si un único encuentra repetidos, ErrIndexKey, ErrIndexFull
**/
func (s *Store) CreateIndex(def IndexDef) error {
	return s.createIndex(def)
}

/**
* DropIndex borra un índice y su archivo.
* @param name string
* @return error: ErrIndexNotFound
**/
func (s *Store) DropIndex(name string) error {
	return s.dropIndex(name)
}

/**
* Indexes da las definiciones de los índices del store, también los que se están llenando.
* @return []IndexDef
**/
func (s *Store) Indexes() []IndexDef {
	return s.indexDefs()
}

/**
* Find da los ids con un valor, en orden de clave (ordenado: los demás campos y el id; bitmap: el id).
* @param name string: el índice
* @param value any: un valor del primer campo, o []any con los valores de los primeros campos (un prefijo)
* @param limit int: cuántos ids, 1..MaxCount
* @return []ID, error: ErrIndexNotFound, ErrIndexBuilding, ErrIndexValue, ErrCount
**/
func (s *Store) Find(name string, value any, limit int) ([]ID, error) {
	return s.find(name, value, limit)
}

/**
* Range da los ids con valores entre from y to, los dos incluidos, en orden; solo el índice ordenado.
* @param name string: el índice
* @param from, to any: un valor o []any (un prefijo de campos); nil = sin tope
* @param limit int: cuántos ids, 1..MaxCount
* @param after []byte: el cursor que dio la página anterior (nil = desde el principio)
* @return []ID, []byte, error: el cursor de la página siguiente (nil = no hay más); ErrIndexKind en un bitmap
**/
func (s *Store) Range(name string, from, to any, limit int, after []byte) ([]ID, []byte, error) {
	return s.rangeOf(name, from, to, limit, after)
}

/**
* Count cuenta los registros con un valor (el bitmap los cuenta sin leer registros).
* @param name string: el índice
* @param value any: como en Find
* @return int, error
**/
func (s *Store) Count(name string, value any) (int, error) {
	return s.count(name, value)
}

// ---------------------------------------------------------------------------------------------------------------
// IndexRaw: claves en bytes que calcula quien llama (CreateIndex con Kind IndexRaw, sin Fields); se escriben en el
// mismo comando que los documentos (BatchOp y EngineOp con KindIndexPut y KindIndexDel) y viajan en el .wal
// ---------------------------------------------------------------------------------------------------------------

/**
* IndexPut pone la entrada (key, id) con value en un IndexRaw, en un comando de una op (como Insert: un .wal y un
* fsync); para escribirla junto con documentos use Batch o Engine.Batch con KindIndexPut. Si la entrada ya está le
* cambia el valor.
* @param name string: el IndexRaw
* @param key []byte: la clave (jstore no la interpreta; se ordena por sus bytes)
* @param id ID: cualquier id (no se revisa contra el store)
* @param value []byte: nil = sin valor
* @return error: ErrDuplicate si el índice es único y la clave es de otro id, ErrTooLarge (MaxRawSize),
* ErrIndexNotFound, ErrIndexKind, ErrIndexLost
**/
func (s *Store) IndexPut(name string, key []byte, id ID, value []byte) error {
	return s.indexPut(name, key, id, value)
}

/**
* IndexDel quita la entrada (key, id) de un IndexRaw, en un comando de una op. En un único suelta la clave solo si su
* dueño es id (si es de otro, no hace nada).
* @param name string
* @param key []byte
* @param id ID
* @return bool, error: si la entrada estaba; ErrIndexNotFound, ErrIndexKind, ErrIndexLost, ErrTooLarge
**/
func (s *Store) IndexDel(name string, key []byte, id ID) (bool, error) {
	return s.indexDel(name, key, id)
}

/**
* ScanRaw da entradas de un IndexRaw en orden de clave y luego de id (o al revés con q.Reverse), de los rangos de
* q.Ranges ([From, To), o Prefix), sin repetir, hasta q.Limit, desde el cursor q.After. Corre dentro del seqlock: no ve
* un Batch a medias.
* @param name string
* @param q RawQuery
* @return []RawEntry, []byte, error: el cursor de la página siguiente (nil = no hay más); ErrCount, ErrIndexKind,
* ErrIndexLost, ErrIndexBuilding (vaciado con RawReset y aún sin RawReady)
**/
func (s *Store) ScanRaw(name string, q RawQuery) ([]RawEntry, []byte, error) {
	return s.scanRaw(name, q)
}

/**
* RawGet da las entradas de una clave exacta, en orden de id (en un único, a lo más una).
* @param name string
* @param key []byte
* @param limit int: 1..MaxCount
* @return []RawEntry, error: como ScanRaw
**/
func (s *Store) RawGet(name string, key []byte, limit int) ([]RawEntry, error) {
	return s.rawGet(name, key, limit)
}

/**
* RawValue da el valor de la entrada (key, id) de un IndexRaw y si está.
* @param name string
* @param key []byte
* @param id ID
* @return []byte, bool, error: el valor (nil si no tiene); como ScanRaw
**/
func (s *Store) RawValue(name string, key []byte, id ID) ([]byte, bool, error) {
	return s.rawValue(name, key, id)
}

/**
* RawOwner da el dueño de una clave de un IndexRaw único (en uno no único, el id menor de esa clave).
* @param name string
* @param key []byte
* @return ID, bool, error: como ScanRaw
**/
func (s *Store) RawOwner(name string, key []byte) (ID, bool, error) {
	return s.rawOwner(name, key)
}

/**
* RawCount cuenta las entradas de un IndexRaw en unos rangos; sin rangos, todas en O(1) (el conteo de la raíz).
* @param name string
* @param ranges ...RawRange
* @return int, error: como ScanRaw
**/
func (s *Store) RawCount(name string, ranges ...RawRange) (int, error) {
	return s.rawCount(name, ranges)
}

/**
* RawReset vacía un IndexRaw para que quien llama lo llene de nuevo en línea (uno perdido: ErrIndexLost). Desde aquí
* acepta escrituras (IndexPut, Batch) y sus consultas responden ErrIndexBuilding hasta RawReady; si el proceso cae
* antes, al abrir queda perdido. Evitar carreras entre el relleno y los escritores es de quien llama.
* @param name string
* @return error: ErrIndexNotFound, ErrIndexKind
**/
func (s *Store) RawReset(name string) error {
	return s.rawReset(name)
}

/**
* RawReady da por lleno un IndexRaw vaciado con RawReset: lo asegura y desde ahí responde consultas.
* @param name string
* @return error: ErrIndexLost si está perdido y no se vació con RawReset; ErrIndexNotFound, ErrIndexKind
**/
func (s *Store) RawReady(name string) error {
	return s.rawReady(name)
}

// ---------------------------------------------------------------------------------------------------------------
// Cambios para replicar: se leen de los .segment y .recycle; Retain los protege de Compact
// ---------------------------------------------------------------------------------------------------------------

/**
* ReadOps lee los cambios (Insert, Update y Delete) con Op >= from, en orden de Op, para aplicarlos en otra parte.
* Nunca corta un comando: si el último dejaría a medias un InsertMany o un Batch (Change.More), sigue hasta su final
* aunque pase de limit. Solo da lo ya publicado (lo que una lectura ya puede ver).
* @param from uint64: el primer Op (0 = desde el principio; el next de la llamada anterior)
* @param limit int: cuántos cambios, 1..MaxCount (unos 16 MB de datos a lo más, salvo un comando más grande)
* @return []Change, uint64, error: next = el Op siguiente al último entregado, o el mismo from si no hay cambios
* nuevos; ErrOpGone si from está por debajo de lo que Compact ya pudo borrar (ver Retain y Gone), ErrCount
**/
func (s *Store) ReadOps(from uint64, limit int) ([]Change, uint64, error) {
	return s.readOps(from, limit)
}

/**
* Retain fija un piso persistente (en el .state): Compact no borra ni mueve ningún registro con Op >= op, así ReadOps
* puede dar los cambios desde op aunque se compacte. Retain(0) lo quita. Espera a que termine un Compact en curso.
* @param op uint64: el primer Op que hay que conservar (el next que la réplica todavía no aplicó)
* @return error: ErrOpGone si op ya está por debajo de Gone, ErrClosed, ErrFailed
**/
func (s *Store) Retain(op uint64) error {
	return s.retainOps(op)
}

/**
* Gone da el Op desde el que ReadOps responde: los menores pudo borrarlos o moverlos Compact (0 = la historia entera).
* @return uint64
**/
func (s *Store) Gone() uint64 {
	return s.gone.Load()
}

// ---------------------------------------------------------------------------------------------------------------
// Mantenimiento
// ---------------------------------------------------------------------------------------------------------------

/**
* Compact deja solo la última versión de cada id, con el store en uso, reescribiendo los .segment sellados; además
* compacta los índices ordenados que crecieron más del doble de lo que usan. Con Retain no toca los archivos que
* tienen un registro con Op >= el piso; antes de tocar uno sube Gone (ReadOps desde un Op menor da ErrOpGone).
* @param prune bool: true descarta también los eliminados del .recycle (su Ref queda como hueco)
* @return error: ErrCorrupt si un sellado tiene una zona rota (ver Doctor)
**/
func (s *Store) Compact(prune bool) error {
	return s.compact(prune)
}

/**
* Doctor reconstruye el .ref, el .state, los índices y el .ops de un store cerrado a partir de sus .segment y
* .recycle; conserva Retain y Gone.
* @param opts Options: las mismas de Open
* @return error: ErrBusy si el store está abierto
**/
func Doctor(opts Options) error {
	return doctor(opts)
}

// ---------------------------------------------------------------------------------------------------------------
// Motor: varios stores con un solo líder, un solo Op (el LSN), un .wal y un fsync por lote
// ---------------------------------------------------------------------------------------------------------------

/**
* OpenEngine abre (o crea) un motor: toma su candado (engine.state), abre sus stores, rehace los .wal del motor en
* todos los stores que tocan (datos, Ref, índices, .ops y Len) y reserva el bloque siguiente de Op.
* @param opts EngineOptions: Dir obligatorio
* @return *Engine, error: ErrLocked si otro lo tiene abierto, ErrCorrupt
**/
func OpenEngine(opts EngineOptions) (*Engine, error) {
	return openEngine(opts)
}

/**
* Open abre (o crea) el store de un modelo dentro del motor, en <Dir>/<model>/ con los archivos de siempre; uno ya
* abierto responde el mismo *Store. Un store solo (creado con jstore.Open) se adopta: desde ahí es del motor y
* jstore.Open responde ErrEngine. Sus comandos (Insert, Batch, UpdateIf…) pasan por el líder del motor.
* @param model string: no vacío, sin separadores, ni «wal» ni «engine.state»
* @return *Store, error: ErrOptions, ErrEngine (de otro motor), ErrLocked, ErrClosed
**/
func (e *Engine) Open(model string) (*Store, error) {
	return e.open(model)
}

/**
* Stores da los modelos de los stores abiertos del motor, en orden.
* @return []string
**/
func (e *Engine) Stores() []string {
	return e.names()
}

/**
* Close asegura lo pendiente de todos los stores, guarda los NextID, Active y el NextOp exactos y suelta los candados.
* Store.Close de un store del motor responde ErrEngine: se cierra aquí.
* @return error: ErrClosed si ya estaba cerrado
**/
func (e *Engine) Close() error {
	return e.close()
}

/**
* Batch escribe ops de varios stores del motor en un solo comando: un lote, un .wal y un fsync. Todo o nada en todos
* los stores, también tras una caída (incluidos índices y Len). Nunca se parte entre .wal. Ninguna lectura de varios
* registros de ningún store (ni Engine.ReadMany, ni Lens) lo ve a medias.
* @param ops []EngineOp: a lo más MaxCount; vacío responde nil, nil
* @return []ID, error: los ids de los Insert en el orden de ops; *OpError{Index, Err} como Store.Batch, o ErrEngine si
* el store de una op no es de este motor
**/
func (e *Engine) Batch(ops []EngineOp) ([]ID, error) {
	return e.batch(ops)
}

/**
* ReadMany lee ids de varios stores del motor en un mismo momento: no ve a medias ningún comando, tampoco un Batch del
* motor (no es una foto: dos llamadas pueden ver estados distintos).
* @param keys []Key: a lo más MaxCount
* @return []Record, error: uno por key; el que no está va con Status Deleted y Data nil; ErrEngine, ErrCount
**/
func (e *Engine) ReadMany(keys []Key) ([]Record, error) {
	return e.readMany(keys)
}

/**
* Lens da los registros activos de cada store en un mismo momento (no ve a medias un Batch del motor).
* @return map[string]uint64: modelo → Len
**/
func (e *Engine) Lens() map[string]uint64 {
	return e.lens()
}

/**
* ReadOps lee los cambios de todos los stores con Op >= from, en orden del Op del motor; Change.Store dice el store.
* Nunca corta un comando (tampoco uno que cruza stores). Store.ReadOps da solo los de su store.
* @param from uint64: el primer Op (0 = desde el principio)
* @param limit int: 1..MaxCount
* @return []Change, uint64, error: next; ErrOpGone si from < Gone(), ErrCount
**/
func (e *Engine) ReadOps(from uint64, limit int) ([]Change, uint64, error) {
	return e.readOps(from, limit)
}

/**
* Retain fija el piso de Retain en todos los stores del motor (y en los que se abran después). Store.Retain lo fija en
* uno solo.
* @param op uint64: 0 lo quita
* @return error: ErrOpGone si op < Gone(), ErrClosed, ErrFailed
**/
func (e *Engine) Retain(op uint64) error {
	return e.retainOps(op)
}

/**
* Gone da el Op desde el que ReadOps del motor responde: el mayor Gone de sus stores.
* @return uint64
**/
func (e *Engine) Gone() uint64 {
	return e.gone()
}

/**
* DoctorEngine es Doctor de un store de un motor cerrado: rehace su parte de los .wal del motor (que quedan para el
* próximo OpenEngine) y conserva el motor dueño. jstore.Doctor de un store de un motor responde ErrEngine.
* @param opts EngineOptions: las del motor
* @param model string
* @return error: ErrBusy si el motor está abierto, ErrCorrupt, ErrEngine
**/
func DoctorEngine(opts EngineOptions, model string) error {
	return doctorEngine(opts, model)
}
