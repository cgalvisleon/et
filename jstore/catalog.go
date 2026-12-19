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
* Batch escribe varias ops (Insert, Update y Delete) en un solo comando: un lote, un .wal y un fsync. Todo o nada:
* si una falla no se aplica ninguna, y tras una caída queda entero o no queda, también en los índices. Nunca se parte
* entre dos .segment. Update y Delete exigen el id activo y, con IfOp, que su Op vigente sea ese. Un id no puede
* repetirse entre los Update y Delete del Batch. ReadMany, ReadFrom, Find, Range, Count y ReadOps no lo ven a medias
* (un Read de un id ve su versión anterior o la nueva).
* @param ops []BatchOp: a lo más MaxCount; vacío responde nil, nil
* @return []ID, error: los ids de los Insert en el orden de ops (consecutivos); *OpError{Index, Err} con la op que
* falló (ErrNotFound, ErrConflict, ErrDuplicate, ErrRepeated, ErrOpKind, ErrTooLarge, ErrIndexKey, ErrIndexFull, el de
* json.Marshal), o sin posición ErrCount, ErrClosed, ErrFailed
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
* @param def IndexDef: Name, Fields (rutas «a.b»), Kind (IndexSorted o IndexBitmap) y Unique (solo el ordenado)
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
