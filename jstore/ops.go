package jstore

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"sync/atomic"
)

// Registro de cambios para replicar: ReadOps lee los cambios de los propios .segment (Insert y Update) y .recycle
// (Delete), que el líder escribe en orden de Op; el .ops es un índice disperso Op → posición para no recorrerlos
// desde el principio. Retain pone un piso por debajo del cual Compact no borra ni mueve registros.

const (
	// opsEntry es lo que mide una entrada del .ops.
	opsEntry = 40
	// opsEvery es cada cuántos Op el líder anota una entrada en el .ops.
	opsEvery = 4096
	// opsWindow es lo que ReadOps lee de un archivo de datos de una vez.
	opsWindow = 256 << 10
)

// Change es un cambio que entrega ReadOps.
type Change struct {
	Store   string // el modelo del store (en un motor, cada cambio dice el suyo)
	Op      uint64 // el número de la operación: único y creciente (en un motor, en todo el motor)
	ID      ID
	Kind    uint8  // KindInsert, KindUpdate o KindDelete
	Version uint32 // la Version del store al escribirlo
	More    bool   // el comando (InsertMany o Batch) sigue en el Change siguiente (Store.ReadOps: en ese store)
	Data    []byte // los datos que dejó (nil en KindDelete)
}

// opsFile es el .ops: entradas de 40 B, en orden de Op, cada una con la posición de un tramo en los dos archivos:
//
//	byte  0  Op         (8) el primer Op del tramo
//	byte  8  Segment    (4) el .segment donde empiezan sus Insert y Update
//	byte 12  Recycle    (4) el .recycle donde empiezan sus Delete
//	byte 16  Offset     (8) dónde, en ese .segment
//	byte 24  RecOffset  (8) dónde, en ese .recycle
//	byte 32  CRC        (4) CRC-32C de los bytes 0..31
//	byte 36  libre      (4)
//
// Todo registro con Op >= Op de la entrada (y >= Gone) está en esa posición o después, en su archivo o en uno de
// número mayor.
type opsFile struct {
	f     *os.File
	count atomic.Int64 // entradas
	next  uint64       // del líder: el Op desde el que va la entrada siguiente
	dirty bool         // hay entradas sin fsync
}

// opsMark es una entrada del .ops.
type opsMark struct {
	op uint64
	at position
}

// encode arma una entrada.
func (m opsMark) encode() []byte {
	b := make([]byte, opsEntry)
	binary.BigEndian.PutUint64(b[0:], m.op)
	binary.BigEndian.PutUint32(b[8:], m.at.Segment)
	binary.BigEndian.PutUint32(b[12:], m.at.Recycle)
	binary.BigEndian.PutUint64(b[16:], uint64(m.at.Offset))
	binary.BigEndian.PutUint64(b[24:], uint64(m.at.RecOffset))
	binary.BigEndian.PutUint32(b[32:], checksum(b[:32]))
	return b
}

// decodeMark lee una entrada; false si su CRC no coincide.
func decodeMark(b []byte) (opsMark, bool) {
	if len(b) < opsEntry || binary.BigEndian.Uint32(b[32:]) != checksum(b[:32]) {
		return opsMark{}, false
	}
	return opsMark{op: binary.BigEndian.Uint64(b[0:]), at: position{
		Segment:   binary.BigEndian.Uint32(b[8:]),
		Recycle:   binary.BigEndian.Uint32(b[12:]),
		Offset:    int64(binary.BigEndian.Uint64(b[16:])),
		RecOffset: int64(binary.BigEndian.Uint64(b[24:])),
	}}, true
}

// note anota, si toca, la entrada de un tramo que empieza en el Op first en la posición at (el líder, bajo writeMu).
func (o *opsFile) note(first uint64, at position) error {
	if o.f == nil || first < o.next {
		return nil
	}
	return o.add(opsMark{first, at})
}

// add agrega una entrada al final.
func (o *opsFile) add(m opsMark) error {
	n := o.count.Load()
	if _, err := o.f.WriteAt(m.encode(), n*opsEntry); err != nil {
		return err
	}
	o.count.Store(n + 1)
	o.next = (m.op/opsEvery + 1) * opsEvery
	o.dirty = true
	return nil
}

// sync asegura las entradas escritas (en el settle del líder).
func (o *opsFile) sync() error {
	if o.f == nil || !o.dirty {
		return nil
	}
	o.dirty = false
	return o.f.Sync()
}

// at lee la entrada i.
func (o *opsFile) at(i int64) (opsMark, bool) {
	b := make([]byte, opsEntry)
	if _, err := o.f.ReadAt(b, i*opsEntry); err != nil {
		return opsMark{}, false
	}
	return decodeMark(b)
}

