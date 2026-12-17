// Command jstorev4 es el prototipo de la tarea 12 de F-64: mide Insert en la v4 de jstore con tres usos del .wal.
// Solo mide escrituras; no tiene recuperación, Update ni Delete.
//
//	go run ./test/jstorev4 [-secs 2] [-size 256] [-block 10000] [-writers 1,8,64,256] [-dir <dir>]
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"hash/crc32"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	headSize  = 40
	refSize   = 24
	pageHead  = 16
	perPage   = 682
	pageSize  = 16384
	syncEvery = 32 // lotes entre dos fsync de .segment y .ref en el modo diferido
)

// Modos de uso del .wal.
const (
	perCommand = "por comando"   // un .wal por Insert, todo con fsync
	perBatch   = "por lote"      // un .wal por lote; responde cuando .segment y .ref tienen fsync
	deferred   = "lote diferido" // responde con el .wal durable y el Ref escrito; .segment y .ref, fsync cada syncEvery lotes
	noBuffer   = "sin búfer"     // como el lote diferido, pero sin copiar los datos: un pwrite por registro desde el slice del llamador
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// State es lo único que el store mantiene en memoria: tamaño fijo.
type State struct {
	NextID, Limit, NextOp, Batch uint64
	Segment                      uint32
	Offset                       int64
}

// insert es un comando en curso: vive lo que dura la llamada.
type insert struct {
	data []byte
	id   uint64
	err  error
	done chan struct{}
}

type store struct {
	dir, mode       string
	block           uint64
	seg, ref, state *os.File
	walDir          *os.File

	mu      sync.Mutex // protege pending y leading (y State en el modo por comando)
	pending []*insert
	leading bool
	st      State
	wals    []string // .wal que esperan el fsync diferido: a lo más syncEvery
	batches int

	crashed   atomic.Bool // la prueba de caída: el líder deja de escribir
	settledAt int64       // fin del .segment en el último fsync (lo que sobrevive a un corte)
	settledID uint64      // ids con Ref durable en el último fsync
	replayed  int         // registros rehechos desde los .wal al abrir
	discarded int         // .wal rotos descartados al abrir
}

func open(dir, mode string, block uint64) (*store, error) {
	s := &store{dir: dir, mode: mode, block: block}
	for _, d := range []string{"wal", "data", "refs"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return nil, err
		}
	}
	var err error
	create := func(name string) *os.File {
		f, e := os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_CREATE, 0o644)
		if e != nil && err == nil {
			err = e
		}
		return f
	}
	s.seg, s.ref, s.state = create("data/m-0-1.segment"), create("refs/m.ref"), create("refs/m.state")
	if err != nil {
		return nil, err
	}
	if s.walDir, err = os.Open(filepath.Join(dir, "wal")); err != nil {
		return nil, err
	}
	return s, s.recover()
}

func (s *store) close() error {
	err := s.settle()
	for _, f := range []*os.File{s.seg, s.ref, s.state, s.walDir} {
		f.Close()
	}
	return err
}

// take entrega n ids y reserva otro bloque en el .state (con fsync) si no alcanzan.
func (s *store) take(n uint64) (uint64, error) {
	if s.st.NextID+n > s.st.Limit {
		limit := s.st.NextID + n + s.block
		if _, err := s.state.WriteAt(binary.BigEndian.AppendUint64(nil, limit), 0); err != nil {
			return 0, err
		}
		if err := s.state.Sync(); err != nil {
			return 0, err
		}
		s.st.Limit = limit
	}
	id := s.st.NextID
	s.st.NextID += n
	return id, nil
}

func (s *store) insert(data []byte) (uint64, error) {
	if s.mode == perCommand {
		return s.insertAlone(data)
	}
	in := &insert{data: data, done: make(chan struct{})}
	s.mu.Lock()
	s.pending = append(s.pending, in)
	lead := !s.leading
	s.leading = true
	s.mu.Unlock()
	if lead {
		s.lead()
	}
	<-in.done
	return in.id, in.err
}

