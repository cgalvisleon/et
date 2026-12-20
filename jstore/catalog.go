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
	return s.insert(data, false)
}

/**
* InsertMany guarda varios registros en un solo comando: un lote, un .wal y un fsync. Todo o nada: si uno falla no
* entra ninguno. Nunca se parte entre dos .segment (abre uno nuevo si no cabe en el que va).
* @param datas []any: como en Insert, a lo más MaxCount; vacío responde nil, nil
* @return []ID, error: ids consecutivos en el orden de datas; ErrTooLarge si juntos no caben en un .segment vacío,
* ErrCount, el de json.Marshal, ErrDuplicate (contra lo guardado o entre ellos), ErrIndexKey, ErrIndexFull
**/
func (s *Store) InsertMany(datas []any) ([]ID, error) {
	return s.insertMany(datas, false)
}

/**
* Update escribe una versión nueva de un id, a ciegas: no comprueba si existe.
* @param id ID: uno ya entregado por Insert
* @param data any: como en Insert
* @return error: ErrNotFound si el id no se ha entregado
**/
func (s *Store) Update(id ID, data any) error {
	return s.update(id, data, 0, false, false)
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
	return s.update(id, data, op, true, false)
}

/**
* Delete copia el registro del id al .recycle y lo marca eliminado.
* @param id ID
* @return error: ErrNotFound si el id no está activo
**/
func (s *Store) Delete(id ID) error {
	return s.delete(id, 0, false)
}

/**
* DeleteIf elimina un id solo si su Op vigente es op (control optimista, como UpdateIf).
* @param id ID
* @param op uint64: el Record.Op que se espera; 0 = como Delete
* @return error: ErrNotFound si no está activo, ErrConflict si otro lo cambió desde op
**/
func (s *Store) DeleteIf(id ID, op uint64) error {
	return s.delete(id, op, false)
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
	ids, _, err := s.batch(ops, false)
	return ids, err
}

/**
* BatchOps es Batch que además da los Op que tomó el comando: First es el de ops[0] y cada op siguiente toma el
* siguiente (también IndexPut e IndexDel), hasta Last. Sirve para esperar lo propio con WaitOp(Last) o para anotar el
* Op de cada cambio sin leerlo después.
* @param ops []BatchOp
* @return []ID, Ops, error: como Batch; Ops cero si ops está vacío o falló
**/
func (s *Store) BatchOps(ops []BatchOp) ([]ID, Ops, error) {
	return s.batch(ops, false)
}

// ---------------------------------------------------------------------------------------------------------------
// Escrituras diferidas: publicadas al responder, sin esperar el fsync; WaitDurable las asegura
// ---------------------------------------------------------------------------------------------------------------

/**
* Deferred da las escrituras del store que no esperan el fsync: cada comando queda publicado (lo ven las lecturas,
* ReadOps y las fotos que se abren después) y responde sin esperar el fsync de su .wal; varios comandos diferidos
* comparten un fsync. Su Op queda pendiente de durabilidad hasta WaitDurable, una escritura normal (que asegura antes
* todo lo anterior), cada 1.024 lotes diferidos, el settle o Close. Tras un corte se pueden perder los últimos, pero lo
* que queda es siempre un prefijo en orden de Op y ningún comando queda a medias (ver doc.go).
* @return DeferredWriter
**/
func (s *Store) Deferred() DeferredWriter {
	return DeferredWriter{s}
}

// Insert es Store.Insert sin esperar el fsync.
func (d DeferredWriter) Insert(data any) (ID, error) {
	return d.s.insert(data, true)
}

// InsertMany es Store.InsertMany sin esperar el fsync.
func (d DeferredWriter) InsertMany(datas []any) ([]ID, error) {
	return d.s.insertMany(datas, true)
}

// Update es Store.Update sin esperar el fsync.
func (d DeferredWriter) Update(id ID, data any) error {
	return d.s.update(id, data, 0, false, true)
}

// UpdateIf es Store.UpdateIf sin esperar el fsync.
func (d DeferredWriter) UpdateIf(id ID, data any, op uint64) error {
	return d.s.update(id, data, op, true, true)
}

