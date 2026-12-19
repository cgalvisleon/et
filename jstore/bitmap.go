package jstore

import (
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
	"os"
	"slices"
	"sync/atomic"
)

// Índice bitmap: un bloque de bits por valor; el bit del id n está en el byte n / 8 de su bloque. Como los ids son
// densos, 1 millón de ids son 125 KB por valor. El id space se parte en tramos de 32.768 ids (una página de 4 KB por
// valor y tramo), y cada tramo reserva lugar para los 256 valores posibles: un valor que no aparece en un tramo es un
// hueco del archivo (no ocupa disco donde el sistema de archivos admite huecos).
const (
	bmMagic   = "JBMP"
	bmFormat  = 1
	bmSlots   = 256      // valores distintos por índice
	bmSpan    = 32768    // ids por página
	bmValues  = 128      // dónde empieza la lista de valores
	bmData    = 64 << 10 // dónde empiezan las páginas de bits
	bmRunGap  = 512      // dos bytes tocados a esta distancia se leen y escriben juntos
	bmPageLen = bmSpan / 8
)

// bmList es la lista de valores de un bitmap: su posición (slot) es su bloque. Se reemplaza entera al agregar uno.
type bmList struct {
	values []string
	slot   map[string]int
}

// bitmap es un índice bitmap abierto.
type bitmap struct {
	f    *os.File
	list atomic.Pointer[bmList]

	// Del líder (bajo writeMu):
	hdrSeq  uint64
	applied uint64
	end     int64           // fin de la lista de valores en el archivo
	pend    []ixOp          // cambios del lote
	admits  map[string]bool // valores nuevos admitidos en el lote, aún sin slot
	staged  []bitRun        // tramos que dejó stage, por escribir en expose
	dirty   bool
}

/**
* openBitmap abre (o crea) el archivo de un bitmap y lee su encabezado y su lista de valores.
* @param path string
* @return *bitmap, bool, error: ok false si no hay un encabezado válido (nuevo o dañado: hay que llenarlo)
**/
func openBitmap(path string) (*bitmap, bool, error) {
	f, err := openFile(path)
	if err != nil {
		return nil, false, err
	}
	b := &bitmap{f: f, end: bmValues}
	b.list.Store(&bmList{slot: map[string]int{}})
	body, seq, ok, err := readHeader(f, bmMagic)
	if err == nil && ok {
		b.hdrSeq = seq
		b.applied = binary.BigEndian.Uint64(body[0:])
		ok, err = b.readValues(int(binary.BigEndian.Uint16(body[8:])))
	}
	if err != nil {
		f.Close()
		return nil, false, err
	}
	return b, ok, nil
}

// readValues lee n valores de la lista del archivo.
func (b *bitmap) readValues(n int) (bool, error) {
	buf := make([]byte, bmData-bmValues)
	if _, err := b.f.ReadAt(buf, bmValues); err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	l := &bmList{slot: map[string]int{}}
	at := 0
	for range n {
		if at+2 > len(buf) {
			return false, nil
		}
		size := int(binary.BigEndian.Uint16(buf[at:]))
		if at+2+size > len(buf) {
			return false, nil
		}
		v := string(buf[at+2 : at+2+size])
		l.slot[v] = len(l.values)
		l.values = append(l.values, v)
		at += 2 + size
	}
	b.end = bmValues + int64(at)
	b.list.Store(l)
	return true, nil
}

// add anota una clave (valor + id) para marcar su bit en el próximo commit.
func (b *bitmap) add(key []byte) {
	b.pend = append(b.pend, ixOp{key, true})
}

// remove anota una clave para borrar su bit en el próximo commit.
func (b *bitmap) remove(key []byte) {
	b.pend = append(b.pend, ixOp{key, false})
}

// admit reserva lugar para el valor de una clave: ErrIndexFull si ya hay 256 valores distintos.
func (b *bitmap) admit(key []byte) error {
	v := string(key[:len(key)-idBytes])
	l := b.list.Load()
	if _, ok := l.slot[v]; ok || b.admits[v] {
		return nil
	}
	if len(l.values)+len(b.admits) >= bmSlots {
		return ErrIndexFull
	}
	if b.admits == nil {
		b.admits = map[string]bool{}
	}
	b.admits[v] = true
	return nil
}

