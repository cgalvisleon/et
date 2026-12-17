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
)
