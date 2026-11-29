package btree

import (
	"errors"
	"sync"

	"github.com/cgalvisleon/et/store/internal/buffer"
	"github.com/cgalvisleon/et/store/internal/page"
	"github.com/cgalvisleon/et/store/internal/wal"
	"github.com/cgalvisleon/et/store/internal/xact"
)

/**
* Write escribe una versión nueva de id, con los pasos 2 a 9 del orden de un cambio (store/doc.go): bajar hasta la
* hoja y bloquearla en exclusivo (terminando antes las particiones incompletas del camino), mirar la última versión
* que cuenta, comprobar la condición, partir la hoja si no hay espacio (y volver a bajar), reservar en el WAL con la
* hoja bloqueada, aplicar con la clave (id, lsn), soltar y escribir el registro. La versión nueva va antes que todas las
* del id: su lsn es el mayor.
* @param id string, w Write
* @return Result, error: *WaitError si otra transacción en curso tiene la versión más nueva (no se escribió nada),
* ErrSerialization, ErrIDLength, ErrEntryTooLarge o el error de la caché o del WAL
**/
func (t *BTree) Write(id string, w Write) (Result, error) {
	if err := checkWrite(id, w); err != nil {
		return Result{}, err
	}
	wb := getWriteBufs(id, w)
	defer putWriteBufs(wb)
	k := searchKey([]byte(id))
	defer t.guard.leave(t.guard.enter())
	var hs hints
	defer t.flushHints(&hs)
	prep := beforeSplit{prune: t.horizon != nil, grow: t.grower != nil, recode: true}
	for {
		h, n, rootLevel, err := t.leafForWrite(k, len(wb.item()))
		if err != nil {
			var fe *finishError // solo con error: el destino de errors.As se va al heap
			if !errors.As(err, &fe) {
				return Result{}, err
			}
			if err := t.finishSplit(fe.block); err != nil {
				return Result{}, err
			}
			continue
		}
		res, done, err := t.writeLeaf(h, n, k, wb, w, rootLevel, &hs, &prep)
		if err != nil || done {
			return res, err
		}
	}
}

/**
* leafForWrite devuelve la hoja donde va k, bloqueada en exclusivo y sin partición incompleta: la de la pista de
* inserción rápida si sirve, si no bajando por el árbol.
* @param k key, size int: largo de la entrada a insertar
* @return buffer.Handle, node, uint32: nivel de la raíz (al menos 1 con la pista), error: *finishError
**/
func (t *BTree) leafForWrite(k key, size int) (buffer.Handle, node, uint32, error) {
	if h, n, ok := t.tryFastLeaf(k, size); ok {
		return h, n, 1, nil
	}
	return t.descend(k, 0, buffer.Exclusive, true)
}

/**
* tryFastLeaf es la inserción rápida al final (como el fastpath de _bt_search_insert): si la pista es la hoja de más
* a la derecha, sin partición incompleta, con lugar, y k va después de su primera clave, k es suya sin bajar: una hoja
* sin clave alta recibe todo lo que pasa su cota baja. Si no sirve, borra la pista.
* @param k key, size int
* @return buffer.Handle, node: bloqueada en exclusivo, bool: si sirvió
**/
func (t *BTree) tryFastLeaf(k key, size int) (buffer.Handle, node, bool) {
	blk := page.BlockNumber(t.fastLeaf.Load())
	if blk == 0 {
		return nil, node{}, false
	}
	h, n, err := t.lockNode(blk, buffer.Exclusive)
	if err == nil {
		if n.leaf() && n.rightmost() && !n.incomplete() && n.dataCount() > 0 && fits(n.p, size) {
			if first, err := n.keyAt(n.firstData()); err == nil && compareKeys(k, first) > 0 {
				return h, n, true
			}
		}
		h.Release()
	}
	t.fastLeaf.CompareAndSwap(uint32(blk), 0)
	return nil, node{}, false
}

