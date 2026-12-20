package jstore

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
)

// Escrituras diferidas: el comando se publica (lo ven las lecturas) y responde sin esperar el fsync de su .wal; su Op
// queda pendiente de durabilidad hasta un WaitDurable, una escritura normal, el settle o Close.
//
// Los tramos diferidos van uno tras otro en un mismo .wal, en marcos «JDEF», sin fsync; asegurarlos es un fsync de ese
// archivo para todos. Una espera (WaitDurable, WaitOp) hace ese fsync fuera del turno de escritura (group commit): el
// líder sigue escribiendo marcos en el mismo .wal mientras tanto, el fsync cubre los marcos escritos cuando empezó, y
// quienes llegan durante uno esperan el candado del fsync (fmu) y casi siempre salen sin otro. El .wal no se cierra
// por una espera: solo al rotar (deferEvery marcos o deferBytes), ante una escritura normal, en el settle y en Close;
// la carpeta se asegura una vez por .wal, en su primer fsync. Al abrir, los .wal se rehacen en orden de lote hasta el
// primer tramo roto o que falta: lo durable es un prefijo en orden de Op y un tramo entra entero o no entra. Como los Ref y los datos de un tramo
// diferido llegan a sus archivos antes de su fsync, un corte de luz puede dejar en ellos parte de un tramo perdido:
// el Tail del .state dice desde dónde, y al abrir se corta todo lo que pase de ahí y no rehizo ningún .wal (cutTail).

const (
	// frameHeader es lo que mide el encabezado de un marco: «JDEF» (4), Length (4) y CRC-32C de Length (4).
	frameHeader = 12
	// deferEvery es cada cuántos tramos diferidos se asegura su .wal aunque nadie lo pida.
	deferEvery = 1024
	// deferBytes es a partir de qué tamaño se asegura el .wal de los tramos diferidos aunque nadie lo pida.
	deferBytes = 64 << 20
)

// flip es un Status por marcar: el del registro que eliminó un Delete diferido, con el Op del Delete.
type flip struct {
	s   *Store
	ref Ref
	op  uint64
}

/**
* deferLog es el .wal abierto de los tramos diferidos. El líder le agrega cada marco en un pwrite (queda en el caché del
* sistema: sobrevive a la muerte del proceso) y después sube written; una espera lo asegura con fmu tomado, sin el
* turno de escritura, y el fsync cubre todo marco con Op <= el written que leyó antes de empezar.
**/
type deferLog struct {
	f       *os.File
	written atomic.Uint64 // el último Op con su marco en el archivo

	// bajo fmu:
	synced uint64 // el último Op con su marco asegurado
	dirOk  bool   // su entrada en la carpeta ya se aseguró
}