// lookup da la posición de la última entrada con Op <= from (búsqueda binaria en el archivo); sin ninguna, el
// principio de los dos archivos.
func (o *opsFile) lookup(from uint64) position {
	lo, hi := int64(0), o.count.Load() // la respuesta está en [lo-1, hi)
	var best position
	for lo < hi {
		mid := (lo + hi) / 2
		m, ok := o.at(mid)
		if !ok {
			return position{}
		}
		if m.op <= from {
			best, lo = m.at, mid+1
		} else {
			hi = mid
		}
	}
	return best
}

/**
* openOps abre el .ops: lo valida (una cola rota se corta) y lo reconstruye desde los datos si falta y hay datos, o si
* está dañado en medio.
* @return error
**/
func (s *Store) openOps() error {
	path := s.paths.ops()
	_, statErr := os.Stat(path)
	f, err := openFile(path)
	if err != nil {
		return err
	}
	s.ops.f = f
	if errors.Is(statErr, os.ErrNotExist) {
		if s.w.st.NextOp == 0 {
			return nil
		}
		return s.rebuildOps()
	}
	size, err := sizeOf(f)
	if err != nil {
		return err
	}
	n := size / opsEntry
	var last uint64
	for i := range n {
		m, ok := s.ops.at(i)
		if ok && (i == 0 || m.op > last) {
			last = m.op
			continue
		}
		if i < n-1 {
			return s.rebuildOps() // dañado en medio
		}
		n = i // la última entrada a medias
	}
	if n*opsEntry != size {
		if err := f.Truncate(n * opsEntry); err != nil {
			return err
		}
	}
	s.ops.count.Store(n)
	if n > 0 {
		s.ops.next = (last/opsEvery + 1) * opsEvery
	}
	return nil
}

/**
* rebuildOps reescribe el .ops desde los datos: recorre en orden de Op los registros desde Gone y anota una entrada
* cada opsEvery Op con la posición, en los dos archivos, del registro que sigue.
* @return error
**/
func (s *Store) rebuildOps() error {
	if err := s.ops.f.Truncate(0); err != nil {
		return err
	}
	s.ops.count.Store(0)
	s.ops.next = 0
	m := s.newMerge(position{}, max(s.gone.Load(), 1), s.w.st.NextOp)
	for {
		at, err := m.where()
		if err != nil {
			return err
		}
		r := m.pop()
		if r == nil {
			break
		}
		if r.rec.Op >= s.ops.next {
			if err := s.ops.add(opsMark{r.rec.Op, at}); err != nil {
				return err
			}
		}
	}
	s.ops.dirty = true
	return s.ops.sync()
}

/**
* readOps lee los cambios con Op >= from en orden de Op. Nunca corta un comando: si el último cambio dejaría a medias
* un InsertMany o un Batch, sigue hasta su final aunque pase de limit.
* @param from uint64: el primer Op (0 = desde el principio)
* @param limit int: 1..MaxCount
* @return []Change, uint64, error: next = el Op siguiente al último entregado, o from si no hubo cambios; ErrOpGone si
* from es menor que lo que Compact ya pudo borrar
**/
func (s *Store) readOps(from uint64, limit int) ([]Change, uint64, error) {
	if s.closed.Load() {
		return nil, 0, ErrClosed
	}
	if limit <= 0 || limit > MaxCount {
		return nil, 0, ErrCount
	}
	if from < s.gone.Load() {
		return nil, 0, ErrOpGone
	}
	upto := s.published.Load()
	out := []Change{}
	if from > upto {
		return out, from, nil
	}
	m := s.newMerge(s.ops.lookup(from), from, upto)
	var bytes int64
	for {
		if _, err := m.where(); err != nil {
			if from < s.gone.Load() {
				return nil, 0, ErrOpGone
			}
			return nil, 0, err
		}
		r := m.pop()
		if r == nil {
			break
		}
		c := r.change(s.paths.model, moreHere(r.rec.Flags))
		out = append(out, c)
		bytes += int64(len(r.data))
		if !c.More && (len(out) >= limit || bytes >= pageBytes) {
			break
		}
	}
	if from < s.gone.Load() { // Compact subió el piso mientras se leía
		return nil, 0, ErrOpGone
	}
	if len(out) == 0 {
		return out, from, nil
	}
	return out, out[len(out)-1].Op + 1, nil
}