// Delete es Store.Delete sin esperar el fsync.
func (d DeferredWriter) Delete(id ID) error {
	return d.s.delete(id, 0, true)
}

// DeleteIf es Store.DeleteIf sin esperar el fsync.
func (d DeferredWriter) DeleteIf(id ID, op uint64) error {
	return d.s.delete(id, op, true)
}

// Batch es Store.Batch sin esperar el fsync: todo o nada, también tras un corte.
func (d DeferredWriter) Batch(ops []BatchOp) ([]ID, error) {
	ids, _, err := d.s.batch(ops, true)
	return ids, err
}

// BatchOps es Store.BatchOps sin esperar el fsync: WaitOp(Ops.Last) asegura el comando.
func (d DeferredWriter) BatchOps(ops []BatchOp) ([]ID, Ops, error) {
	return d.s.batch(ops, true)
}

/**
* WaitDurable espera a que todo lo publicado hasta ahora (en un motor, en todos sus stores) sea durable. Los que
* esperan a la vez comparten un fsync, que no toma el turno de escritura: los comandos siguientes se publican mientras.
* @return error: ErrFailed si el fsync falló
**/
func (s *Store) WaitDurable() error {
	return s.w.waitDurable()
}

/**
* WaitOp espera a que op sea durable (y con él todo lo anterior).
* @param op uint64: un Op ya dado (Record.Op, Change.Op)
* @return error: ErrFailed si el fsync falló
**/
func (s *Store) WaitOp(op uint64) error {
	return s.w.waitOp(op)
}

// DurableOp da el último Op durable (en un motor, el del motor): una réplica no debería mandar los que pasan de aquí.
func (s *Store) DurableOp() uint64 {
	return s.w.durable.Load()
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
	ids, _, err := e.batch(ops, false)
	return ids, err
}

/**
* BatchOps es Batch que además da los Op que tomó (First el de ops[0], uno por op en orden, hasta Last).
* @param ops []EngineOp
* @return []ID, Ops, error: como Batch
**/
func (e *Engine) BatchOps(ops []EngineOp) ([]ID, Ops, error) {
	return e.batch(ops, false)
}

/**
* BatchDeferred es Batch sin esperar el fsync: queda publicado y responde; todo o nada en todos los stores, también
* tras un corte, y lo que queda es un prefijo en orden de Op (ver Store.Deferred).
* @param ops []EngineOp
* @return []ID, error: como Batch
**/
func (e *Engine) BatchDeferred(ops []EngineOp) ([]ID, error) {
	ids, _, err := e.batch(ops, true)
	return ids, err
}

/**
* BatchDeferredOps es BatchDeferred que además da los Op que tomó; WaitOp(Ops.Last) lo asegura.
* @param ops []EngineOp
* @return []ID, Ops, error: como Batch
**/
func (e *Engine) BatchDeferredOps(ops []EngineOp) ([]ID, Ops, error) {
	return e.batch(ops, true)
}

/**
* WaitDurable espera a que todo lo publicado hasta ahora en el motor sea durable; los que esperan a la vez comparten
* un fsync.
* @return error: ErrFailed si el fsync falló
**/
func (e *Engine) WaitDurable() error {
	return e.w.waitDurable()
}

/**
* WaitOp espera a que op sea durable (y con él todo lo anterior).
* @param op uint64: un Op ya dado
* @return error: ErrFailed si el fsync falló
**/
func (e *Engine) WaitOp(op uint64) error {
	return e.w.waitOp(op)
}

