package jstore

import "errors"

var (
	// ErrCount: la cantidad pedida está fuera de rango (n de Get, rows de Read).
	ErrCount = errors.New("jstore: cantidad fuera de rango")
	// ErrID: el id queda fuera de lo que se puede direccionar.
	ErrID = errors.New("jstore: id fuera de rango")
	// ErrNotFound: el id no existe (fuera de lo usado de su bloque, o un hueco).
	ErrNotFound = errors.New("jstore: id no encontrado")
	// ErrNotOwner: el id es de un bloque de otro nodo; solo el dueño lo escribe.
	ErrNotOwner = errors.New("jstore: el id es de otro nodo")
	// ErrClosed: el store ya está cerrado.
	ErrClosed = errors.New("jstore: store cerrado")
	// ErrFailed: una escritura o un fsync falló; el store no acepta más escrituras hasta reabrirlo.
	ErrFailed = errors.New("jstore: el store falló")
	// ErrLocked: otro proceso tiene abierto el mismo nodo.
	ErrLocked = errors.New("jstore: el nodo ya está abierto")
	// ErrBusy: Compact y Recover son exclusivos y hay otro nodo abierto sobre el store.
	ErrBusy = errors.New("jstore: hay otro nodo abierto")
	// ErrCorrupt: un archivo del store está dañado (encabezado, registro o CRC).
	ErrCorrupt = errors.New("jstore: archivo dañado")
	// ErrTooLarge: el registro no cabe en un segmento.
	ErrTooLarge = errors.New("jstore: registro más grande que un segmento")
	// ErrOptions: las opciones de Open no son válidas.
	ErrOptions = errors.New("jstore: opciones inválidas")
)