/**
* writeLeaf hace los pasos 3 a 9 sobre la hoja ya bloqueada, y la suelta.
* @param h buffer.Handle, n node: la hoja, bloqueada en exclusivo
* @param k key: searchKey(id), wb *writeBufs: la entrada sin lsn y el gancho UnderLock, w Write, rootLevel uint32
* @param hs *hints: las marcas de visibilidad que se ponen al mirar las versiones
* @param prep *beforeSplit: lo que todavía se puede intentar antes de partir (una vez cada cosa por Write)
* @return Result, bool: false si la hoja se partió (o se soltó para extender) y hay que volver a bajar, error
**/
func (t *BTree) writeLeaf(h buffer.Handle, n node, k key, wb *writeBufs, w Write, rootLevel uint32, hs *hints, prep *beforeSplit) (Result, bool, error) {
	pos, err := n.lowerBound(k)
	if err != nil {
		h.Release()
		return Result{}, true, err
	}
	hs.at(h)
	latest, err := t.latest(n, pos, k.id, w, hs)
	hs.at(nil)
	if err != nil {
		h.Release()
		return Result{}, true, err
	}
	if !t.decide(latest, w) {
		h.Release()
		return Result{}, true, nil
	}
	if needsRewrite(n, k.id) {
		// Una hoja del formato 1 pasa a la forma 2 antes de cambiarla (migración perezosa), y una de la forma 2 cuyo
		// prefijo no tiene el id lo acorta; si así no cabe, se parte y se vuelve a bajar
		nn, ok, err := t.rewriteLeaf(h, n, k.id)
		if err != nil {
			h.Release()
			return Result{}, true, err
		}
		if !ok {
			return Result{}, false, t.splitAndFinish(h, n, pos, w.XID)
		}
		n = nn
		if pos, err = n.lowerBound(k); err != nil {
			h.Release()
			return Result{}, true, err
		}
	}
	if !fits(n.p, len(wb.item())-len(n.pre)) {
		if prep.prune && !prep.horizonRead {
			// El horizonte (xact OldestActive en el motor) toma el mutex de las transacciones y las recorre: se lee
			// con la hoja suelta y se vuelve a bajar. Uno ya viejo al podar solo poda menos (tarea 129 de F-23)
			h.Release()
			prep.horizon, prep.horizonRead = t.horizon(), true
			return Result{}, false, nil
		}
		if prep.prune {
			prep.prune = false
			removed, err := t.pruneLeaf(h, n, prep.horizon)
			if err == nil && removed > 0 {
				n, err = readNode(n.blk, h.Page()) // la poda compactó la hoja: sus vistas cambiaron
			}
			if err != nil {
				h.Release()
				return Result{}, true, err
			}
			if removed > 0 { // la hoja cambió: se vuelve a buscar la posición y la última versión
				return t.writeLeaf(h, n, k, wb, w, rootLevel, hs, prep)
			}
		}
		if prep.recode && n.v2 {
			// Si las entradas comparten hoy un prefijo más largo que el de la hoja (se acortó por un id que ya no
			// está, o una limpieza quitó las de los bordes), recortarlas puede hacer lugar sin partir
			prep.recode = false
			if longerPrefix(n, k.id) {
				nn, ok, err := t.rewriteLeaf(h, n, k.id)
				if err != nil {
					h.Release()
					return Result{}, true, err
				}
				if ok {
					return t.writeLeaf(h, nn, k, wb, w, rootLevel, hs, prep)
				}
			}
		}
		if prep.grow {
			// La página nueva de la partición se pide antes, con la hoja suelta: extender el archivo es lento y con
			// la hoja de más a la derecha bloqueada frenaba a todos los escritores (tarea 100 de F-23)
			prep.grow = false
			h.Release()
			return Result{}, false, t.grower.Grow(t.file, w.XID)
		}
		return Result{}, false, t.splitAndFinish(h, n, pos, w.XID)
	}

	if err := t.clearVisible(n); err != nil {
		h.Release()
		return Result{}, true, err
	}
	flags, delta := countChange(latest.Live, !w.Tombstone)
	if w.Commit {
		flags |= wal.FlagCommit
	}
	refs := []wal.BlockRef{{Delta: wb.leafWrite(pos)}}
	res, err := t.logChange(wal.KindLeafWrite, w.XID, flags, refs, []buffer.Handle{h}, wb.underLockFor(w, delta))
	h.Release()
	if err != nil {
		return Result{}, true, err
	}
	lsn := res.LSN()
	if err := res.Write(); err != nil {
		return Result{}, true, err
	}
	if n.rightmost() && rootLevel >= 1 {
		t.fastLeaf.Store(uint32(n.blk))
	}
	return Result{Applied: true, LSN: lsn, CountDelta: delta}, true, nil
}

