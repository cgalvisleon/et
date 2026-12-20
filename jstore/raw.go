package jstore

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
)

// IndexRaw: un índice de claves crudas. Quien llama calcula la clave (bytes que jstore no interpreta); cada entrada es
// clave + id (+ un valor opcional) y el orden es por los bytes de la clave y luego por el id. Se escribe con IndexPut e
// IndexDel en el mismo comando que los documentos (Batch, Engine.Batch) y viaja en el .wal, así que una caída deja el
// comando entero o nada también en estas claves. No se saca de los datos: Doctor no lo puede rehacer y lo deja perdido
// (ErrIndexLost) hasta que quien llama lo llena de nuevo (RawReset, IndexPut…, RawReady).
//
// En el árbol (el mismo B+tree del índice ordenado) cada entrada es la clave escapada (0x00 escrito 0x00 0xFF, más
// 0x00 0x01 al final, así ninguna clave es prefijo de otra y comparar bytes es comparar claves), el id (8 B) y el valor.

const (
	// KindIndexPut es una op de Batch que pone una entrada (Index, Key, ID, Value) en un IndexRaw: la crea o cambia su
	// valor; en un único, ErrDuplicate si la clave ya es de otro id.
	KindIndexPut uint8 = 3
	// KindIndexDel es una op de Batch que quita la entrada (Index, Key, ID) de un IndexRaw si está; en un único suelta
	// la clave solo si su dueño es ID.
	KindIndexDel uint8 = 4
	// MaxRawSize es el tope de una entrada de un IndexRaw: el largo de la clave, más uno por cada byte 0x00 de ella, más
	// el largo del valor (así caben al menos tres entradas por página de 4 KB).
	MaxRawSize = 1300
	// rawMagic abre la cola de ops de IndexRaw de un .wal.
	rawMagic = "JRAW"
	// rawTrailer es el encabezado de esa cola: «JRAW» (4), CRC-32C de lo que sigue (4), Count (4), Length (4).
	rawTrailer = 16
)

// RawEntry es una entrada de un IndexRaw.
type RawEntry struct {
	Key   []byte
	ID    ID
	Value []byte // nil si no tiene
}

// RawRange es un rango de claves de un IndexRaw: [From, To). From nil = desde la primera, To nil = hasta la última. Con
// Prefix no nil son las claves que empiezan por Prefix (From y To no se usan; Prefix vacío = todas). La clave exacta k
// es {From: k, To: k + 0x00}.
type RawRange struct {
	From   []byte
	To     []byte
	Prefix []byte
}

// RawQuery es una consulta a un IndexRaw (ScanRaw).
type RawQuery struct {
	Ranges  []RawRange // vacío = todo el índice; se ordenan y se juntan los que se tocan (nunca da una entrada dos veces)
	Reverse bool       // de la última entrada a la primera
	Limit   int        // cuántas entradas, 1..MaxCount
	After   []byte     // el cursor que dio la página anterior (nil = desde el principio)
}

// isRaw dice si un Kind es una op de IndexRaw.
func isRaw(kind uint8) bool {
	return kind == KindIndexPut || kind == KindIndexDel
}

// ---------------------------------------------------------------------------------------------------------------
// Claves
// ---------------------------------------------------------------------------------------------------------------

// rawEscape agrega a dst los bytes de key con 0x00 escrito 0x00 0xFF (sin el final).
func rawEscape(dst, key []byte) []byte {
	for _, b := range key {
		if b == 0 {
			dst = append(dst, 0, 0xFF)
		} else {
			dst = append(dst, b)
		}
	}
	return dst
}

// rawKey es la clave escapada con su final (0x00 0x01): lo que va en el árbol antes del id.
func rawKey(key []byte) []byte {
	return append(rawEscape(make([]byte, 0, len(key)+2), key), 0, 1)
}

// rawHead es el comienzo de la entrada de (clave, id) en el árbol: la clave escapada y el id.
func rawHead(esc []byte, id ID) []byte {
	return binary.BigEndian.AppendUint64(append(make([]byte, 0, len(esc)+idBytes), esc...), uint64(id))
}

