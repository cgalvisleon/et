package jstore

import (
	"errors"
	"fmt"
)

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
	// ErrConflict: el Op vigente del registro no es el que se esperaba (UpdateIf, DeleteIf, IfOp de un Batch).
	ErrConflict = errors.New("jstore: el registro cambió (conflicto de versión)")
	// ErrRepeated: un Batch trae dos ops sobre el mismo id.
	ErrRepeated = errors.New("jstore: el id se repite en el Batch")
	// ErrOpKind: una op de un Batch no es KindInsert, KindUpdate ni KindDelete.
	ErrOpKind = errors.New("jstore: tipo de op inválido")
	// ErrEngine: el store es de un motor (ábralo con OpenEngine y Engine.Open, ciérrelo con Engine.Close), es de otro
	// motor, o el *Store de una op no es de este motor.
	ErrEngine = errors.New("jstore: el store es de un motor")
	// ErrIndexLost: un IndexRaw quedó perdido (su archivo se dañó, o Doctor): sus claves no se sacan de los datos;
	// quien llama lo vacía con RawReset, lo llena con IndexPut (o Batch) y lo da por listo con RawReady.
	ErrIndexLost = errors.New("jstore: índice de claves crudas perdido (hay que llenarlo de nuevo)")
	// ErrOpOf: el Of de una op de IndexRaw de un Batch no apunta a un Insert del mismo Batch.
	ErrOpOf = errors.New("jstore: Of no apunta a un Insert del Batch")
	// ErrOpGone: ReadOps pide (o Retain retiene) un Op que Compact ya pudo borrar o mover: está por debajo de Gone.
	ErrOpGone = errors.New("jstore: el cambio ya no está (Compact lo borró)")
	// ErrSnapExpired: la foto caducó: los Ref guardados para las fotos abiertas pasaron del tope (EngineOptions.SnapUndo)
	// y se soltaron los de las más viejas; hay que tomar otra.
	ErrSnapExpired = errors.New("jstore: la foto caducó (demasiados cambios desde que se tomó)")
	// ErrTxnDone: la Txn ya terminó (Commit, Rollback o Close).
	ErrTxnDone = errors.New("jstore: la transacción ya terminó")
)

// OpError es el error de una op de un Batch: Index es su posición en ops y Err el error (errors.Is lo alcanza).
type OpError struct {
	Index int
	Err   error
}

// Error da el mensaje con la posición de la op.
func (e *OpError) Error() string {
	return fmt.Sprintf("jstore: op %d: %v", e.Index, e.Err)
}

// Unwrap da el error de la op.
func (e *OpError) Unwrap() error {
	return e.Err
}