// beforeSplit es lo que una escritura que no cabe intenta antes de partir la hoja, una vez cada cosa: podar sus
// versiones muertas (pruneLeaf, con el horizonte leído antes con la hoja suelta), recortar sus entradas con un prefijo
// más largo (longerPrefix) y extender el archivo con la hoja suelta (fsm.Grower).
type beforeSplit struct {
	prune, grow bool
	recode      bool
	horizonRead bool     // si ya se leyó el horizonte de la poda (con la hoja suelta)
	horizon     page.XID // el horizonte leído
}

/**
* pruneLeaf quita de la hoja, bloqueada en exclusivo, las versiones en línea que ningún snapshot puede ver, con el
* mismo criterio que la limpieza (planLeaf con el horizonte de Config.Horizon, sin congelar, sin marcar
* «liberándose» ni liberar desbordes, sin bits del mapa) y su mismo registro: un KindLeafVacuum con solo la lista de
* quitar y xid 0. Es la limpieza simple / bottom-up deletion de nbtree: una hoja llena de versiones muertas se vacía
* en lugar de partirse. Como el registro lleva la lista de números, una réplica que lo rehace queda igual byte a
* byte. Una hoja con page.FlagAllVisible no tiene nada muerto (y quitar no le cambia la marca): no se mira. Las
* versiones de un id que vienen de la hoja izquierda no heredan su versión de referencia (no se mira esa hoja): poda
* menos que la limpieza, nunca más; tampoco se mira la hermana derecha (la limpieza puede estar desenganchando hojas
* ahí): si el último id de la hoja puede seguir a la derecha, su lápida se queda.
* El horizonte se lee antes de bloquear la hoja (writeLeaf): calcularlo con la hoja bloqueada frenaba a todos los que
* la esperan mientras se tomaba el mutex de las transacciones.
* @param h buffer.Handle, n node: la hoja, bloqueada en exclusivo; sigue bloqueada al volver
* @param horizon page.XID: Config.Horizon leído con la hoja suelta (uno más viejo solo poda menos)
* @return int: cuántas versiones quitó, error
**/
func (t *BTree) pruneLeaf(h buffer.Handle, n node, horizon page.XID) (int, error) {
	if n.p.Flags()&page.FlagAllVisible != 0 {
		return 0, nil
	}
	plan, err := t.planLeaf(n, VacuumOptions{Horizon: horizon}, nil, false)
	if err != nil || len(plan.remove) == 0 {
		return 0, err
	}
	if err := t.logVacuum(h, pageVacuum{remove: plan.remove}, 0); err != nil {
		return 0, err
	}
	t.pruned.Add(uint64(len(plan.remove)))
	return len(plan.remove), nil
}

/**
* longerPrefix dice si las entradas de una hoja de la forma 2 y el id que llega comparten un prefijo más largo que el
* de la hoja (el que elegiría rewriteLeaf).
* @param n node: una hoja de la forma 2 con el id dentro de su prefijo, id []byte
* @return bool
**/
func longerPrefix(n node, id []byte) bool {
	if n.dataCount() == 0 || len(n.pre) >= MaxPrefixLen {
		return false
	}
	first, err := n.entryAt(n.firstData())
	if err != nil {
		return false
	}
	last, err := n.entryAt(n.maxOff())
	if err != nil {
		return false
	}
	shared := min(commonPrefixKeys(first.key(), last.key()), commonPrefixKeys(first.key(), key{id: id}))
	return min(shared, MaxPrefixLen) > len(n.pre)
}