// rawSize es lo que cuenta para MaxRawSize.
func rawSize(key, value []byte) int {
	n := len(key) + len(value)
	for _, b := range key {
		if b == 0 {
			n++
		}
	}
	return n
}

// decodeRaw separa una entrada del árbol en clave, id y valor (copias).
func decodeRaw(k []byte) RawEntry {
	key := []byte{}
	i := 0
	for i+1 < len(k) {
		if k[i] == 0 {
			if k[i+1] == 1 {
				break
			}
			key = append(key, 0)
			i += 2
			continue
		}
		key = append(key, k[i])
		i++
	}
	i += 2
	e := RawEntry{Key: key, ID: ID(binary.BigEndian.Uint64(k[i:]))}
	if v := k[i+idBytes:]; len(v) > 0 {
		e.Value = bytes.Clone(v)
	}
	return e
}

// bounds da el rango del árbol de un RawRange: desde lo (incluida) hasta hi (excluida); nil = sin tope.
func (r RawRange) bounds() (lo, hi []byte) {
	if r.Prefix != nil {
		p := rawEscape(nil, r.Prefix)
		return p, successor(p)
	}
	if r.From != nil {
		lo = rawKey(r.From)
	}
	if r.To != nil {
		hi = rawKey(r.To)
	}
	return lo, hi
}

// span es un rango del árbol: [lo, hi), nil = sin tope.
type span struct{ lo, hi []byte }

// spans da los rangos del árbol de una consulta, ordenados, sin vacíos y juntando los que se tocan.
func spans(ranges []RawRange) []span {
	if len(ranges) == 0 {
		return []span{{}}
	}
	out := make([]span, 0, len(ranges))
	for _, r := range ranges {
		lo, hi := r.bounds()
		if lo != nil && hi != nil && bytes.Compare(lo, hi) >= 0 {
			continue
		}
		out = append(out, span{lo, hi})
	}
	slices.SortFunc(out, func(a, b span) int { return bytes.Compare(a.lo, b.lo) }) // nil = vacío = el menor
	merged := out[:0]
	for _, sp := range out {
		if n := len(merged); n > 0 {
			last := &merged[n-1]
			if last.hi == nil || bytes.Compare(sp.lo, last.hi) <= 0 {
				if last.hi != nil && (sp.hi == nil || bytes.Compare(sp.hi, last.hi) > 0) {
					last.hi = sp.hi
				}
				continue
			}
		}
		merged = append(merged, sp)
	}
	return merged
}

// ---------------------------------------------------------------------------------------------------------------
// Crear, perder, vaciar y dar por lleno
// ---------------------------------------------------------------------------------------------------------------

// createRaw crea un IndexRaw vacío y listo (no se llena desde los datos): su archivo y su definición en el .index.
func (s *Store) createRaw(def IndexDef) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	if s.indexes().get(def.Name) != nil {
		return ErrIndexExists
	}
	ix, _, err := s.openIndex(def)
	if err != nil {
		return err
	}
	err = ix.m.build(s.w.st.NextOp)
	if err == nil {
		ix.m.ready()
		err = ix.m.sync()
	}
	set := s.indexes().with(ix)
	if err == nil {
		err = s.writeDefs(set, ix)
	}
	if err != nil {
		ix.m.close()
		s.removeIndexFile(def)
		return err
	}
	s.ix.Store(set)
	return nil
}

// removeIndexFile borra el archivo de un índice.
func (s *Store) removeIndexFile(def IndexDef) {
	os.Remove(filepath.Join(s.paths.dir(indexDir), s.indexFileName(def)))
}

/**
* loseRaw deja un IndexRaw vacío y perdido (bit Lost en su encabezado, asegurado): sus claves no se pueden sacar de los
* datos. Las consultas y las escrituras responden ErrIndexLost hasta que quien llama lo llena (RawReset y RawReady).
* @param ix *index
* @return error
**/
func (s *Store) loseRaw(ix *index) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	ix.lost.Store(true)
	ix.filling.Store(false)
	return s.emptyRaw(ix)
}

// emptyRaw deja un IndexRaw vacío y marcado perdido en disco, con Applied = NextOp: lo de los .wal de antes no se rehace
// en él (bajo writeMu).
func (s *Store) emptyRaw(ix *index) error {
	ix.raw.lost = true
	ix.raw.applied = max(ix.raw.applied, s.w.st.NextOp)
	return ix.raw.reset()
}

