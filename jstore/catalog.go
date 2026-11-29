package jstore

// Catálogo de la API pública del store: envolturas delgadas; la implementación vive en los demás archivos con el
// mismo nombre en minúscula. Ver doc.go para el formato y la semántica.

// ---------------------------------------------------------------------------------------------------------------
// Abrir y cerrar
// ---------------------------------------------------------------------------------------------------------------

/**
* Open abre (o crea) el store de opts como el nodo de escritura opts.Node y relee su segmento desde el último checkpoint.
* @param opts Options: RefsDir obligatorio; SegmentDir y BackupDir vacíos = RefsDir
* @return *Store, error: ErrLocked si el nodo ya está abierto, ErrBusy si un Compact o Recover tiene el store, ErrCorrupt
**/
func Open(opts Options) (*Store, error) {
	return open(opts)
}

/**
* Close hace el último checkpoint, cierra los archivos y suelta los candados.
* @return error
**/
func (s *Store) Close() error {
	return s.close()
}

// ---------------------------------------------------------------------------------------------------------------
// Escrituras: cada una se registra en el segmento (un fsync por grupo) antes que su Ref
// ---------------------------------------------------------------------------------------------------------------

/**
* Put guarda data con el próximo id del bloque del nodo, a ciegas.
* @param data any: []byte o json.RawMessage tal cual, string como texto, nil vacío, otro valor como JSON
* @return ID, error: el id asignado; ErrTooLarge si no cabe en un segmento, el de json.Marshal
**/
func (s *Store) Put(data any) (ID, error) {
	return s.put(data)
}

/**
* Set guarda una versión nueva de id, a ciegas; un id eliminado vuelve a quedar activo.
* @param id ID, data any: convertido como en Put
* @return error: ErrNotFound fuera de lo usado de su bloque, ErrNotOwner si el bloque es de otro nodo, el de json.Marshal
**/
func (s *Store) Set(id ID, data any) error {
	return s.set(id, data)
}

/**
* Remove marca id como eliminado, a ciegas: lápida en el segmento y 1 byte en refs; los datos quedan hasta Compact.
* @param id ID
* @return error: los de Set
**/
func (s *Store) Remove(id ID) error {
	return s.remove(id)
}

/**
* Restore vuelve a activo un id eliminado; lee su entrada para no restaurar algo que Compact(false) ya descartó.
* @param id ID
* @return error: los de Set, y ErrNotFound si sus datos ya no existen
**/
func (s *Store) Restore(id ID) error {
	return s.restore(id)
}

// ---------------------------------------------------------------------------------------------------------------
// Lecturas: ciegas, primero la cola y después refs; el registro se verifica con sus CRC
// ---------------------------------------------------------------------------------------------------------------

/**
* Get lee los n ids seguidos desde id y devuelve los que tienen ese status (Active o Deleted), con sus datos.
* @param id ID, n int (1..MaxCount), status int8
* @return []Record, error: ErrCount, ErrID, ErrCorrupt
**/
func (s *Store) Get(id ID, n int, status int8) ([]Record, error) {
	return s.get(id, n, status)
}

/**
* Read recorre los registros activos en orden de id, salta los primeros offset (0 = desde el primero) y devuelve hasta
* rows, sin pasar del id stop (sin incluirlo).
* @param offset int (registros activos a saltar), rows int (0 = sin tope), stop ID (0 = hasta el último bloque)
* @return []Record, error: ErrCount si offset o rows son negativos
**/
func (s *Store) Read(offset, rows int, stop ID) ([]Record, error) {
	return s.read(offset, rows, stop)
}

// ---------------------------------------------------------------------------------------------------------------
// Mantenimiento: exclusivo (ningún otro nodo abierto) y a demanda
// ---------------------------------------------------------------------------------------------------------------

/**
* Compact deja en los segmentos del nodo solo la última versión de cada id y trae del backup los restaurados; con
* backup manda los eliminados al backup, sin backup los descarta (sus entradas quedan como huecos).
* @param backup bool
* @return error: ErrBusy si hay otro nodo abierto
**/
func (s *Store) Compact(backup bool) error {
	return s.compact(backup)
}

/**
* Recover rehace refs, states y los NodeState desde todos los segmentos y backups, verificando cada registro.
* @return error: ErrBusy si hay otro nodo abierto
**/
func (s *Store) Recover() error {
	return s.recoverAll()
}