/**
* clearVisible borra los bits de la hoja en el mapa de visibilidad antes de cambiarla (KindVMClear, con la hoja
* bloqueada en exclusivo): si la hoja tiene page.FlagAllVisible su bit puede estar puesto, y el registro del mapa va
* antes que el de la hoja, así ningún prefijo del WAL deja una hoja con una versión nueva y su bit puesto (la limpieza
* la saltaría). El registro de la hoja apaga la marca de la página. Sin mapa no hace nada.
* @param n node: la hoja, bloqueada en exclusivo
* @return error
**/
func (t *BTree) clearVisible(n node) error {
	if t.vm == nil || n.p.Flags()&page.FlagAllVisible == 0 {
		return nil
	}
	return t.vm.Clear(t.file, n.blk)
}

// writeBufs son los búferes de una Write, reusados entre escrituras (writeBufsPool) para no asignarlos en cada una:
// el delta de KindLeafWrite y el gancho UnderLock con el delta de Count. Al volver de Write nada los referencia: el
// WAL copia el registro al reservarlo y la hoja copia la entrada al aplicarla.
type writeBufs struct {
	delta      []byte                        // número del ítem (2) + la entrada de la forma 2 con el id entero
	count      func(lsn page.LSN, delta int) // Write.UnderLock de la escritura en curso
	countDelta int
	underLock  func(lsn page.LSN) // = runUnderLock, armada una vez al crear el búfer
}

// maxPooledDelta es el mayor búfer de delta que vuelve al pool (las entradas en línea miden hasta MaxEntrySize).
const maxPooledDelta = 4 << 10

// writeBufsPool guarda los writeBufs libres.
var writeBufsPool = sync.Pool{New: func() any {
	wb := &writeBufs{}
	wb.underLock = wb.runUnderLock
	return wb
}}

/**
* getWriteBufs toma un writeBufs del pool con la entrada de la forma 2 de la escritura (appendEntry2) detrás de los
* 2 bytes del número del ítem.
* @param id string, w Write
* @return *writeBufs
**/
func getWriteBufs(id string, w Write) *writeBufs {
	wb := writeBufsPool.Get().(*writeBufs)
	wb.delta = appendEntry2(append(wb.delta[:0], 0, 0), id, w)
	return wb
}

/**
* putWriteBufs devuelve wb al pool, sin el gancho de la escritura.
* @param wb *writeBufs
**/
func putWriteBufs(wb *writeBufs) {
	wb.count, wb.countDelta = nil, 0
	if cap(wb.delta) > maxPooledDelta {
		wb.delta = nil
	}
	writeBufsPool.Put(wb)
}

// item es la entrada sin lsn.
func (wb *writeBufs) item() []byte { return wb.delta[2:] }

/**
* leafWrite completa el delta de KindLeafWrite con el número del ítem (como leafWriteDelta, sin copiar la entrada).
* @param off page.OffsetNumber
* @return []byte: el delta; vale hasta putWriteBufs
**/
func (wb *writeBufs) leafWrite(off page.OffsetNumber) []byte {
	le.PutUint16(wb.delta, uint16(off)|leafWriteForm2)
	return wb.delta
}

/**
* underLockFor adapta Write.UnderLock a la firma de wal.Log.Reserve, con el delta de Count ya decidido.
* @param w Write, delta int
* @return func(lsn page.LSN): nil si w no tiene UnderLock
**/
func (wb *writeBufs) underLockFor(w Write, delta int) func(lsn page.LSN) {
	if w.UnderLock == nil {
		return nil
	}
	wb.count, wb.countDelta = w.UnderLock, delta
	return wb.underLock
}