// lead escribe lotes hasta que no quede nadie esperando; cada lote es lo que llegó durante el anterior.
func (s *store) lead() {
	for {
		s.mu.Lock()
		batch := s.pending
		s.pending = nil
		if len(batch) == 0 {
			s.leading = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		err := errCrash
		if !s.crashed.Load() {
			err = s.write(batch)
		}
		for _, in := range batch {
			in.err = err
			close(in.done)
		}
	}
}

func (s *store) write(batch []*insert) error {
	first, err := s.take(uint64(len(batch)))
	if err != nil {
		return err
	}
	if s.mode == noBuffer {
		return s.writeDirect(first, batch)
	}
	size := 0
	for _, in := range batch {
		size += headSize + len(in.data)
	}
	buf, refs := make([]byte, 0, size), make([]byte, 0, len(batch)*refSize)
	for i, in := range batch {
		in.id = first + uint64(i)
		refs = appendRef(refs, s.st.Segment, uint32(s.st.Offset)+uint32(len(buf)), in.data)
		s.st.NextOp++
		buf = appendRecord(buf, in.id, s.st.NextOp, in.data)
	}
	s.st.Batch++
	wal, err := s.writeWal(s.st.Batch, buf)
	if err != nil {
		return err
	}
	if _, err := s.seg.WriteAt(buf, s.st.Offset); err != nil {
		return err
	}
	s.st.Offset += int64(len(buf))
	if err := s.writeRefs(first, refs); err != nil {
		return err
	}
	s.wals = append(s.wals, wal)
	s.batches++
	if s.mode == deferred && s.batches%syncEvery != 0 {
		return nil
	}
	return s.settle()
}

// writeDirect escribe el lote sin búfer: cada registro va con su encabezado de 40 B (en la pila) y los datos del
// llamador, en su posición del .wal y del .segment; solo los Ref del lote se juntan (24 B por comando).
func (s *store) writeDirect(first uint64, batch []*insert) error {
	s.st.Batch++
	name := filepath.Join(s.dir, "wal", fmt.Sprintf("m-0-%d.wal", s.st.Batch))
	wal, err := os.Create(name)
	if err != nil {
		return err
	}
	defer wal.Close()
	if _, err := wal.WriteAt(walHeader(s.st.Batch, s.st.NextOp+1, len(batch), s.st.Segment, s.st.Offset), 0); err != nil {
		return err
	}
	refs := make([]byte, 0, len(batch)*refSize)
	walOff := int64(walHead)
	for i, in := range batch {
		in.id = first + uint64(i)
		s.st.NextOp++
		var h [headSize]byte
		head := appendRecord(h[:0], in.id, s.st.NextOp, nil)
		binary.BigEndian.PutUint32(head[16:], uint32(len(in.data)))
		binary.BigEndian.PutUint32(head[20:], crc32.Checksum(in.data, crcTable))
		for _, w := range []struct {
			f   *os.File
			off int64
		}{{wal, walOff}, {s.seg, s.st.Offset}} {
			if _, err := w.f.WriteAt(head, w.off); err != nil {
				return err
			}
			if _, err := w.f.WriteAt(in.data, w.off+headSize); err != nil {
				return err
			}
		}
		refs = appendRef(refs, s.st.Segment, uint32(s.st.Offset), in.data)
		walOff += int64(headSize + len(in.data))
		s.st.Offset += int64(headSize + len(in.data))
	}
	if err := syncAll(wal, s.walDir); err != nil {
		return err
	}
	if err := s.writeRefs(first, refs); err != nil {
		return err
	}
	s.wals = append(s.wals, name)
	s.batches++
	if s.batches%syncEvery != 0 {
		return nil
	}
	return s.settle()
}

// settle asegura .segment y .ref y borra los .wal que ya no hacen falta.
func (s *store) settle() error {
	if err := syncAll(s.seg, s.ref); err != nil {
		return err
	}
	for _, w := range s.wals {
		if err := os.Remove(w); err != nil {
			return err
		}
	}
	s.wals = s.wals[:0]
	s.settledAt, s.settledID = s.st.Offset, s.st.NextID
	return nil
}

// insertAlone es el modo por comando: cada Insert con su .wal y sus propios fsync.
func (s *store) insertAlone(data []byte) (uint64, error) {
	s.mu.Lock()
	id, err := s.take(1)
	s.st.NextOp++
	op, off := s.st.NextOp, s.st.Offset
	s.st.Offset += int64(headSize + len(data))
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	buf := appendRecord(make([]byte, 0, headSize+len(data)), id, op, data)
	wal, err := s.writeWal(op, buf)
	if err != nil {
		return 0, err
	}
	if _, err := s.seg.WriteAt(buf, off); err != nil {
		return 0, err
	}
	if err := s.writeRefs(id, appendRef(nil, s.st.Segment, uint32(off), data)); err != nil {
		return 0, err
	}
	if err := syncAll(s.seg, s.ref); err != nil {
		return 0, err
	}
	return id, os.Remove(wal)
}

// writeWal crea el .wal y lo hace durable: fsync del archivo y de su directorio.
func (s *store) writeWal(n uint64, buf []byte) (string, error) {
	name := filepath.Join(s.dir, "wal", fmt.Sprintf("m-0-%d.wal", n))
	f, err := os.Create(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(buf); err != nil {
		return "", err
	}
	return name, syncAll(f, s.walDir)
}

// writeRefs escribe Refs de ids seguidos, un pwrite por página.
func (s *store) writeRefs(id uint64, refs []byte) error {
	for len(refs) > 0 {
		n := min(len(refs), int(perPage-id%perPage)*refSize)
		if _, err := s.ref.WriteAt(refs[:n], refOffset(id)); err != nil {
			return err
		}
		refs, id = refs[n:], id+uint64(n/refSize)
	}
	return nil
}

func syncAll(files ...*os.File) error {
	for _, f := range files {
		if err := f.Sync(); err != nil {
			return err
		}
	}
	return nil
}

func refOffset(id uint64) int64 {
	return int64(id/perPage*pageSize + pageHead + id%perPage*refSize)
}

func appendRecord(b []byte, id, op uint64, data []byte) []byte {
	var h [headSize]byte
	binary.BigEndian.PutUint64(h[0:], id)
	binary.BigEndian.PutUint64(h[8:], op)
	binary.BigEndian.PutUint32(h[16:], uint32(len(data)))
	binary.BigEndian.PutUint32(h[20:], crc32.Checksum(data, crcTable))
	return append(append(b, h[:]...), data...)
}

func appendRef(b []byte, seg, off uint32, data []byte) []byte {
	var r [refSize]byte
	binary.BigEndian.PutUint32(r[4:], seg)
	binary.BigEndian.PutUint32(r[8:], off)
	binary.BigEndian.PutUint32(r[12:], uint32(len(data)))
	binary.BigEndian.PutUint32(r[16:], crc32.Checksum(data, crcTable))
	r[23] = 1
	return append(b, r[:]...)
}

// verify lee cada id por su Ref y comprueba id, largo y CRC del registro, y que no quede ningún .wal.
func verify(dir string, ids uint64) error {
	seg, err := os.ReadFile(filepath.Join(dir, "data/m-0-1.segment"))
	if err != nil {
		return err
	}
	refs, err := os.ReadFile(filepath.Join(dir, "refs/m.ref"))
	if err != nil {
		return err
	}
	for id := uint64(0); id < ids; id++ {
		r := refs[refOffset(id):][:refSize]
		rec := seg[binary.BigEndian.Uint32(r[8:]):]
		n := binary.BigEndian.Uint32(r[12:])
		if r[23] != 1 || binary.BigEndian.Uint64(rec) != id || binary.BigEndian.Uint32(rec[16:]) != n ||
			crc32.Checksum(rec[headSize:headSize+n], crcTable) != binary.BigEndian.Uint32(r[16:]) {
			return fmt.Errorf("id %d: el registro no coincide con su Ref", id)
		}
	}
	left, err := os.ReadDir(filepath.Join(dir, "wal"))
	if err == nil && len(left) > 0 {
		err = fmt.Errorf("quedaron %d .wal", len(left))
	}
	return err
}

func heap() uint64 {
	var m runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func measure(root, mode string, writers, size int, block uint64, secs time.Duration) error {
	dir, err := os.MkdirTemp(root, "jstorev4-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	before := heap()
	s, err := open(dir, mode, block)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	var failed atomic.Pointer[error]
	lats := make([][]time.Duration, writers)
	start := time.Now()
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			data := make([]byte, size)
			for time.Since(start) < secs {
				t := time.Now()
				if _, err := s.insert(data); err != nil {
					failed.Store(&err)
					return
				}
				lats[w] = append(lats[w], time.Since(t))
			}
		}()
	}
	wg.Wait()
	took := time.Since(start)
	if e := failed.Load(); e != nil {
		return *e
	}
	all := slices.Concat(lats...)
	slices.Sort(all)
	p50, p99 := all[len(all)/2], all[len(all)*99/100]
	total := len(all)
	lats, all = nil, nil
	kept := int64(heap()) - int64(before)
	ids, batches := s.st.NextID, s.st.Batch
	if err := s.close(); err != nil {
		return err
	}
	if uint64(total) != ids {
		return fmt.Errorf("%d Insert y %d ids", total, ids)
	}
	if err := verify(dir, ids); err != nil {
		return err
	}
	perLot := 1.0
	if batches > 0 {
		perLot = float64(total) / float64(batches)
	}
	fmt.Printf("%-14s %4d %9.0f %9.1f %9.1f %9.1f %9.1f\n", mode, writers, float64(total)/took.Seconds(),
		float64(p50.Microseconds())/1000, float64(p99.Microseconds())/1000, perLot, float64(kept)/1024)
	return nil
}

func main() {
	secs := flag.Float64("secs", 2, "segundos por caso")
	size := flag.Int("size", 256, "bytes por registro")
	block := flag.Uint64("block", 10000, "ids que reserva el .state")
	dir := flag.String("dir", "", "directorio de trabajo (temporal por omisión)")
	list := flag.String("writers", "1,8,64,256", "escritores")
	modes := flag.String("modes", strings.Join([]string{perCommand, perBatch, deferred, noBuffer}, ","), "modos")
	crashes := flag.Int("crash", 0, "prueba de caída: cuántas caídas simuladas (en vez de medir)")
	flag.Parse()
	if *crashes > 0 {
		w, err := strconv.Atoi(strings.Split(*list, ",")[len(strings.Split(*list, ","))-1])
		if err != nil {
			log.Fatal(err)
		}
		if err := crashTest(*dir, *crashes, w, *size, *block, time.Duration(*secs*float64(time.Second))); err != nil {
			log.Fatal(err)
		}
		return
	}
	fmt.Printf("%s/%s, %d CPU, registros de %d B, bloque de %d ids, State de %d B\n", runtime.GOOS, runtime.GOARCH,
		runtime.NumCPU(), *size, *block, unsafe.Sizeof(State{}))
	fmt.Printf("%-14s %4s %9s %9s %9s %9s %9s\n", "modo", "esc", "Insert/s", "p50 ms", "p99 ms", "por lote", "KB mem")
	for _, mode := range strings.Split(*modes, ",") {
		for _, w := range strings.Split(*list, ",") {
			n, err := strconv.Atoi(w)
			if err != nil {
				log.Fatal(err)
			}
			if err := measure(*dir, mode, n, *size, *block, time.Duration(*secs*float64(time.Second))); err != nil {
				log.Fatalf("%s con %d: %v", mode, n, err)
			}
		}
	}
}