/**
* rawReset vacía un IndexRaw para llenarlo en línea: queda perdido en disco (si el proceso cae antes de rawReady sigue
* perdido) y en memoria acepta escrituras; sus consultas responden ErrIndexBuilding.
* @param name string
* @return error: ErrIndexNotFound, ErrIndexKind
**/
func (s *Store) rawReset(name string) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	ix, err := s.rawIndex(name)
	if err != nil {
		return err
	}
	ix.lost.Store(true)
	if err := s.emptyRaw(ix); err != nil {
		return err
	}
	ix.filling.Store(true)
	return nil
}

/**
* rawReady da por lleno un IndexRaw que se vació con rawReset: quita el bit Lost y lo asegura (con lo escrito hasta ahí).
* @param name string
* @return error: ErrIndexNotFound, ErrIndexKind, ErrIndexLost si no se vació con RawReset
**/
func (s *Store) rawReady(name string) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	ix, err := s.rawIndex(name)
	if err != nil {
		return err
	}
	if !ix.filling.Load() {
		if ix.lost.Load() {
			return ErrIndexLost
		}
		return nil
	}
	ix.raw.lost, ix.raw.dirty = false, true
	if err := ix.raw.sync(); err != nil {
		return err
	}
	ix.filling.Store(false)
	ix.lost.Store(false)
	return nil
}