// runUnderLock corre el gancho de la escritura en curso (lo llama wal.Log.Reserve bajo su writeMu).
func (wb *writeBufs) runUnderLock(lsn page.LSN) { wb.count(lsn, wb.countDelta) }

/**
* decide aplica la condición de la escritura a la última versión que cuenta. Remove (lápida) de un id sin versión
* viva no escribe nada.
* @param latest Latest, w Write
* @return bool: si se escribe
**/
func (t *BTree) decide(latest Latest, w Write) bool {
	if w.Tombstone && !latest.Live {
		return false
	}
	return w.Check == nil || w.Check(latest) == Apply
}

/**
* countChange dice cómo cambia la cantidad de ids vivos: marcas del registro y delta de Result.
* @param wasLive, isLive bool
* @return wal.Flags, int
**/
func countChange(wasLive, isLive bool) (wal.Flags, int) {
	switch {
	case isLive && !wasLive:
		return wal.FlagCountAdd, 1
	case !isLive && wasLive:
		return wal.FlagCountSub, -1
	}
	return 0, 0
}

/**
* latest busca, desde pos, la versión del id que cuenta para la escritura (paso 3 y 4 del orden de un cambio): la
* propia de su transacción, o la última confirmada; salta las abortadas. Si la más nueva no abortada es de otra
* transacción en curso devuelve *WaitError. Sigue a la derecha si las versiones del id continúan en la hermana: la
* bloquea en compartido con la hoja todavía bloqueada (de izquierda a derecha, como _bt_check_unique), y la suelta
* antes de volver.
* @param n node: la hoja, bloqueada en exclusivo; pos page.OffsetNumber, id []byte, w Write
* @param hs *hints: apunta a la hoja; al seguir a la derecha, a la hermana
* @return Latest, error: *WaitError o ErrSerialization
**/
func (t *BTree) latest(n node, pos page.OffsetNumber, id []byte, w Write, hs *hints) (Latest, error) {
	var right buffer.Handle
	defer func() { releaseAll(right) }()
	cur, off := n, pos
	for {
		if off > cur.maxOff() {
			if cur.rightmost() {
				return Latest{}, nil
			}
			next, level := cur.o.Next, cur.o.Level
			releaseAll(right)
			h, nn, err := t.lockNode(next, buffer.Share)
			if right = h; err != nil {
				return Latest{}, err
			}
			hs.at(h)
			if nn.o.Level != level {
				return Latest{}, corruptAt(next, "right sibling at level %d, expected %d", nn.o.Level, level)
			}
			cur, off = nn, nn.firstData()
			continue
		}
		e, err := cur.entryAt(off)
		if err != nil || !e.idEqual(id) {
			return Latest{}, err
		}
		if l, done, err := t.counts(e, w, hs); done || err != nil {
			return l, err
		}
		off++
	}
}

/**
* counts decide si una versión es la que cuenta para la escritura w. Una «liberándose» nunca cuenta.
* @param e entry, w Write, hs *hints
* @return Latest, bool: si la búsqueda termina acá, error: *WaitError o ErrSerialization
**/
func (t *BTree) counts(e entry, w Write, hs *hints) (Latest, bool, error) {
	if e.freeing() {
		return Latest{}, false, nil
	}
	own := w.XID
	if w.Snapshot != nil && w.Snapshot.Own != 0 {
		own = w.Snapshot.Own
	}
	if own != 0 && e.xid() == own {
		return Latest{Version: e.version(), Live: !e.tombstone()}, true, nil
	}
	st, err := t.statusOf(e, hs)
	switch {
	case err != nil:
		return Latest{}, true, err
	case st == xact.StatusAborted:
		return Latest{}, false, nil
	case st != xact.StatusCommitted:
		return Latest{}, true, &WaitError{XID: e.xid()}
	case w.Snapshot != nil && e.flags()&EntryFrozen == 0 && !w.Snapshot.Visible(e.xid(), st):
		return Latest{}, true, ErrSerialization
	}
	return Latest{Version: e.version(), Live: !e.tombstone()}, true, nil
}