/**
* retainOps fija el piso de Retain y lo guarda en el .state. Espera a que termine un Compact en curso.
* @param op uint64: 0 quita el piso
* @return error: ErrOpGone si op ya está por debajo de lo que Compact borró
**/
func (s *Store) retainOps(op uint64) error {
	if s.closed.Load() {
		return ErrClosed
	}
	s.compactMu.Lock()
	defer s.compactMu.Unlock()
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	if op != 0 && op < s.gone.Load() {
		return ErrOpGone
	}
	s.retain = op
	return s.writeState(s.st.LimitID, s.w.st.LimitOp)
}

// ---------------------------------------------------------------------------------------------------------------
// Recorrido en orden de Op: un flujo por tipo de archivo y su mezcla
// ---------------------------------------------------------------------------------------------------------------

// opRec es un registro leído por un flujo.
type opRec struct {
	rec  record
	data []byte
	n    uint32 // archivo
	off  int64  // dónde empieza
}

// change arma el Change de un registro leído.
func (r *opRec) change(model string, more bool) Change {
	c := Change{Store: model, Op: r.rec.Op, ID: r.rec.ID, Kind: r.rec.Kind, Version: r.rec.Version, More: more}
	if c.Kind != KindDelete {
		c.Data = r.data
	}
	return c
}

// opStream recorre en orden de posición los .segment o los .recycle desde un punto, y entrega los registros con Op en
// [from, upto]: salta los menores (las copias de Compact, siempre por debajo de Gone) y los repetidos, y termina en el
// primero mayor que upto (lo que el líder aún no publicó).
type opStream struct {
	s     *Store
	kind  uint8 // FileSegment o FileRecycle
	n     uint32
	off   int64
	f     *os.File
	win   []byte // lo leído del archivo desde winAt
	winAt int64
	last  uint64 // el último Op entregado
	head  *opRec
	done  bool
}

// path es el archivo n del flujo.
func (st *opStream) path(n uint32) string {
	if st.kind == FileRecycle {
		return st.s.paths.recycle(n)
	}
	return st.s.paths.segment(n)
}

// nextFile pasa al archivo de número mayor que n que exista; sin ninguno, el flujo termina.
func (st *opStream) nextFile() error {
	ext := extSegment
	if st.kind == FileRecycle {
		ext = extRecycle
	}
	nums, err := st.s.paths.numbers(dataDir, ext)
	if err != nil {
		return err
	}
	st.f, st.win = nil, nil
	for _, n := range nums {
		if n > uint64(st.n) {
			st.n, st.off = uint32(n), 0
			return nil
		}
	}
	st.done = true
	return nil
}

// bytes da n bytes desde off, de la ventana o leyendo opsWindow del archivo; errEnd si el archivo no los tiene.
func (st *opStream) bytes(off int64, n int) ([]byte, error) {
	if off >= st.winAt && off+int64(n) <= st.winAt+int64(len(st.win)) {
		return st.win[off-st.winAt : off-st.winAt+int64(n)], nil
	}
	buf := make([]byte, max(n, opsWindow))
	m, err := st.f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	st.win, st.winAt = buf[:m], off
	if m < n {
		return nil, errEnd
	}
	return st.win[:n], nil
}

// record lee y verifica el registro en st.off: errEnd si ahí no hay uno válido.
func (st *opStream) record() (record, []byte, error) {
	hdr, err := st.bytes(st.off, recordHeader)
	if err != nil {
		return record{}, nil, err
	}
	rec, ok := decodeHeader(hdr)
	if !ok {
		return record{}, nil, errEnd
	}
	buf, err := st.bytes(st.off, recordHeader+int(rec.Length))
	if err != nil {
		return record{}, nil, err
	}
	data := buf[recordHeader:]
	if checksum(data) != rec.DataCRC {
		return record{}, nil, errEnd
	}
	return rec, data, nil
}

// skip sigue tras una zona sin registro válido: al final del archivo pasa al siguiente; en medio busca el próximo
// «JREC»; en la cola del último archivo (un registro que se está escribiendo) termina.
func (st *opStream) skip() error {
	st.win = nil // lo leído pudo quedar a medias
	size, err := sizeOf(st.f)
	if err != nil {
		return err
	}
	if st.off < size {
		if at := resync(st.f, st.off+1, size); at >= 0 {
			st.off = at
			return nil
		}
	}
	return st.nextFile()
}

