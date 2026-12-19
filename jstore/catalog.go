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
* Update escribe una versión nueva de un id, a ciegas: no comprueba si existe.
* @param id ID: uno ya entregado por Insert
* @param data any: como en Insert
* @return error: ErrNotFound si el id no se ha entregado
**/
func (s *Store) Update(id ID, data any) error {
	return s.update(id, data)
}

/**
* Delete copia el registro del id al .recycle y lo marca eliminado.
* @param id ID
* @return error: ErrNotFound si el id no está activo
**/
func (s *Store) Delete(id ID) error {
	return s.delete(id)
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
* CreateIndex crea un índice y lo llena en línea con los registros que ya existen, por grupos de 1.000; las escrituras
* que llegan mientras tanto también entran. Hasta terminar, sus consultas responden ErrIndexBuilding.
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
// Mantenimiento
// ---------------------------------------------------------------------------------------------------------------

/**
* Compact deja solo la última versión de cada id, con el store en uso, reescribiendo los .segment sellados; además
* compacta los índices ordenados que crecieron más del doble de lo que usan.
* @param prune bool: true descarta también los eliminados del .recycle (su Ref queda como hueco)
* @return error: ErrCorrupt si un sellado tiene una zona rota (ver Doctor)
**/
func (s *Store) Compact(prune bool) error {
	return s.compact(prune)
}

/**
* Doctor reconstruye el .ref, el .state y los índices de un store cerrado a partir de sus .segment y .recycle.
* @param opts Options: las mismas de Open
* @return error: ErrBusy si el store está abierto
**/
func Doctor(opts Options) error {
	return doctor(opts)
}