// appliedOp da el último Op aplicado.
func (b *bitmap) appliedOp() uint64 {
	return b.applied
}

// bitChange es marcar o borrar un bit: el byte en el archivo y su máscara.
type bitChange struct {
	at   int64
	mask byte
	set  bool
}

/**
* commit marca y borra los bits anotados, en orden: lee y escribe de una vez cada tramo de bytes tocados.
* @param applied uint64: el último Op que queda aplicado
* @return error
**/
func (b *bitmap) commit(applied uint64) error {
	if err := b.stage(applied); err != nil {
		return err
	}
	return b.expose()
}

/**
* stage prepara los bits anotados: lee los tramos de bytes que tocan y los cambia en memoria; expose los escribe. Un
* valor nuevo entra a la lista aquí (sin bits todavía, no cambia ninguna respuesta).
* @param applied uint64: el último Op que queda aplicado
* @return error
**/
func (b *bitmap) stage(applied uint64) error {
	b.applied = max(b.applied, applied)
	b.dirty = true
	b.admits = nil
	if len(b.pend) == 0 {
		return nil
	}
	changes := make([]bitChange, 0, len(b.pend))
	for _, op := range b.pend {
		slot, ok, err := b.slotOf(op.key[:len(op.key)-idBytes], op.add)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		at, mask := bitAt(slot, idOf(op.key))
		changes = append(changes, bitChange{at, mask, op.add})
	}
	b.pend = b.pend[:0]
	runs, err := b.prepareBits(changes)
	b.staged = append(b.staged, runs...)
	return err
}

// expose escribe los tramos de bytes que dejó stage: desde aquí los lectores ven los bits.
func (b *bitmap) expose() error {
	runs := b.staged
	b.staged = nil
	for _, r := range runs {
		if _, err := b.f.WriteAt(r.buf, r.start); err != nil {
			return err
		}
	}
	return nil
}

// slotOf da el bloque de un valor; create lo agrega a la lista si no está (ok false si no está y no se crea).
func (b *bitmap) slotOf(value []byte, create bool) (int, bool, error) {
	l := b.list.Load()
	if slot, ok := l.slot[string(value)]; ok {
		return slot, true, nil
	}
	if !create {
		return 0, false, nil
	}
	if len(l.values) >= bmSlots {
		return 0, false, ErrIndexFull
	}
	rec := binary.BigEndian.AppendUint16(nil, uint16(len(value)))
	if _, err := b.f.WriteAt(append(rec, value...), b.end); err != nil {
		return 0, false, err
	}
	b.end += int64(2 + len(value))
	next := &bmList{values: append(slices.Clip(l.values), string(value)), slot: make(map[string]int, len(l.slot)+1)}
	for k, v := range l.slot {
		next.slot[k] = v
	}
	next.slot[string(value)] = len(l.values)
	b.list.Store(next)
	return len(l.values), true, nil
}

// bitAt es el byte y la máscara del bit de un id en el bloque de un valor.
func bitAt(slot int, id ID) (int64, byte) {
	page := int64(id/bmSpan)*bmSlots + int64(slot)
	in := id % bmSpan
	return bmData + page*bmPageLen + int64(in/8), 1 << (in % 8)
}

// bitRun es un tramo de bytes del bitmap ya cambiado, por escribir.
type bitRun struct {
	start int64
	buf   []byte
}

// prepareBits aplica los cambios en orden: agrupa los bytes cercanos en tramos, lee cada tramo y lo cambia en memoria.
func (b *bitmap) prepareBits(changes []bitChange) ([]bitRun, error) {
	offs := make([]int64, len(changes))
	for i, c := range changes {
		offs[i] = c.at
	}
	slices.Sort(offs)
	type run = bitRun
	runs := []run{}
	for i := 0; i < len(offs); {
		j := i + 1
		for j < len(offs) && offs[j]-offs[j-1] <= bmRunGap {
			j++
		}
		r := run{start: offs[i], buf: make([]byte, offs[j-1]-offs[i]+1)}
		if _, err := b.f.ReadAt(r.buf, r.start); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		runs = append(runs, r)
		i = j
	}
	for _, c := range changes {
		k, _ := slices.BinarySearchFunc(runs, c.at, func(r run, at int64) int {
			switch {
			case r.start+int64(len(r.buf)) <= at:
				return -1
			case r.start > at:
				return 1
			}
			return 0
		})
		r := runs[k]
		if c.set {
			r.buf[c.at-r.start] |= c.mask
		} else {
			r.buf[c.at-r.start] &^= c.mask
		}
	}
	return runs, nil
}