// DurableOp da el último Op durable del motor: una réplica no debería mandar los que pasan de aquí.
func (e *Engine) DurableOp() uint64 {
	return e.w.durable.Load()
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

// ---------------------------------------------------------------------------------------------------------------
// Fotos fijas (Snap): lecturas exactas a un Op aunque sigan las escrituras, Compact, CreateIndex o DropIndex
// ---------------------------------------------------------------------------------------------------------------

/**
* Snapshot toma una foto fija de todos los stores abiertos del motor en el último Op publicado: un candado y dos
* atómicos por índice ordenado o IndexRaw. Mientras esté abierta, el líder guarda en memoria el Ref que pisa de cada
* id que ella ve; ciérrela con Close (si nadie la cierra, la suelta el recolector de Go al quedar sin uso).
* @return *Snap, error: ErrClosed
**/
func (e *Engine) Snapshot() (*Snap, error) {
	return e.snapshot()
}

/**
* Snapshot toma una foto fija de este store (solo o de un motor): como Engine.Snapshot, solo con s.
* @return *Snap, error: ErrClosed
**/
func (s *Store) Snapshot() (*Snap, error) {
	return s.snapshot()
}

/**
* Op da el Op de la foto: ve exactamente lo publicado hasta él.
* @return uint64
**/
func (sn *Snap) Op() uint64 {
	return sn.c.op
}

/**
* Close suelta la foto: los Ref guardados para ella, las versiones de los árboles y los archivos que Compact soltó
* mientras estaba abierta. Idempotente.
* @return error: nil
**/
func (sn *Snap) Close() error {
	return sn.c.close()
}

/**
* Read lee el registro de un id como estaba en la foto.
* @param s *Store: un store de la foto
* @param id ID
* @return Record, error: ErrNotFound, ErrEngine si s no está en la foto, ErrSnapExpired, ErrClosed
**/
func (sn *Snap) Read(s *Store, id ID) (Record, error) {
	return sn.c.readOne(s, id)
}

/**
* ReadMany lee ids de los stores de la foto, como estaban en ella.
* @param keys []Key: a lo más MaxCount
* @return []Record, error: uno por key; el que no estaba va con Status Deleted y Data nil
**/
func (sn *Snap) ReadMany(keys []Key) ([]Record, error) {
	return sn.c.readMany(keys)
}

/**
* ReadFrom lee una página de los registros activos en la foto desde un id, en orden de id.
* @param s *Store
* @param from ID
* @param limit int: 1..MaxCount
* @return []Record, ID, error: next (0 = no hay más)
**/
func (sn *Snap) ReadFrom(s *Store, from ID, limit int) ([]Record, ID, error) {
	return sn.c.readFrom(s, from, limit)
}

/**
* Len da los registros activos de un store en la foto (O(1): el contador al tomarla).
* @param s *Store
* @return uint64, error
**/
func (sn *Snap) Len(s *Store) (uint64, error) {
	return sn.c.length(s)
}

/**
* Find es Store.Find en la foto. Ve los índices que estaban listos al tomarla: uno creado después responde
* ErrIndexNotFound; un ordenado borrado después sigue respondiendo desde la versión que la foto retuvo; un bitmap
* borrado después, ErrIndexNotFound. En un bitmap cuesta además lo que cambió desde la foto (lee esos registros).
* @param s *Store
* @param name string
* @param value any
* @param limit int
* @return []ID, error
**/
func (sn *Snap) Find(s *Store, name string, value any, limit int) ([]ID, error) {
	return sn.c.find(s, name, value, limit)
}

/**
* Range es Store.Range en la foto (solo el ordenado).
* @param s *Store
* @param name string
* @param from, to any
* @param limit int
* @param after []byte
* @return []ID, []byte, error
**/
func (sn *Snap) Range(s *Store, name string, from, to any, limit int, after []byte) ([]ID, []byte, error) {
	return sn.c.rangeOf(s, name, from, to, limit, after)
}

/**
* Count es Store.Count en la foto.
* @param s *Store
* @param name string
* @param value any
* @return int, error
**/
func (sn *Snap) Count(s *Store, name string, value any) (int, error) {
	return sn.c.count(s, name, value)
}

/**
* ScanRaw es Store.ScanRaw en la foto (la versión del árbol que retuvo).
* @param s *Store
* @param name string
* @param q RawQuery
* @return []RawEntry, []byte, error
**/
func (sn *Snap) ScanRaw(s *Store, name string, q RawQuery) ([]RawEntry, []byte, error) {
	return sn.c.scanRaw(s, name, q, nil)
}

/**
* RawGet es Store.RawGet en la foto.
* @param s *Store
* @param name string
* @param key []byte
* @param limit int
* @return []RawEntry, error
**/
func (sn *Snap) RawGet(s *Store, name string, key []byte, limit int) ([]RawEntry, error) {
	out, _, err := sn.c.scanRaw(s, name, exactRaw(key, limit), nil)
	return out, err
}

/**
* RawValue es Store.RawValue en la foto.
* @param s *Store
* @param name string
* @param key []byte
* @param id ID
* @return []byte, bool, error
**/
func (sn *Snap) RawValue(s *Store, name string, key []byte, id ID) ([]byte, bool, error) {
	return sn.c.rawValue(s, name, key, id, nil)
}

/**
* RawOwner es Store.RawOwner en la foto.
* @param s *Store
* @param name string
* @param key []byte
* @return ID, bool, error
**/
func (sn *Snap) RawOwner(s *Store, name string, key []byte) (ID, bool, error) {
	return sn.c.rawOwner(s, name, key, nil)
}

/**
* RawCount es Store.RawCount en la foto (sin rangos, en O(1)).
* @param s *Store
* @param name string
* @param ranges ...RawRange
* @return int, error
**/
func (sn *Snap) RawCount(s *Store, name string, ranges ...RawRange) (int, error) {
	return sn.c.rawCount(s, name, ranges, nil)
}

// ---------------------------------------------------------------------------------------------------------------
// Transacciones (Txn): lee de una foto, escribe en un búfer y confirma como un solo Engine.Batch
// ---------------------------------------------------------------------------------------------------------------

/**
* Begin empieza una Txn con aislamiento por foto (snapshot isolation): lee de una foto tomada ahora y, al confirmar,
* cada id que actualizó o eliminó debe seguir sin cambios desde ella (gana la primera que confirma).
* @return *Txn, error: ErrClosed
**/
func (e *Engine) Begin() (*Txn, error) {
	return e.begin(TxnOptions{})
}

/**
* BeginWith empieza una Txn con opciones (CheckReads: valida también lo leído con Read y ReadMany).
* @param opts TxnOptions
* @return *Txn, error: ErrClosed
**/
func (e *Engine) BeginWith(opts TxnOptions) (*Txn, error) {
	return e.begin(opts)
}

/**
* Op da el Op de la foto de la Txn.
* @return uint64
**/
func (t *Txn) Op() uint64 {
	return t.snap.c.op
}

/**
* Insert agrega al búfer un documento nuevo: el id se toma ahora (si la Txn no confirma queda como hueco).
* @param s *Store: del motor
* @param data any: como en Store.Insert
* @return ID, error: ErrEngine, ErrTooLarge, ErrIndexKey, el de json.Marshal, ErrCount, ErrTxnDone
**/
func (t *Txn) Insert(s *Store, data any) (ID, error) {
	if err := t.live(); err != nil {
		return 0, err
	}
	return t.insert(s, data)
}

/**
* Update agrega al búfer una versión nueva de un id que la Txn ve activo (en lo propio o en su foto).
* @param s *Store
* @param id ID
* @param data any
* @return error: ErrNotFound, ErrEngine, ErrTooLarge, ErrIndexKey, ErrTxnDone
**/
func (t *Txn) Update(s *Store, id ID, data any) error {
	if err := t.live(); err != nil {
		return err
	}
	return t.write(s, KindUpdate, id, data, 0)
}

/**
* Delete agrega al búfer la eliminación de un id que la Txn ve activo.
* @param s *Store
* @param id ID
* @return error: ErrNotFound, ErrEngine, ErrTxnDone
**/
func (t *Txn) Delete(s *Store, id ID) error {
	if err := t.live(); err != nil {
		return err
	}
	return t.write(s, KindDelete, id, nil, 0)
}

/**
* IndexPut agrega al búfer una entrada (key, id) con value en un IndexRaw.
* @param s *Store
* @param name string
* @param key []byte
* @param id ID
* @param value []byte
* @return error: ErrIndexNotFound, ErrIndexKind, ErrTooLarge, ErrTxnDone
**/
func (t *Txn) IndexPut(s *Store, name string, key []byte, id ID, value []byte) error {
	if err := t.live(); err != nil {
		return err
	}
	return t.raw(s, KindIndexPut, name, key, id, value)
}

/**
* IndexDel agrega al búfer quitar la entrada (key, id) de un IndexRaw.
* @param s *Store
* @param name string
* @param key []byte
* @param id ID
* @return error: ErrIndexNotFound, ErrIndexKind, ErrTooLarge, ErrTxnDone
**/
func (t *Txn) IndexDel(s *Store, name string, key []byte, id ID) error {
	if err := t.live(); err != nil {
		return err
	}
	return t.raw(s, KindIndexDel, name, key, id, nil)
}

/**
* Batch agrega al búfer varias EngineOp, todas o ninguna (IfOp se compara con el Op de la foto; Of apunta a un Insert
* de estas mismas ops).
* @param ops []EngineOp
* @return []ID, error: los ids de los Insert; *OpError con la posición en ops de la que falló
**/
func (t *Txn) Batch(ops []EngineOp) ([]ID, error) {
	return t.batch(ops)
}

/**
* Mark da la marca actual del búfer: RollbackTo(mark) deshace lo escrito después.
* @return int
**/
func (t *Txn) Mark() int {
	return len(t.log)
}

/**
* RollbackTo deshace lo escrito en el búfer después de mark (los ids que tomaron esos Insert quedan como huecos).
* @param mark int: una de Mark
* @return error: ErrCount si mark no es del búfer, ErrTxnDone
**/
func (t *Txn) RollbackTo(mark int) error {
	return t.rollbackTo(mark)
}

/**
* Read lee un id como lo ve la Txn: su versión propia (con Op 0) o la de la foto.
* @param s *Store
* @param id ID
* @return Record, error: ErrNotFound
**/
func (t *Txn) Read(s *Store, id ID) (Record, error) {
	return t.read(s, id)
}

/**
* ReadMany lee ids como los ve la Txn.
* @param keys []Key
* @return []Record, error: uno por key; el que no está va con Status Deleted y Data nil
**/
func (t *Txn) ReadMany(keys []Key) ([]Record, error) {
	return t.readMany(keys)
}

/**
* Find es Find en la foto de la Txn: no ve lo propio (sus valores aún no están en los índices).
* @param s *Store
* @param name string
* @param value any
* @param limit int
* @return []ID, error
**/
func (t *Txn) Find(s *Store, name string, value any, limit int) ([]ID, error) {
	if err := t.live(); err != nil {
		return nil, err
	}
	return t.snap.Find(s, name, value, limit)
}

/**
* Range es Range en la foto de la Txn (no ve lo propio).
* @param s *Store
* @param name string
* @param from, to any
* @param limit int
* @param after []byte
* @return []ID, []byte, error
**/
func (t *Txn) Range(s *Store, name string, from, to any, limit int, after []byte) ([]ID, []byte, error) {
	if err := t.live(); err != nil {
		return nil, nil, err
	}
	return t.snap.Range(s, name, from, to, limit, after)
}

/**
* Count es Count en la foto de la Txn (no ve lo propio).
* @param s *Store
* @param name string
* @param value any
* @return int, error
**/
func (t *Txn) Count(s *Store, name string, value any) (int, error) {
	if err := t.live(); err != nil {
		return 0, err
	}
	return t.snap.Count(s, name, value)
}

/**
* ScanRaw es ScanRaw en la foto con lo propio de la Txn mezclado (sus IndexPut e IndexDel).
* @param s *Store
* @param name string
* @param q RawQuery
* @return []RawEntry, []byte, error
**/
func (t *Txn) ScanRaw(s *Store, name string, q RawQuery) ([]RawEntry, []byte, error) {
	if err := t.live(); err != nil {
		return nil, nil, err
	}
	return t.snap.c.scanRaw(s, name, q, t.rawOf(s, name))
}

/**
* RawGet es RawGet en la foto con lo propio.
* @param s *Store
* @param name string
* @param key []byte
* @param limit int
* @return []RawEntry, error
**/
func (t *Txn) RawGet(s *Store, name string, key []byte, limit int) ([]RawEntry, error) {
	if err := t.live(); err != nil {
		return nil, err
	}
	out, _, err := t.snap.c.scanRaw(s, name, exactRaw(key, limit), t.rawOf(s, name))
	return out, err
}

/**
* RawValue es RawValue en la foto con lo propio.
* @param s *Store
* @param name string
* @param key []byte
* @param id ID
* @return []byte, bool, error
**/
func (t *Txn) RawValue(s *Store, name string, key []byte, id ID) ([]byte, bool, error) {
	if err := t.live(); err != nil {
		return nil, false, err
	}
	return t.snap.c.rawValue(s, name, key, id, t.rawOf(s, name))
}

/**
* RawOwner es RawOwner en la foto con lo propio.
* @param s *Store
* @param name string
* @param key []byte
* @return ID, bool, error
**/
func (t *Txn) RawOwner(s *Store, name string, key []byte) (ID, bool, error) {
	if err := t.live(); err != nil {
		return 0, false, err
	}
	return t.snap.c.rawOwner(s, name, key, t.rawOf(s, name))
}

/**
* RawCount es RawCount en la foto con lo propio.
* @param s *Store
* @param name string
* @param ranges ...RawRange
* @return int, error
**/
func (t *Txn) RawCount(s *Store, name string, ranges ...RawRange) (int, error) {
	if err := t.live(); err != nil {
		return 0, err
	}
	return t.snap.c.rawCount(s, name, ranges, t.rawOf(s, name))
}

/**
* Commit confirma la Txn en un solo comando al líder (un .wal y un fsync, todo o nada, también tras una caída) y la
* termina. Bajo el turno de escritura, antes de dar ningún Op, revisa que cada id actualizado o eliminado siga activo
* con Op <= el de la foto (gana la primera que confirma) y, con CheckReads, que lo leído siga igual.
* @return []ID, error: los ids de los Insert que quedaron; ErrConflict (vuelva a empezar con Begin); *OpError con la
* posición en el búfer (Mark) de la op que falló (ErrDuplicate, ErrIndexFull…); ErrTxnDone
**/
func (t *Txn) Commit() ([]ID, error) {
	ids, _, err := t.commit(false)
	return ids, err
}

/**
* CommitOps es Commit que además da los Op que tomó: First es el de la primera op del búfer que quedó (documentos en
* el orden en que la Txn los tocó primero, después las ops de IndexRaw) y cada una toma el siguiente, hasta Last.
* @return []ID, Ops, error: como Commit; Ops cero si no había nada que escribir
**/
func (t *Txn) CommitOps() ([]ID, Ops, error) {
	return t.commit(false)
}

/**
* CommitDeferred es Commit sin esperar el fsync: la Txn queda publicada (visible) y responde; WaitDurable (o WaitOp con
* el Op de su .wal) la asegura. Tras un corte queda entera o no queda, y lo que queda es un prefijo en orden de Op.
* @return []ID, error: como Commit
**/
func (t *Txn) CommitDeferred() ([]ID, error) {
	ids, _, err := t.commit(true)
	return ids, err
}

/**
* CommitDeferredOps es CommitDeferred que además da los Op que tomó (como CommitOps); WaitOp(Ops.Last) la asegura.
* @return []ID, Ops, error: como Commit
**/
func (t *Txn) CommitDeferredOps() ([]ID, Ops, error) {
	return t.commit(true)
}

/**
* Rollback descarta la Txn y suelta su foto. Idempotente.
* @return error: nil
**/
func (t *Txn) Rollback() error {
	return t.close()
}

/**
* Close es Rollback si la Txn no terminó; después de Commit no hace nada.
* @return error: nil
**/
func (t *Txn) Close() error {
	return t.close()
}
