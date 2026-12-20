package jstore

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
)

/**
* writer es el líder de escritura: la cola de comandos, el turno de escritura (mu), el contador de Op, el seqlock y el
* fsync diferido. Un Store abierto con Open tiene el suyo (st es el State del Store y los .wal van en su carpeta); los
* stores de un Engine comparten el del motor (st es el del motor, un solo Op para todos y un .wal por lote en la
* carpeta del motor).
**/
type writer struct {
	mu      sync.Mutex // el turno de escritura (writeMu): el líder del lote, Compact, CreateIndex, Retain, Close
	qmu     sync.Mutex // protege pending y leading
	pending []*command
	leading bool

	st        *State        // NextOp, LimitOp y Batch (bajo mu): los del Store solo o los del motor
	gate      gate          // seqlock: ninguna lectura de varios registros ve un comando de varios a medias
	failed    error         // primer error de escritura (bajo mu): ya no se escribe hasta reabrir
	wals      []uint64      // lotes cuyos .wal esperan el fsync diferido: a lo más syncEvery
	dirty     []*Store      // stores escritos desde el último settle
	published atomic.Uint64 // el último Op publicado: ReadOps del motor no pasa de aquí
	snaps     snapRegistry  // las fotos abiertas y los Ref que el líder guarda para ellas (snap.go)

	// Escrituras diferidas (deferred.go), bajo mu salvo dlog, durable y syncErr:
	lazy    bool                     // el lote en curso es solo de comandos diferidos: sus tramos no esperan el fsync
	dlog    atomic.Pointer[deferLog] // el .wal abierto de los tramos diferidos: lo cambia el líder; lo cierra con fmu
	dlogEnd int64                    // dónde termina
	dframes int                      // cuántos marcos tiene
	flips   []flip                   // los Status que marcan Delete diferidos: se escriben cuando su tramo es durable
	durable atomic.Uint64            // el último Op durable: todo lo publicado hasta aquí tiene su .wal asegurado
	fmu     sync.Mutex               // el fsync del .wal diferido y su cierre (orden: mu → fmu); lo toman las esperas
	syncErr atomic.Pointer[error]    // el error de un fsync de una espera: ya no se escribe hasta reabrir

	solo   *Store  // el Store solo; nil en un motor
	engine *Engine // el motor; nil en un Store solo
}

// submit pone el comando en el lote; si no hay líder, quien llega lo es. Responde cuando su Ref está escrito y su
// .wal es durable (uno diferido: escrito, sin esperar el fsync).
func (w *writer) submit(cmd *command) error {
	cmd.done = make(chan struct{})
	cmd.promote = make(chan struct{}, 1)
	w.qmu.Lock()
	w.pending = append(w.pending, cmd)
	lead := !w.leading
	w.leading = true
	w.qmu.Unlock()
	if lead {
		w.lead()
	}
	for {
		select {
		case <-cmd.done:
			return cmd.err
		case <-cmd.promote:
			w.lead()
		}
	}
}

// lead escribe un lote con los comandos que esperan y pasa el turno al primero de los que llegaron
// durante el lote; así ningún llamador queda escribiendo lotes ajenos mientras sigan llegando comandos.
func (w *writer) lead() {
	w.qmu.Lock()
	batch := w.pending
	w.pending = nil
	w.qmu.Unlock()
	if len(batch) > 0 {
		w.mu.Lock()
		w.apply(batch)
		w.mu.Unlock()
		for _, cmd := range batch {
			close(cmd.done)
		}
	}
	w.qmu.Lock()
	if len(w.pending) == 0 {
		w.leading = false
	} else {
		w.pending[0].promote <- struct{}{}
	}
	w.qmu.Unlock()
}

// lotStore es lo que el líder lleva de un store durante un lote: lo que el lote ya escribió de cada id, los índices y
// los IndexRaw.
type lotStore struct {
	touched map[ID]entry
	bx      *batchIndex
	raw     *rawLot
}

// save empieza un grupo en el store: los índices y los IndexRaw anotan cómo deshacer.
func (ls *lotStore) save() {
	ls.bx.save()
	ls.raw.save()
}

// restore deshace lo que el grupo anotó en el store.
func (ls *lotStore) restore() {
	ls.bx.restore()
	ls.raw.restore()
}

// keep cierra el grupo en el store dejando lo anotado.
func (ls *lotStore) keep() {
	ls.bx.keep()
	ls.raw.keep()
}

// lot son los stores del lote.
type lot map[*Store]*lotStore