/**
* sync asegura los bits y la lista de valores y después el encabezado con Applied y cuántos valores hay.
* @return error
**/
func (b *bitmap) sync() error {
	if !b.dirty {
		return nil
	}
	if err := b.f.Sync(); err != nil {
		return err
	}
	body := make([]byte, headerBody)
	binary.BigEndian.PutUint64(body[0:], b.applied)
	binary.BigEndian.PutUint16(body[8:], uint16(len(b.list.Load().values)))
	binary.BigEndian.PutUint16(body[10:], bmFormat)
	b.hdrSeq++
	if err := writeHeader(b.f, bmMagic, b.hdrSeq, body); err != nil {
		return err
	}
	if err := b.f.Sync(); err != nil {
		return err
	}
	b.dirty = false
	return nil
}

// build vacía el bitmap para llenarlo otra vez.
func (b *bitmap) build(applied uint64) error {
	if err := b.f.Truncate(0); err != nil {
		return err
	}
	b.list.Store(&bmList{slot: map[string]int{}})
	b.end, b.applied, b.hdrSeq, b.pend, b.admits, b.staged, b.dirty = bmValues, applied, 0, nil, nil, nil, true
	return nil
}

// ready: el bitmap no cambia al terminar de construirse.
func (b *bitmap) ready() {}

// shrink: el bitmap no crece con las escrituras, no hay qué compactar.
func (b *bitmap) shrink(bool) error {
	return nil
}

// close cierra el archivo.
func (b *bitmap) close() error {
	return b.f.Close()
}

// fileSize es lo que ocupa el archivo (con sus huecos).
func (b *bitmap) fileSize() (int64, error) {
	return sizeOf(b.f)
}

// holder: un bitmap no es único.
func (b *bitmap) holder([]byte) (ID, bool, error) {
	return 0, false, ErrIndexKind
}

// ---------------------------------------------------------------------------------------------------------------
// Lectura: por bytes, sin candados
// ---------------------------------------------------------------------------------------------------------------

/**
* find da los ids con el valor q.lo, en orden, después del cursor q.after (el id de 8 B), hasta q.end.
* @param q query
* @return []ID, []byte, error: el cursor de la página siguiente (nil = no hay más)
**/
func (b *bitmap) find(q query) ([]ID, []byte, error) {
	ids := []ID{}
	from := ID(0)
	if len(q.after) == idBytes {
		from = idOf(q.after) + 1
	}
	more := false
	err := b.each(q.lo, from, q.end, func(page []byte, base ID) bool {
		for i, c := range page {
			for c != 0 {
				id := base + ID(i*8+bits.TrailingZeros8(c))
				c &= c - 1
				if id < from {
					continue
				}
				if len(ids) == q.limit {
					more = true
					return false
				}
				ids = append(ids, id)
			}
		}
		return true
	})
	if err != nil || !more {
		return ids, nil, err
	}
	return ids, binary.BigEndian.AppendUint64(nil, uint64(ids[len(ids)-1])), nil
}

// countOf cuenta los ids con el valor q.lo, sin leer registros.
func (b *bitmap) countOf(q query) (int, error) {
	n := 0
	err := b.each(q.lo, 0, q.end, func(page []byte, _ ID) bool {
		for _, c := range page {
			n += bits.OnesCount8(c)
		}
		return true
	})
	return n, err
}

// each entrega, en orden, las páginas de bits de un valor desde el tramo de from hasta end, recortada la última.
func (b *bitmap) each(value []byte, from, end ID, fn func(page []byte, base ID) bool) error {
	slot, ok := b.list.Load().slot[string(value)]
	if !ok {
		return nil
	}
	buf := make([]byte, bmPageLen)
	for base := from / bmSpan * bmSpan; base < end; base += bmSpan {
		at, _ := bitAt(slot, base)
		n := min(bmPageLen, int((end-base+7)/8))
		page := buf[:n]
		clear(page)
		if _, err := b.f.ReadAt(page, at); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if !fn(page, base) {
			return nil
		}
	}
	return nil
}