// rawIndex da el IndexRaw de un nombre (bajo writeMu).
func (s *Store) rawIndex(name string) (*index, error) {
	if err := s.writable(); err != nil {
		return nil, err
	}
	ix := s.indexes().get(name)
	if ix == nil {
		return nil, ErrIndexNotFound
	}
	if ix.def.Kind != IndexRaw {
		return nil, ErrIndexKind
	}
	return ix, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Escritura: quien llama arma la op; el líder la planea contra el árbol y lo que el lote ya planeó
// ---------------------------------------------------------------------------------------------------------------

/**
* rawCommand arma, en la goroutine de quien llama, el comando de una op de IndexRaw.
* @param kind uint8: KindIndexPut o KindIndexDel
* @param name string: el índice
* @param key, value []byte: la clave y el valor (IndexDel no usa value)
* @param id ID
* @return *command, error: ErrIndexNotFound, ErrIndexKind, ErrTooLarge
**/
func (s *Store) rawCommand(kind uint8, name string, key []byte, id ID, value []byte) (*command, error) {
	ix := s.indexes().get(name)
	if ix == nil {
		return nil, ErrIndexNotFound
	}
	if ix.def.Kind != IndexRaw {
		return nil, ErrIndexKind
	}
	if kind == KindIndexDel {
		value = nil
	}
	if rawSize(key, value) > MaxRawSize {
		return nil, ErrTooLarge
	}
	return &command{kind: kind, id: id, index: name, key: rawKey(key), value: bytes.Clone(value)}, nil
}

// rawChange es una op de IndexRaw ya planeada: los cambios exactos en el árbol (lo que viaja en el .wal).
type rawChange struct {
	ix      *index
	changes []ixOp
}

// rawSlot es una entrada (o una clave, en un único) de un IndexRaw dentro de un lote.
type rawSlot struct {
	ix *index
	k  string
}

// rawUndo es cómo estaba un rawSlot antes de una op de un grupo.
type rawUndo struct {
	owner bool // en owner (si no, en cur)
	slot  rawSlot
	entry []byte
	id    ID
	had   bool
}

// rawLot es lo que el líder lleva de los IndexRaw de un store durante un lote: cómo quedan las entradas y los dueños
// tras las ops ya planeadas (todavía no están en el árbol).
type rawLot struct {
	cur    map[rawSlot][]byte // (índice, clave escapada + id) → la entrada entera; nil = no está
	owner  map[rawSlot]ID     // único: (índice, clave escapada) → su dueño; noHolder = libre
	saving bool
	undo   []rawUndo
}

// newRawLot crea lo del lote.
func newRawLot() *rawLot {
	return &rawLot{cur: map[rawSlot][]byte{}, owner: map[rawSlot]ID{}}
}

// save empieza un grupo: desde aquí se anota cómo deshacer.
func (rl *rawLot) save() {
	rl.saving, rl.undo = true, rl.undo[:0]
}

// restore deshace lo que anotó el grupo, del último al primero.
func (rl *rawLot) restore() {
	for k := len(rl.undo) - 1; k >= 0; k-- {
		u := rl.undo[k]
		switch {
		case u.owner && u.had:
			rl.owner[u.slot] = u.id
		case u.owner:
			delete(rl.owner, u.slot)
		case u.had:
			rl.cur[u.slot] = u.entry
		default:
			delete(rl.cur, u.slot)
		}
	}
	rl.keep()
}

// keep cierra el grupo dejando lo que anotó.
func (rl *rawLot) keep() {
	rl.saving, rl.undo = false, rl.undo[:0]
}

// setCur anota la entrada vigente de un slot.
func (rl *rawLot) setCur(slot rawSlot, entry []byte) {
	if rl.saving {
		prev, had := rl.cur[slot]
		rl.undo = append(rl.undo, rawUndo{slot: slot, entry: prev, had: had})
	}
	rl.cur[slot] = entry
}

// setOwner anota el dueño de una clave de un único.
func (rl *rawLot) setOwner(slot rawSlot, id ID) {
	if rl.saving {
		prev, had := rl.owner[slot]
		rl.undo = append(rl.undo, rawUndo{owner: true, slot: slot, id: prev, had: had})
	}
	rl.owner[slot] = id
}

// first da la primera entrada del árbol (copia) en [lo, hi); nil si no hay.
func first(t btView, lo, hi []byte) ([]byte, error) {
	var out []byte
	err := t.scan(lo, hi, func(k []byte) bool {
		out = bytes.Clone(k)
		return false
	})
	return out, err
}

/**
* planRaw planea bajo writeMu una op de IndexRaw: calcula sus cambios en el árbol contra lo que ya tiene y lo que el lote
* ya planeó, y le da su Op (las ops de IndexRaw tienen Op, como los registros, aunque no van al .segment).
* @param cmd *command
* @param rl *rawLot
* @return entry, error: ErrIndexNotFound, ErrIndexKind, ErrIndexLost, ErrDuplicate
**/
func (s *Store) planRaw(cmd *command, rl *rawLot) (entry, error) {
	e := entry{cmd: cmd}
	ix := s.indexes().get(cmd.index)
	switch {
	case ix == nil:
		return e, ErrIndexNotFound
	case ix.def.Kind != IndexRaw:
		return e, ErrIndexKind
	case ix.lost.Load() && !ix.filling.Load():
		return e, ErrIndexLost
	}
	head := rawHead(cmd.key, cmd.id)
	slot := rawSlot{ix, string(head)}
	cur, known := rl.cur[slot]
	keySlot := rawSlot{ix, string(cmd.key)}
	if ix.def.Unique {
		owner, ok := rl.owner[keySlot]
		if !ok {
			found, err := first(ix.raw, cmd.key, successor(cmd.key))
			if err != nil {
				return e, err
			}
			owner = noHolder
			if found != nil {
				owner = ID(binary.BigEndian.Uint64(found[len(cmd.key):]))
			}
			if !known {
				cur, known = nil, true
				if owner == cmd.id {
					cur = found
				}
			}
		}
		if cmd.kind == KindIndexPut && owner != noHolder && owner != cmd.id {
			return e, ErrDuplicate
		}
	}
	if !known {
		var err error
		if cur, err = first(ix.raw, head, successor(head)); err != nil {
			return e, err
		}
	}
	rc := &rawChange{ix: ix}
	if cmd.kind == KindIndexPut {
		full := append(head, cmd.value...)
		if !bytes.Equal(cur, full) {
			if cur != nil {
				rc.changes = append(rc.changes, ixOp{cur, false})
			}
			rc.changes = append(rc.changes, ixOp{full, true})
		}
		rl.setCur(slot, full)
		if ix.def.Unique {
			rl.setOwner(keySlot, cmd.id)
		}
	} else if cur != nil {
		rc.changes = append(rc.changes, ixOp{cur, false})
		rl.setCur(slot, nil)
		if ix.def.Unique {
			rl.setOwner(keySlot, noHolder)
		}
		cmd.found = true
	}
	s.w.st.NextOp++
	e.rec = record{Op: s.w.st.NextOp, ID: cmd.id, Kind: cmd.kind}
	e.raw = rc
	return e, nil
}

// indexPut pone una entrada en un IndexRaw en un comando de una op.
func (s *Store) indexPut(name string, key []byte, id ID, value []byte) error {
	cmd, err := s.rawCommand(KindIndexPut, name, key, id, value)
	if err != nil {
		return err
	}
	return s.submit(cmd, false)
}

// indexDel quita una entrada de un IndexRaw en un comando de una op; dice si estaba.
func (s *Store) indexDel(name string, key []byte, id ID) (bool, error) {
	cmd, err := s.rawCommand(KindIndexDel, name, key, id, nil)
	if err != nil {
		return false, err
	}
	if err := s.submit(cmd, false); err != nil {
		return false, err
	}
	return cmd.found, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Lectura: dentro del seqlock, como Find
// ---------------------------------------------------------------------------------------------------------------

// readyRaw da un IndexRaw que responde consultas.
func (s *Store) readyRaw(name string) (*index, error) {
	ix, err := s.readyIndex(name)
	if err != nil {
		return nil, err
	}
	if ix.def.Kind != IndexRaw {
		return nil, ErrIndexKind
	}
	if ix.filling.Load() {
		return nil, ErrIndexBuilding
	}
	if ix.lost.Load() {
		return nil, ErrIndexLost
	}
	return ix, nil
}

/**
* scanRaw da las entradas de los rangos de q en orden (o al revés), hasta q.Limit, desde el cursor q.After.
* @param name string
* @param q RawQuery
* @return []RawEntry, []byte, error: el cursor de la página siguiente (nil = no hay más)
**/
func (s *Store) scanRaw(name string, q RawQuery) ([]RawEntry, []byte, error) {
	ix, err := s.readyRaw(name)
	if err != nil {
		return nil, nil, err
	}
	if q.Limit <= 0 || q.Limit > MaxCount {
		return nil, nil, ErrCount
	}
	var out []RawEntry
	var next []byte
	err = s.gate.stable(func() (err error) {
		out, next, err = rawScan(ix.raw, q, nil)
		return err
	})
	return out, next, err
}

/**
* rawScan da las entradas de los rangos de q de una versión del árbol, en orden (o al revés), hasta q.Limit, desde el
* cursor q.After, con lo propio de una Txn mezclado (own nil = solo el árbol).
* @param v btView: la versión actual o la de una foto
* @param q RawQuery
* @param own *ownRaw: las entradas que una Txn puso o quitó en este índice
* @return []RawEntry, []byte, error: el cursor de la página siguiente (nil = no hay más)
**/
func rawScan(v btView, q RawQuery, own *ownRaw) ([]RawEntry, []byte, error) {
	parts := spans(q.Ranges)
	if q.Reverse {
		slices.Reverse(parts)
	}
	out := []RawEntry{}
	var next, last []byte
	stop := false
	emit := func(k []byte) bool {
		if len(out) == q.Limit {
			next, stop = bytes.Clone(last), true
			return false
		}
		out = append(out, decodeRaw(k))
		last = append(last[:0], k...)
		return true
	}
	for _, sp := range parts {
		lo, hi := sp.lo, sp.hi
		if q.After != nil {
			if q.Reverse && (hi == nil || bytes.Compare(q.After, hi) < 0) {
				hi = q.After
			} else if !q.Reverse && (lo == nil || bytes.Compare(q.After, lo) >= 0) {
				lo = append(bytes.Clone(q.After), 0) // la menor entrada mayor que el cursor
			}
		}
		mine := own.within(lo, hi, q.Reverse)
		i := 0
		fn := func(k []byte) bool {
			for ; i < len(mine) && before(mine[i], k, q.Reverse); i++ {
				if !emit(mine[i]) {
					return false
				}
			}
			if own.hides(k) {
				return true
			}
			return emit(k)
		}
		var err error
		if q.Reverse {
			err = v.scanReverse(lo, hi, fn)
		} else {
			err = v.scan(lo, hi, fn)
		}
		if err != nil {
			return nil, nil, err
		}
		for ; !stop && i < len(mine); i++ {
			emit(mine[i])
		}
		if stop {
			break
		}
	}
	return out, next, nil
}

// before dice si la entrada a va antes que k en el orden del recorrido.
func before(a, k []byte, reverse bool) bool {
	if reverse {
		return bytes.Compare(a, k) > 0
	}
	return bytes.Compare(a, k) < 0
}

// rawGet da las entradas de una clave exacta, en orden de id.
func (s *Store) rawGet(name string, key []byte, limit int) ([]RawEntry, error) {
	out, _, err := s.scanRaw(name, RawQuery{Ranges: []RawRange{{From: key, To: append(bytes.Clone(key), 0)}}, Limit: limit})
	return out, err
}

// rawValue da el valor de la entrada (clave, id) y si está.
func (s *Store) rawValue(name string, key []byte, id ID) ([]byte, bool, error) {
	ix, err := s.readyRaw(name)
	if err != nil {
		return nil, false, err
	}
	head := rawHead(rawKey(key), id)
	var k []byte
	err = s.gate.stable(func() (err error) {
		k, err = first(ix.raw, head, successor(head))
		return err
	})
	if err != nil || k == nil {
		return nil, false, err
	}
	return decodeRaw(k).Value, true, nil
}

// rawOwner da el id de la primera entrada de una clave (en un único, su dueño).
func (s *Store) rawOwner(name string, key []byte) (ID, bool, error) {
	ix, err := s.readyRaw(name)
	if err != nil {
		return 0, false, err
	}
	esc := rawKey(key)
	var k []byte
	err = s.gate.stable(func() (err error) {
		k, err = first(ix.raw, esc, successor(esc))
		return err
	})
	if err != nil || k == nil {
		return 0, false, err
	}
	return ID(binary.BigEndian.Uint64(k[len(esc):])), true, nil
}

// rawCount cuenta las entradas de los rangos (sin rangos, todas: sin recorrer).
func (s *Store) rawCount(name string, ranges []RawRange) (int, error) {
	ix, err := s.readyRaw(name)
	if err != nil {
		return 0, err
	}
	if len(ranges) == 0 {
		return int(ix.raw.total()), nil
	}
	parts := spans(ranges)
	var n int
	err = s.gate.stable(func() error {
		n = 0
		for _, sp := range parts {
			if err := ix.raw.scan(sp.lo, sp.hi, func([]byte) bool { n++; return true }); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

// ---------------------------------------------------------------------------------------------------------------
// .wal: la cola «JRAW» y rehacerla
// ---------------------------------------------------------------------------------------------------------------

// rawRec es una op de IndexRaw leída de un .wal.
type rawRec struct {
	op      uint64
	row     uint16 // la fila de su store en un .wal del motor (0 en el de un store)
	name    string
	changes []ixOp
}

/**
* encodeRaws arma la cola de ops de IndexRaw de un .wal: «JRAW» (4), CRC-32C de lo que sigue (4), Count (4), Length (4)
* y por op: Op (8), Row (2), largo del nombre (1), el nombre, Changes (2) y por cambio: Add (1), largo (2) y la entrada.
* @param raws []entry
* @param row func(*Store) uint16: la fila del store de cada op (nil = 0)
* @return []byte: nil sin ops
**/
func encodeRaws(raws []entry, row func(*Store) uint16) []byte {
	if len(raws) == 0 {
		return nil
	}
	b := make([]byte, rawTrailer, rawTrailer+64*len(raws))
	for _, e := range raws {
		b = binary.BigEndian.AppendUint64(b, e.rec.Op)
		r := uint16(0)
		if row != nil {
			r = row(e.cmd.s)
		}
		b = binary.BigEndian.AppendUint16(b, r)
		b = append(b, byte(len(e.cmd.index)))
		b = append(b, e.cmd.index...)
		b = binary.BigEndian.AppendUint16(b, uint16(len(e.raw.changes)))
		for _, c := range e.raw.changes {
			add := byte(0)
			if c.add {
				add = 1
			}
			b = append(b, add)
			b = binary.BigEndian.AppendUint16(b, uint16(len(c.key)))
			b = append(b, c.key...)
		}
	}
	copy(b, rawMagic)
	binary.BigEndian.PutUint32(b[8:], uint32(len(raws)))
	binary.BigEndian.PutUint32(b[12:], uint32(len(b)))
	binary.BigEndian.PutUint32(b[4:], checksum(b[8:]))
	return b
}

// skipOld da dónde termina la cola «JOLD» de un .wal que empieza en at (at si no hay).
func skipOld(buf []byte, at int64, count int) int64 {
	if at+4 <= int64(len(buf)) && string(buf[at:at+4]) == "JOLD" {
		return at + walTrailer + int64(EntrySize*count)
	}
	return at
}

/**
* readRaws lee la cola «JRAW» de un .wal desde at.
* @param buf []byte
* @param at int64
* @param count int: las ops que dice el encabezado del .wal
* @return []rawRec, bool: false si falta o está rota (el lote nunca se confirmó: no se rehace nada de él)
**/
func readRaws(buf []byte, at int64, count int) ([]rawRec, bool) {
	if at < 0 || at+rawTrailer > int64(len(buf)) || string(buf[at:at+4]) != rawMagic {
		return nil, false
	}
	end := at + int64(binary.BigEndian.Uint32(buf[at+12:]))
	if end < at+rawTrailer || end > int64(len(buf)) || binary.BigEndian.Uint32(buf[at+4:]) != checksum(buf[at+8:end]) ||
		int(binary.BigEndian.Uint32(buf[at+8:])) != count {
		return nil, false
	}
	b := buf[at+rawTrailer : end]
	out := make([]rawRec, 0, count)
	for range count {
		if len(b) < 11 {
			return nil, false
		}
		r := rawRec{op: binary.BigEndian.Uint64(b), row: binary.BigEndian.Uint16(b[8:])}
		n := int(b[10])
		if len(b) < 11+n+2 {
			return nil, false
		}
		r.name = string(b[11 : 11+n])
		changes := int(binary.BigEndian.Uint16(b[11+n:]))
		b = b[11+n+2:]
		for range changes {
			if len(b) < 3 {
				return nil, false
			}
			k := int(binary.BigEndian.Uint16(b[1:]))
			if len(b) < 3+k {
				return nil, false
			}
			r.changes = append(r.changes, ixOp{bytes.Clone(b[3 : 3+k]), b[0] == 1})
			b = b[3+k:]
		}
		out = append(out, r)
	}
	return out, true
}

// replayRaws rehace en cada IndexRaw sano las ops de un tramo con Op mayor que su Applied: los cambios exactos que el
// líder escribió (agregar lo que ya está o quitar lo que no está no cambia nada).
func (s *Store) replayRaws(raws []rawRec) error {
	for _, r := range raws {
		s.w.st.NextOp = max(s.w.st.NextOp, r.op)
	}
	for _, ix := range s.indexes().list {
		if ix.def.Kind != IndexRaw || ix.broken {
			continue
		}
		applied, last := ix.m.appliedOp(), uint64(0)
		for _, r := range raws {
			if r.name != ix.def.Name || r.op <= applied {
				continue
			}
			last = max(last, r.op)
			for _, c := range r.changes {
				if c.add {
					ix.m.add(c.key)
				} else {
					ix.m.remove(c.key)
				}
			}
		}
		if last != 0 {
			if err := ix.m.commit(last); err != nil {
				return err
			}
		}
	}
	return nil
}

// lastOp da el Op mayor de un tramo (registros y ops de IndexRaw).
func lastOp(chunk, raws []entry) uint64 {
	var last uint64
	if n := len(chunk); n > 0 {
		last = chunk[n-1].rec.Op
	}
	if n := len(raws); n > 0 {
		last = max(last, raws[n-1].rec.Op)
	}
	return last
}

// firstOp da el Op menor de un tramo (registros y ops de IndexRaw).
func firstOp(chunk, raws []entry) uint64 {
	switch {
	case len(chunk) == 0:
		return raws[0].rec.Op
	case len(raws) == 0:
		return chunk[0].rec.Op
	}
	return min(chunk[0].rec.Op, raws[0].rec.Op)
}