// of da lo del lote de un store, creándolo la primera vez.
func (l lot) of(s *Store) *lotStore {
	ls, ok := l[s]
	if !ok {
		ls = &lotStore{touched: map[ID]entry{}, bx: s.newBatchIndex(), raw: newRawLot()}
		l[s] = ls
	}
	return ls
}

// chunk es un tramo del lote: un .wal. Por store, su parte (en orden de Op) y dónde empieza en sus archivos.
type chunk struct {
	entries  []entry // los registros, en orden de Op
	raws     []entry // las ops de IndexRaw, en orden de Op
	stores   []*Store
	parts    map[*Store][]entry
	rawParts map[*Store][]entry
	at       map[*Store]position
}

// newChunk crea un tramo vacío.
func newChunk() *chunk {
	return &chunk{parts: map[*Store][]entry{}, rawParts: map[*Store][]entry{}, at: map[*Store]position{}}
}

// empty dice si el tramo no tiene nada que escribir.
func (ch *chunk) empty() bool {
	return len(ch.entries)+len(ch.raws) == 0
}

// add ubica un registro en su store y lo agrega al tramo (una op de IndexRaw va aparte, sin lugar en los archivos de
// datos); la primera vez que aparece un store anota dónde empieza.
func (ch *chunk) add(e *entry) {
	s := e.cmd.s
	if _, ok := ch.at[s]; !ok {
		ch.at[s] = s.chunkStart()
		ch.stores = append(ch.stores, s)
	}
	if e.raw != nil {
		ch.raws = append(ch.raws, *e)
		ch.rawParts[s] = append(ch.rawParts[s], *e)
		return
	}
	s.place(e)
	ch.entries = append(ch.entries, *e)
	ch.parts[s] = append(ch.parts[s], *e)
}

// apply resuelve el lote en orden de Op y lo escribe en tramos: en cada store un tramo cabe en su .segment, y cada
// tramo va en un .wal. Un comando nunca se parte entre dos tramos: si no cabe en el .segment en curso de uno de sus
// stores, el tramo se escribe y ese store abre un .segment nuevo.
func (w *writer) apply(batch []*command) {
	w.lazy = lazyLot(batch)
	defer func() { w.lazy = false }()
	if err := w.checkSync(); err != nil {
		w.fail(batch, err)
		return
	}
	if err := w.applyFlips(); err != nil {
		w.fail(batch, err)
		return
	}
	lt := lot{}
	ch := newChunk()
	for _, cmd := range batch {
		if err := cmd.s.writable(); err != nil {
			cmd.err = err
			continue
		}
		entries, err := w.planCommand(cmd, lt)
		if err != nil {
			cmd.err = err
			continue
		}
		if n := len(entries); n > 0 {
			cmd.ops = Ops{First: entries[0].rec.Op, Last: entries[n-1].rec.Op}
		}
		if full := overflow(entries); len(full) > 0 {
			if err := w.flush(ch); err != nil {
				w.fail(batch, err)
				return
			}
			for _, s := range full {
				s.st.Segment, s.st.SegmentEnd = s.st.Segment+1, 0
			}
			ch = newChunk()
		}
		for i := range entries {
			ch.add(&entries[i])
			if entries[i].raw == nil {
				lt.of(entries[i].cmd.s).touched[entries[i].rec.ID] = entries[i]
			}
		}
	}
	if err := w.flush(ch); err != nil {
		w.fail(batch, err)
	}
}

// overflow da los stores en los que los registros de un comando no caben en el .segment en curso (Delete va al
// .recycle y no cuenta).
func overflow(entries []entry) []*Store {
	need := map[*Store]int64{}
	order := []*Store{}
	for _, e := range entries {
		s := e.cmd.s
		if e.raw != nil {
			continue
		}
		if _, ok := need[s]; !ok {
			order = append(order, s)
		}
		if e.rec.Kind != KindDelete {
			need[s] += size(e.data)
		}
	}
	out := []*Store{}
	for _, s := range order {
		if n := need[s]; n > 0 && s.st.SegmentEnd > 0 && s.st.SegmentEnd+n > s.segSize {
			out = append(out, s)
		}
	}
	return out
}

// planCommand planea un comando: uno de Insert, Update o Delete, o todos los de un InsertMany o un Batch.
func (w *writer) planCommand(cmd *command, lt lot) ([]entry, error) {
	if cmd.group == nil {
		e, err := cmd.s.planPart(cmd, lt.of(cmd.s))
		if err != nil {
			return nil, err
		}
		return []entry{e}, nil
	}
	for _, c := range cmd.checks { // lo que leyó una Txn: antes de dar ningún Op
		if err := c.s.checkSince(c, cmd.maxOp, lt.of(c.s).touched); err != nil {
			return nil, err
		}
	}
	return w.planGroup(cmd.group, lt)
}