// lazyLot dice si un lote es solo de comandos diferidos: sus tramos no esperan el fsync.
func lazyLot(batch []*command) bool {
	for _, cmd := range batch {
		if !cmd.deferred {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------------------------------------------
// El líder (bajo writeMu)
// ---------------------------------------------------------------------------------------------------------------

/**
* writeFrame agrega el .wal de un tramo diferido como un marco al final del .wal abierto, sin fsync; si no hay uno,
* lo crea con el número del lote.
* @param batch uint64
* @param ch *chunk
* @return error
**/
func (w *writer) writeFrame(batch uint64, ch *chunk) error {
	d := w.dlog.Load()
	if d == nil {
		f, err := os.OpenFile(w.walPath(batch), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		d = &deferLog{f: f}
		w.dlog.Store(d)
		w.dlogEnd, w.dframes = 0, 0
		w.wals = append(w.wals, batch)
	}
	buf := memAt{base: w.dlogEnd}
	end, err := w.writeWalAt(&buf, w.dlogEnd+frameHeader, batch, ch)
	if err != nil {
		return err
	}
	var hdr [frameHeader]byte
	copy(hdr[0:4], "JDEF")
	binary.BigEndian.PutUint32(hdr[4:], uint32(end-w.dlogEnd-frameHeader))
	binary.BigEndian.PutUint32(hdr[8:], checksum(hdr[4:8]))
	buf.WriteAt(hdr[:], w.dlogEnd)
	if _, err := d.f.WriteAt(buf.b, w.dlogEnd); err != nil {
		return err
	}
	d.written.Store(lastOp(ch.entries, ch.raws))
	w.dlogEnd = end
	w.dframes++
	return nil
}

// rotate asegura el .wal de los tramos diferidos si ya tiene deferEvery marcos o deferBytes, y hace el settle cada
// syncEvery .wal.
func (w *writer) rotate() error {
	if w.dlog.Load() != nil && (w.dframes >= deferEvery || w.dlogEnd >= deferBytes) {
		if err := w.syncDeferred(); err != nil {
			return err
		}
	}
	if len(w.wals) < syncEvery {
		return nil
	}
	return w.settle()
}

/**
* syncDeferred asegura los tramos diferidos y cierra su .wal (bajo el turno de escritura, con fmu: espera a una espera
* que esté en su fsync): un fsync del .wal abierto (y de su carpeta si aún no), salvo que una espera ya haya asegurado
* todo lo publicado; después marca los Status de sus Delete. Todo lo publicado queda durable.
* @return error
**/
func (w *writer) syncDeferred() error {
	d := w.dlog.Load()
	if d == nil {
		return nil
	}
	w.fmu.Lock()
	defer w.fmu.Unlock()
	if err := w.syncLog(d); err != nil {
		return err
	}
	w.advance(w.published.Load()) // bajo el turno: todo lo publicado tiene su marco en d o ya era durable
	d.f.Close()
	w.dlog.Store(nil)
	return w.applyFlips()
}

/**
* syncLog asegura el .wal diferido d (con fmu): su carpeta la primera vez y el fsync si hay marcos sin asegurar;
* después sube DurableOp hasta lo asegurado que ya está publicado.
* @param d *deferLog
* @return error
**/
func (w *writer) syncLog(d *deferLog) error {
	written := d.written.Load()
	if !d.dirOk {
		if err := w.walDirSync(); err != nil {
			return err
		}
		d.dirOk = true
	}
	if d.synced < written {
		if err := d.f.Sync(); err != nil {
			return err
		}
		d.synced = written
	}
	w.advance(min(d.synced, w.published.Load()))
	return nil
}

// advance sube DurableOp a op si es mayor (lo suben el líder y las esperas).
func (w *writer) advance(op uint64) {
	for {
		cur := w.durable.Load()
		if cur >= op || w.durable.CompareAndSwap(cur, op) {
			return
		}
	}
}

// applyFlips marca (bajo el turno de escritura) los Status de los Delete diferidos que ya son durables.
func (w *writer) applyFlips() error {
	durable := w.durable.Load()
	n := 0
	for _, f := range w.flips {
		if f.op > durable {
			break
		}
		if err := f.s.markDeleted(f.ref); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		n++
	}
	if n > 0 {
		w.flips = append(w.flips[:0], w.flips[n:]...)
	}
	return nil
}

// checkSync pasa al writer (bajo el turno de escritura) el error del fsync de una espera.
func (w *writer) checkSync() error {
	if p := w.syncErr.Load(); p != nil {
		return *p
	}
	return nil
}

// markTails anota en el .state de cada store del tramo que aún no lo tiene dónde empiezan sus escrituras diferidas,
// antes de que lleguen a sus archivos de datos: un fsync por store hasta el próximo settle.
func (w *writer) markTails(ch *chunk) error {
	for _, s := range ch.stores {
		if s.tailSet {
			continue
		}
		s.tailSet, s.tail = true, ch.at[s]
		if err := s.saveState(); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Tail en el .state
// ---------------------------------------------------------------------------------------------------------------

// saveState escribe el .state con los topes vigentes (los del State o, si son menores, los del .state: Doctor).
func (s *Store) saveState() error {
	return s.writeState(max(s.st.LimitID, s.state.last.LimitID), max(s.w.st.LimitOp, s.state.last.LimitOp))
}

// saveTail mueve el Tail al final de los archivos en curso: lo de antes ya es durable (asegurado, sin .wal que lo
// rehaga). Sin escrituras diferidas no hace nada.
func (s *Store) saveTail() error {
	if !s.tailSet || s.tail == s.chunkStart() {
		return nil
	}
	s.tail = s.chunkStart()
	return s.saveState()
}

// clearTail quita el Tail al terminar de abrir (lo cortado está cortado y los índices reparados).
func (s *Store) clearTail() error {
	if !s.tailSet {
		return nil
	}
	s.tailSet = false
	return s.saveState()
}

// later da, por separado en el .segment y en el .recycle, la posición más adelantada de a y b.
func later(a, b position) position {
	if b.Segment > a.Segment || b.Segment == a.Segment && b.Offset > a.Offset {
		a.Segment, a.Offset = b.Segment, b.Offset
	}
	if b.Recycle > a.Recycle || b.Recycle == a.Recycle && b.RecOffset > a.RecOffset {
		a.Recycle, a.RecOffset = b.Recycle, b.RecOffset
	}
	return a
}

// beyond dice si un Ref apunta a cut o después: a lo que no es durable.
func beyond(ref Ref, cut position) bool {
	switch ref.File {
	case FileSegment:
		return ref.Segment > cut.Segment || ref.Segment == cut.Segment && int64(ref.Offset) >= cut.Offset
	case FileRecycle:
		return ref.Segment > cut.Recycle || ref.Segment == cut.Recycle && int64(ref.Offset) >= cut.RecOffset
	}
	return false
}

/**
* cutTail deshace al abrir lo que un corte dejó de escrituras diferidas que nunca fueron durables: todo lo que pasa del
* Tail y de lo que rehicieron los .wal. Los Ref que apuntan ahí vuelven a la versión anterior del id (la de Op mayor
* que queda en los datos; si no hay, hueco), los archivos de datos se cortan ahí, el .ops se borra (lo reconstruye
* openOps) y los bitmap quedan para reconstruir (sus bits se escriben en su lugar). Los índices ordenados y los
* IndexRaw no lo necesitan: escriben copia sobre escritura y su raíz durable no pasa de lo asegurado.
* @return error
**/
func (s *Store) cutTail() error {
	if !s.tailSet {
		return nil
	}
	for _, ix := range s.indexes().list {
		if ix.def.Kind == IndexBitmap {
			ix.broken = true
		}
	}
	cut := later(s.tail, s.replayEnd)
	bad, err := s.refsBeyond(cut)
	if err != nil {
		return err
	}
	cutted, err := s.truncateBeyond(cut)
	if err != nil {
		return err
	}
	if len(bad) == 0 && !cutted {
		return nil
	}
	if err := s.restoreRefs(bad); err != nil {
		return err
	}
	if err := os.Remove(s.paths.ops()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := s.refreshCurrent(); err != nil {
		return err
	}
	s.w.touch(s)
	return syncDir(s.paths.dir(dataDir))
}

// refsBeyond da los ids cuyo Ref apunta a cut o después (recorre el .ref hasta NextID).
func (s *Store) refsBeyond(cut position) ([]ID, error) {
	const step = 64 * PerPage
	out := []ID{}
	end := ID(s.st.NextID.Load())
	for id := ID(0); id < end; id += step {
		refs, err := s.refs.get(id, int(min(step, end-id)))
		if err != nil {
			return nil, err
		}
		for i, ref := range refs {
			if beyond(ref, cut) {
				out = append(out, id+ID(i))
			}
		}
	}
	return out, nil
}

// truncateBeyond corta los .segment y .recycle en cut y borra los que siguen; dice si cambió algo.
func (s *Store) truncateBeyond(cut position) (bool, error) {
	changed := false
	for _, kind := range []uint8{FileSegment, FileRecycle} {
		ext, path, at, off := extSegment, s.paths.segment, cut.Segment, cut.Offset
		if kind == FileRecycle {
			ext, path, at, off = extRecycle, s.paths.recycle, cut.Recycle, cut.RecOffset
		}
		nums, err := s.paths.numbers(dataDir, ext)
		if err != nil {
			return false, err
		}
		for _, n := range nums {
			p := path(uint32(n))
			switch {
			case n > uint64(at):
				s.forget(p)
				if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
					return false, err
				}
				changed = true
			case n == uint64(at):
				info, err := os.Stat(p)
				if err != nil {
					return false, err
				}
				if info.Size() > off {
					if err := os.Truncate(p, off); err != nil {
						return false, err
					}
					changed = true
				}
			}
		}
	}
	return changed, nil
}

// restoreRefs vuelve los Ref de ids a la versión de Op mayor que queda en los datos (hueco si no queda ninguna) y
// asegura el .ref.
func (s *Store) restoreRefs(ids []ID) error {
	if len(ids) == 0 {
		return nil
	}
	type found struct {
		op  uint64
		ref Ref
	}
	best := make(map[ID]*found, len(ids))
	for _, id := range ids {
		best[id] = &found{}
	}
	for _, kind := range []uint8{FileSegment, FileRecycle} {
		ext := extSegment
		if kind == FileRecycle {
			ext = extRecycle
		}
		nums, err := s.paths.numbers(dataDir, ext)
		if err != nil {
			return err
		}
		for _, n := range nums {
			err := s.scanFile(kind, uint32(n), func(rec record, ref Ref) error {
				if b := best[rec.ID]; b != nil && rec.Op+1 > b.op {
					b.op, b.ref = rec.Op+1, ref
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	for _, id := range ids {
		if err := s.refs.put(id, best[id].ref); err != nil {
			return err
		}
	}
	return s.refs.f.Sync()
}

// ---------------------------------------------------------------------------------------------------------------
// Rehacer los .wal: un prefijo
// ---------------------------------------------------------------------------------------------------------------

/**
* replayWals rehace los .wal en orden de lote, de un tramo o de varios en marcos «JDEF», hasta el primer tramo roto o
* el primer lote que falta: lo que sigue nunca fue durable (un fsync de un .wal llega después de los anteriores).
* @param nums []uint64: los números de los .wal, en orden
* @param path func(uint64) string: la ruta de cada uno
* @param chunk func([]byte) (uint64, bool, error): rehace un tramo; da su lote y false si está roto
* @return uint64, error: el último lote rehecho
**/
func replayWals(nums []uint64, path func(uint64) string, chunk func([]byte) (uint64, bool, error)) (uint64, error) {
	var last uint64
	for i, n := range nums {
		if i > 0 && n != last+1 {
			return last, nil // falta un lote: lo de después no se aplica
		}
		buf, err := os.ReadFile(path(n))
		if err != nil {
			return last, err
		}
		if len(buf) < 4 || string(buf[0:4]) != "JDEF" {
			if _, ok, err := chunk(buf); err != nil || !ok {
				return last, err
			}
			last = n
			continue
		}
		for at, want := 0, n; at < len(buf); want = last + 1 {
			inner, next, ok := frameAt(buf, at)
			if !ok {
				return last, nil
			}
			b, ok, err := chunk(inner)
			if err != nil || !ok || b != want {
				return last, err
			}
			last, at = b, next
		}
		if last < n { // un .wal de marcos sin ninguno entero
			return last, nil
		}
	}
	return last, nil
}

// frameAt da el tramo del marco que empieza en at y dónde empieza el siguiente; false si está roto o incompleto.
func frameAt(buf []byte, at int) ([]byte, int, bool) {
	if at+frameHeader > len(buf) || string(buf[at:at+4]) != "JDEF" {
		return nil, 0, false
	}
	if binary.BigEndian.Uint32(buf[at+8:]) != checksum(buf[at+4:at+8]) {
		return nil, 0, false
	}
	end := at + frameHeader + int(binary.BigEndian.Uint32(buf[at+4:]))
	if end > len(buf) {
		return nil, 0, false
	}
	return buf[at+frameHeader : end], end, true
}

// ---------------------------------------------------------------------------------------------------------------
// Esperar lo durable
// ---------------------------------------------------------------------------------------------------------------

/**
* waitOp espera a que op sea durable, sin el turno de escritura (group commit): toma fmu y, si op aún no es durable,
* asegura el .wal diferido abierto hasta lo publicado en ese momento; los que esperan durante ese fsync lo toman
* después y casi siempre ya están cubiertos. Si no hay .wal diferido abierto, lo que falta lo asegura el líder en
* curso (un tramo normal o un cierre): espera su turno.
* @param op uint64: un Op ya publicado (uno mayor se toma como el último publicado)
* @return error: ErrFailed si un fsync falló
**/
func (w *writer) waitOp(op uint64) error {
	for {
		op = min(op, w.published.Load())
		if w.durable.Load() >= op {
			return nil
		}
		if p := w.syncErr.Load(); p != nil {
			return fmt.Errorf("%w: %v", ErrFailed, *p)
		}
		w.fmu.Lock()
		d := w.dlog.Load()
		if w.durable.Load() >= op || d == nil {
			w.fmu.Unlock()
			if d == nil && w.durable.Load() < op {
				w.mu.Lock() // el líder en curso termina su tramo (normal o cierre del .wal diferido)
				err := w.failed
				w.mu.Unlock()
				if err != nil {
					return err
				}
			}
			continue
		}
		err := w.syncLog(d)
		if err != nil {
			w.syncErr.CompareAndSwap(nil, &err)
		}
		w.fmu.Unlock()
	}
}

// waitDurable espera a que todo lo publicado hasta ahora sea durable.
func (w *writer) waitDurable() error {
	return w.waitOp(w.published.Load())
}

// ---------------------------------------------------------------------------------------------------------------
// DeferredWriter
// ---------------------------------------------------------------------------------------------------------------

// DeferredWriter son las escrituras de un store que no esperan el fsync (Store.Deferred).
type DeferredWriter struct {
	s *Store
}