// peek deja en head el registro siguiente del flujo con Op en [from, upto], o termina el flujo.
func (st *opStream) peek(from, upto uint64) error {
	retried := false
	for st.head == nil && !st.done {
		if st.f == nil {
			f, err := st.s.file(st.path(st.n), false)
			if errors.Is(err, os.ErrNotExist) {
				if err := st.nextFile(); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			st.f = f
		}
		rec, data, err := st.record()
		switch {
		case errors.Is(err, errEnd):
			if err := st.skip(); err != nil {
				return err
			}
			continue
		case err != nil && !retried: // Compact pudo cerrar el archivo: se abre otra vez (o ya no existe)
			retried, st.f, st.win = true, nil, nil
			continue
		case err != nil:
			return err
		}
		if rec.Op > upto && rec.Op >= from {
			st.done = true // lo que sigue aún no está publicado
			break
		}
		at := st.off
		st.off += size(data)
		if rec.Op < from || rec.Op <= st.last {
			continue
		}
		st.last = rec.Op
		st.head = &opRec{rec: rec, data: slices.Clone(data), n: st.n, off: at}
	}
	return nil
}

// where es la posición del registro siguiente del flujo (o de su final).
func (st *opStream) where() (uint32, int64) {
	if st.head != nil {
		return st.head.n, st.head.off
	}
	return st.n, st.off
}

// opMerge mezcla los dos flujos en orden de Op.
type opMerge struct {
	from, upto uint64
	seg, rec   opStream
}

// newMerge arma la mezcla desde una posición del .ops (cero = desde el principio).
func (s *Store) newMerge(at position, from, upto uint64) *opMerge {
	return &opMerge{
		from: from, upto: upto,
		seg: opStream{s: s, kind: FileSegment, n: at.Segment, off: at.Offset},
		rec: opStream{s: s, kind: FileRecycle, n: at.Recycle, off: at.RecOffset},
	}
}

// where lee el registro siguiente de cada flujo y da su posición: la que anota una entrada del .ops.
func (m *opMerge) where() (position, error) {
	if err := m.seg.peek(m.from, m.upto); err != nil {
		return position{}, err
	}
	if err := m.rec.peek(m.from, m.upto); err != nil {
		return position{}, err
	}
	var at position
	at.Segment, at.Offset = m.seg.where()
	at.Recycle, at.RecOffset = m.rec.where()
	return at, nil
}

// head da el Op del registro que pop entregaría (después de where); false si los dos flujos terminaron.
func (m *opMerge) head() (uint64, bool) {
	a, b := m.seg.head, m.rec.head
	switch {
	case a == nil && b == nil:
		return 0, false
	case b == nil || a != nil && a.rec.Op < b.rec.Op:
		return a.rec.Op, true
	}
	return b.rec.Op, true
}

// pop entrega el registro de Op menor entre los dos flujos (después de where); nil si los dos terminaron.
func (m *opMerge) pop() *opRec {
	a, b := m.seg.head, m.rec.head
	switch {
	case a == nil && b == nil:
		return nil
	case b == nil || a != nil && a.rec.Op < b.rec.Op:
		m.seg.head = nil
		return a
	}
	m.rec.head = nil
	return b
}

// ---------------------------------------------------------------------------------------------------------------
// Pisos: Retain y Gone
// ---------------------------------------------------------------------------------------------------------------

/**
* floors toma Retain y Gone del .state; un .state de antes (Fmt 1) no los tiene: si están todos los archivos desde el
* 1 (Compact nunca borró uno) la historia está entera (Gone 0), si no queda por saber (unknown) y quien llama fija Gone
* después de rehacer los .wal.
* @param d diskState
* @param ok bool: d es válido
* @return bool, error: unknown
**/
func (s *Store) floors(d diskState, ok bool) (bool, error) {
	if ok && d.Fmt >= 2 {
		s.retain = d.Retain
		s.gone.Store(d.Gone)
		return false, nil
	}
	s.retain = 0
	s.gone.Store(0)
	full, err := s.fullHistory()
	return !full, err
}

// fullHistory dice si están todos los .segment y .recycle desde el 1: Compact borra siempre los sellados de abajo.
func (s *Store) fullHistory() (bool, error) {
	for _, ext := range []string{extSegment, extRecycle} {
		nums, err := s.paths.numbers(dataDir, ext)
		if err != nil {
			return false, err
		}
		if len(nums) > 0 && nums[0] != 1 {
			return false, nil
		}
	}
	return true, nil
}

/**
* maxOpOf da el Op mayor de un archivo de datos sellado, leyendo solo los encabezados.
* @param path string
* @return uint64, bool, error: ok false si tiene una zona rota (no se sabe: no se compacta)
**/
func maxOpOf(path string) (uint64, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	var hdr [recordHeader]byte
	var top uint64
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return top, true, nil
			}
			return 0, false, nil
		}
		rec, ok := decodeHeader(hdr[:])
		if !ok {
			return 0, false, nil
		}
		if _, err := r.Discard(int(rec.Length)); err != nil {
			return 0, false, nil
		}
		top = max(top, rec.Op)
	}
}