/**
* planGroup planea los comandos de un InsertMany o un Batch (de un store o de varios: Engine.Batch), todos o ninguno:
* los planea en orden (cada uno ve los valores únicos y las claves crudas que tomaron o soltaron los anteriores) y, si
* uno falla, devuelve el NextOp y lo anotado en el lote de cada store como estaban, sin dejar ningún Op dado. Marca los
* registros: flagMore en todos menos el último y, si el comando cruza stores, flagCross y flagMoreHere (sigue en el
* mismo store).
* @param group []*command
* @param lt lot
* @return []entry, error: *OpError con la posición del comando que falló
**/
func (w *writer) planGroup(group []*command, lt lot) ([]entry, error) {
	op := w.st.NextOp
	stores := storesOf(group)
	for _, s := range stores {
		lt.of(s).save()
	}
	out := make([]entry, 0, len(group))
	for i, part := range group {
		e, err := part.s.planPart(part, lt.of(part.s))
		if err != nil {
			w.st.NextOp = op
			for _, s := range stores {
				lt.of(s).restore()
			}
			return nil, &OpError{Index: i, Err: err}
		}
		out = append(out, e)
	}
	for _, s := range stores {
		lt.of(s).keep()
	}
	markGroup(out)
	return out, nil
}

// storesOf da los stores distintos de un grupo, en orden de aparición.
func storesOf(group []*command) []*Store {
	seen := map[*Store]bool{}
	out := []*Store{}
	for _, part := range group {
		if !seen[part.s] {
			seen[part.s] = true
			out = append(out, part.s)
		}
	}
	return out
}

// markGroup pone los flags de los registros de un comando de varios: flagMore en todos menos el último registro y, si
// sus registros están en varios stores, flagCross en todos y flagMoreHere en los que tienen otro registro después en su
// mismo store. Las ops de IndexRaw no son registros (no llevan flags), pero cuentan para publicar el comando entero.
func markGroup(out []entry) {
	last := map[*Store]int{}
	lastRec := -1
	for i := range out {
		if out[i].raw == nil {
			last[out[i].cmd.s], lastRec = i, i
		}
	}
	cross := len(last) > 1
	for i := range out {
		out[i].grouped = len(out) > 1
		if out[i].raw != nil {
			continue
		}
		if i < lastRec {
			out[i].rec.Flags |= flagMore
		}
		if cross {
			out[i].rec.Flags |= flagCross
			if last[out[i].cmd.s] > i {
				out[i].rec.Flags |= flagMoreHere
			}
		}
	}
}

// fail deja el writer sin escrituras: lo que quede en disco lo rehace el próximo Open.
func (w *writer) fail(batch []*command, err error) {
	w.failed = fmt.Errorf("%w: %v", ErrFailed, err)
	for _, cmd := range batch {
		if cmd.err == nil {
			cmd.err = w.failed
		}
	}
}

// flush escribe un tramo: reserva ids y Op, su .wal con un fsync, en cada store sus .segment y .recycle, los Ref, los
// índices (también los IndexRaw) y, cada opsEvery Op, una entrada de su .ops.
func (w *writer) flush(ch *chunk) error {
	if ch.empty() {
		return nil
	}
	if err := w.reserve(ch); err != nil {
		return err
	}
	if w.lazy {
		if err := w.markTails(ch); err != nil { // antes de que nada suyo llegue a los archivos de datos
			return err
		}
	} else if err := w.syncDeferred(); err != nil { // lo durable es un prefijo: primero los diferidos anteriores
		return err
	}
	w.st.Batch++
	if err := w.writeWal(w.st.Batch, ch); err != nil {
		return err
	}
	for _, s := range ch.stores {
		if err := s.applyEntries(ch.parts[s]); err != nil {
			return err
		}
		if err := s.stageIndexes(ch.parts[s], ch.rawParts[s]); err != nil {
			return err
		}
	}
	if err := w.publish(ch); err != nil {
		return err
	}
	last := lastOp(ch.entries, ch.raws)
	for _, s := range ch.stores {
		s.published.Store(last)
		if part := ch.parts[s]; len(part) > 0 {
			if err := s.ops.note(part[0].rec.Op, ch.at[s]); err != nil {
				return err
			}
		}
		w.touch(s)
	}
	w.published.Store(last)
	if w.lazy {
		return w.rotate()
	}
	w.advance(last)
	w.wals = append(w.wals, w.st.Batch)
	if len(w.wals) < syncEvery {
		return nil
	}
	return w.settle()
}

