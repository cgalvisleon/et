package jstore

import "errors"

var (
	// ErrCount: el límite pedido está fuera de rango (limit de ReadFrom).
	ErrCount = errors.New("jstore: cantidad fuera de rango")
	// ErrID: el id queda fuera de lo que se puede direccionar.
	ErrID = errors.New("jstore: id fuera de rango")
	// ErrNotFound: el id no existe, es un hueco o está eliminado.
	ErrNotFound = errors.New("jstore: id no encontrado")
	// ErrClosed: el store ya está cerrado.
	ErrClosed = errors.New("jstore: store cerrado")
	// ErrFailed: una escritura o un fsync falló; el store no acepta más escrituras hasta reabrirlo.
	ErrFailed = errors.New("jstore: el store falló")
	// ErrLocked: otro proceso tiene abierto el store.
	ErrLocked = errors.New("jstore: el store ya está abierto")
	// ErrBusy: Doctor necesita el store cerrado y está abierto.
	ErrBusy = errors.New("jstore: el store está abierto")
	// ErrCorrupt: un archivo del store está dañado; Doctor lo reconstruye desde los .segment.
	ErrCorrupt = errors.New("jstore: archivo dañado")
	// ErrTooLarge: el registro no cabe en un .segment.
	ErrTooLarge = errors.New("jstore: registro más grande que un segmento")
	// ErrOptions: las opciones de Open no son válidas.
	ErrOptions = errors.New("jstore: opciones inválidas")
	// ErrIndexDef: la definición del índice no es válida (nombre, campos o tipo).
	ErrIndexDef = errors.New("jstore: definición de índice inválida")
	// ErrIndexExists: ya hay un índice con ese nombre.
	ErrIndexExists = errors.New("jstore: el índice ya existe")
	// ErrIndexNotFound: no hay un índice con ese nombre.
	ErrIndexNotFound = errors.New("jstore: índice no encontrado")
	// ErrIndexBuilding: el índice todavía se está llenando (CreateIndex no ha terminado).
	ErrIndexBuilding = errors.New("jstore: el índice se está construyendo")
	// ErrIndexKind: el tipo del índice no admite esa consulta (Range en un bitmap).
	ErrIndexKind = errors.New("jstore: el tipo de índice no admite la operación")
	// ErrIndexKey: el valor indexado es demasiado largo (1.024 B en el ordenado, 200 B en el bitmap).
	ErrIndexKey = errors.New("jstore: valor de índice demasiado largo")
	// ErrIndexValue: el valor de una consulta no se puede indexar (objeto, lista o más valores que campos).
	ErrIndexValue = errors.New("jstore: valor de consulta inválido")
	// ErrIndexFull: el bitmap ya tiene 256 valores distintos; use un índice ordenado.
	ErrIndexFull = errors.New("jstore: el bitmap no admite más valores distintos")
	// ErrDuplicate: el valor ya lo tiene otro registro en un índice único.
	ErrDuplicate = errors.New("jstore: valor duplicado en un índice único")
)
