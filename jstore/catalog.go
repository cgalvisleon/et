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
// Mantenimiento
// ---------------------------------------------------------------------------------------------------------------

/**
* Compact deja solo la última versión de cada id, con el store en uso, reescribiendo los .segment sellados.
* @param prune bool: true descarta también los eliminados del .recycle (su Ref queda como hueco)
* @return error: ErrCorrupt si un sellado tiene una zona rota (ver Doctor)
**/
func (s *Store) Compact(prune bool) error {
	return s.compact(prune)
}

/**
* Doctor reconstruye el .ref y el .state de un store cerrado a partir de sus .segment y .recycle.
* @param opts Options: las mismas de Open
* @return error: ErrBusy si el store está abierto
**/
func Doctor(opts Options) error {
	return doctor(opts)
}