// reserve guarda los topes de ids de cada store del tramo y el de Op: un fsync por bloque.
func (w *writer) reserve(ch *chunk) error {
	if w.engine == nil {
		return w.solo.reserve(w.solo.st.NextID.Load(), w.st.NextOp+1)
	}
	for _, s := range ch.stores {
		if err := s.reserveID(s.st.NextID.Load()); err != nil {
			return err
		}
	}
	return w.engine.reserveOp(w.st.NextOp + 1)
}

// writeWal escribe el .wal del tramo: el «JWL2» del Store solo en su carpeta o el «JEWL» del motor, con su fsync; en
// un lote diferido, un marco más en el .wal abierto, sin fsync.
func (w *writer) writeWal(batch uint64, ch *chunk) error {
	if w.lazy {
		return w.writeFrame(batch, ch)
	}
	f, err := os.OpenFile(w.walPath(batch), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	var buf memAt
	if _, err := w.writeWalAt(&buf, 0, batch, ch); err != nil {
		return err
	}
	if _, err := f.WriteAt(buf.b, 0); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return w.walDirSync()
}

// writeWalAt escribe el .wal del tramo en f desde base y da dónde termina.
func (w *writer) writeWalAt(f io.WriterAt, base int64, batch uint64, ch *chunk) (int64, error) {
	if w.engine != nil {
		return w.engine.writeWalAt(f, base, batch, ch)
	}
	s := ch.stores[0]
	at := ch.at[s]
	head := walHead{Batch: batch, FirstOp: firstOp(ch.entries, ch.raws), Count: uint32(len(ch.entries)),
		Segment: at.Segment, Offset: at.Offset, Recycle: at.Recycle, RecOffset: at.RecOffset, Raws: uint32(len(ch.raws))}
	return s.writeWalAt(f, base, head, ch.entries, ch.raws)
}

// walDirSync asegura la carpeta de los .wal: la del Store solo o la del motor.
func (w *writer) walDirSync() error {
	if w.engine != nil {
		return w.engine.walDir.Sync()
	}
	return w.solo.walDir.Sync()
}

/**
* publish hace visible un tramo ya escrito: en cada store sus Ref, su contador de activos y lo que dejó stageIndexes.
* Si el tramo tiene un comando de varios registros lo hace dentro de la ventana impar del seqlock (uno para todo el
* motor), así ReadMany, ReadFrom, Find, Range, Count y Engine.ReadMany no lo ven a medias en ningún store. Lo hace bajo
* el candado de las fotos: una foto ve el tramo entero o nada, y si hay alguna abierta, antes de pisar cada Ref lo
* guarda para ella (snapRegistry.note).
* @param ch *chunk
* @return error
**/
func (w *writer) publish(ch *chunk) error {
	w.snaps.mu.Lock()
	defer w.snaps.mu.Unlock()
	if grouped(ch.entries) || grouped(ch.raws) {
		w.gate.open()
		defer w.gate.close()
	}
	w.snaps.at = lastOp(ch.entries, ch.raws)
	for _, s := range ch.stores {
		part := ch.parts[s]
		if err := w.snaps.note(s, part); err != nil {
			return err
		}
		if err := s.writeRefs(part); err != nil {
			return err
		}
		s.active.Add(activeDelta(part))
		if err := s.exposeIndexes(); err != nil {
			return err
		}
	}
	return nil
}

// touch anota un store escrito para el próximo settle.
func (w *writer) touch(s *Store) {
	if !s.unsynced {
		s.unsynced = true
		w.dirty = append(w.dirty, s)
	}
}

// settle hace el fsync de lo escrito en cada store (.segment, .recycle, .ref, .ops e índices) y después borra los .wal
// que lo cubrían. Un Store solo se asegura siempre entero. Antes asegura los tramos diferidos y, en cada store con
// escrituras diferidas, mueve su Tail al final: lo de antes ya es durable sin su .wal.
func (w *writer) settle() error {
	if err := w.syncDeferred(); err != nil {
		return err
	}
	if w.solo != nil {
		w.touch(w.solo)
	}
	for _, s := range w.dirty {
		if err := s.syncFiles(); err != nil {
			return err
		}
		s.unsynced = false
		if err := s.saveTail(); err != nil {
			return err
		}
	}
	w.dirty = w.dirty[:0]
	for _, b := range w.wals {
		if err := os.Remove(w.walPath(b)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	w.wals = w.wals[:0]
	return nil
}

// walPath es el .wal de un lote.
func (w *writer) walPath(batch uint64) string {
	if w.engine != nil {
		return w.engine.walPath(batch)
	}
	return w.solo.paths.wal(batch)
}
