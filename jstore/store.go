package jstore

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// MaxNode es el mayor número de nodo: los nombres de archivo lo escriben con 2 dígitos.
const MaxNode = 99

// Options configura un store. Solo RefsDir es obligatorio.
type Options struct {
	RefsDir         string // refs, states, node-<nn> y store.lock
	SegmentDir      string // segment-<nn>-<NNNNNN>; vacío = RefsDir
	BackupDir       string // backup-<nn>-<NNNNNN>; vacío = RefsDir
	Node            uint16 // el nodo de escritura de este proceso (0..MaxNode)
	Version         uint32 // la Version del store: va en cada registro y en su Ref
	SegmentSize     int64  // tope de un segmento o backup (128 MB; hasta 4 GiB − 1)
	ReadPage        int    // cuánto lee de refs de una vez Read (256 KB)
	WritePage       int    // cuánto escribe la cola por tramo (256 KB)
	QueueMax        int    // ids en la cola antes de ejecutarla (65.536)
	CheckpointBytes int64  // bytes de segmento entre checkpoints (64 MB)
}

// withDefaults completa las opciones y las valida.
func (o Options) withDefaults() (Options, error) {
	if o.RefsDir == "" {
		return o, fmt.Errorf("%w: falta RefsDir", ErrOptions)
	}
	if o.SegmentDir == "" {
		o.SegmentDir = o.RefsDir
	}
	if o.BackupDir == "" {
		o.BackupDir = o.RefsDir
	}
	if o.Node > MaxNode {
		return o, fmt.Errorf("%w: Node > %d", ErrOptions, MaxNode)
	}
	if o.SegmentSize == 0 {
		o.SegmentSize = 128 << 20
	}
	if o.SegmentSize < 4<<10 || o.SegmentSize > math.MaxUint32 {
		return o, fmt.Errorf("%w: SegmentSize entre 4 KB y 4 GiB", ErrOptions)
	}
	if o.ReadPage <= 0 {
		o.ReadPage = 256 << 10
	}
	if o.WritePage <= 0 {
		o.WritePage = 256 << 10
	}
	if o.QueueMax <= 0 {
		o.QueueMax = 1 << 16
	}
	if o.CheckpointBytes <= 0 {
		o.CheckpointBytes = 64 << 20
	}
	return o, nil
}

// Record es un registro leído: su id, la Version con que se escribió, su Status y sus datos.
type Record struct {
	ID      ID
	Version uint32
	Status  int8
	Data    []byte
}

// failure guarda el error que dejó al store sin escrituras.
type failure struct{ err error }

// Store es un nodo de escritura sobre los directorios de un store.
//
// Candados, en este orden: mu (escrituras: NodeState, segmento activo, bloques) → viewMu (lecturas contra la cola y
// refs; flush, Compact y Recover lo toman exclusivo) → qmu (la cola) y posMu (segmento activo para el fsync de grupo).
type Store struct {
	opts      Options
	refs      *Refs
	states    *states
	nodeFile  *os.File
	storeLock *os.File
	cache     fileCache
	nextState atomic.Uint32
	failed    atomic.Pointer[failure]
	shut      atomic.Bool // closed, para las lecturas sin tomar mu
	bg        sync.WaitGroup

	mu        sync.Mutex
	ns        nodeState
	own       map[uint32]uint8 // bloques de este nodo: abierto o lleno
	reserving bool
	closed    bool
	ckptAt    int64 // written en el último checkpoint

	viewMu sync.RWMutex

	posMu   sync.Mutex
	seg     *os.File
	segEnd  int64
	written int64 // bytes anexados desde Open, en todos los segmentos

	syncMu sync.Mutex
	synced int64

	qmu      sync.Mutex
	queue    map[ID]change
	inflight int
	idle     *sync.Cond
}

// open abre el store como el nodo opts.Node: toma los candados, relee el segmento desde Applied y hace un checkpoint.
func open(opts Options) (*Store, error) {
	opts, err := opts.withDefaults()
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{opts.RefsDir, opts.SegmentDir, opts.BackupDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	s := &Store{opts: opts, own: map[uint32]uint8{}, queue: map[ID]change{}}
	s.cache.files = map[fileKey]*os.File{}
	s.idle = sync.NewCond(&s.qmu)
	if err := s.openFiles(); err != nil {
		s.release()
		return nil, err
	}
	if err := s.load(); err != nil {
		s.release()
		return nil, err
	}
	return s, nil
}

// openFiles abre store.lock (compartido), states, node-<nn> (exclusivo) y refs.
func (s *Store) openFiles() error {
	lock, err := os.OpenFile(filepath.Join(s.opts.RefsDir, "store.lock"), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	s.storeLock = lock
	if err := lockTry(lock, false); err != nil {
		if errors.Is(err, errWouldBlock) {
			return ErrBusy
		}
		return err
	}
	if s.states, err = openStates(s.opts.RefsDir); err != nil {
		return err
	}
	if s.nodeFile, err = os.OpenFile(filepath.Join(s.opts.RefsDir, nodeName(s.opts.Node)), os.O_RDWR|os.O_CREATE, 0o644); err != nil {
		return err
	}
	if err := lockTry(s.nodeFile, true); err != nil {
		if errors.Is(err, errWouldBlock) {
			return fmt.Errorf("%w: %s", ErrLocked, nodeName(s.opts.Node))
		}
		return err
	}
	s.refs, err = OpenRefs(filepath.Join(s.opts.RefsDir, "refs"))
	return err
}

// load lee el NodeState y los bloques del nodo, relee el segmento desde Applied y cierra con un checkpoint.
func (s *Store) load() error {
	ns, found, err := loadNodeState(s.nodeFile)
	if err != nil {
		return err
	}
	if !found {
		ns = newNodeState(s.opts)
	}
	ns.ReadPage, ns.WritePage = uint32(s.opts.ReadPage), uint32(s.opts.WritePage)
	s.ns = ns
	counts := map[uint32]uint32{}
	err = s.states.each(func(k uint32, b block) {
		if b.Node == s.opts.Node {
			s.own[k] = b.Status
			counts[k] = b.Count
		}
	})
	if err != nil {
		return err
	}
	if err := s.refreshStates(); err != nil {
		return err
	}
	seen, err := s.replay()
	if err != nil {
		return err
	}
	if err := s.settleBlocks(seen, counts); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpointLocked()
}

// replay relee los segmentos del nodo desde Applied: cada registro vuelve a la cola, y suben NextLSN, NextID y el
// bloque actual. Corta la cola rota del último segmento; un segmento anterior roto es ErrCorrupt.
func (s *Store) replay() (map[uint32]bool, error) {
	seen := map[uint32]bool{}
	all, err := listFiles(s.opts.SegmentDir, false)
	if err != nil {
		return nil, err
	}
	keys := filesOf(all, s.opts.Node)
	if len(keys) == 0 {
		return seen, s.newSegment(0)
	}
	last := keys[len(keys)-1]
	end := int64(fileHeader)
	for _, k := range keys {
		if k.num < s.ns.AppliedSeg {
			continue
		}
		f, err := s.file(k)
		if err != nil {
			return nil, err
		}
		from := int64(fileHeader)
		if k.num == s.ns.AppliedSeg {
			from = max(from, int64(s.ns.AppliedOff))
		}
		end, err = scanFile(f, from, func(off int64, rec record, _ []byte) error {
			s.replayRecord(k, off, rec, seen)
			if s.queued() >= s.opts.QueueMax {
				return s.flush()
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if end < info.Size() {
			if k != last {
				return nil, fmt.Errorf("%w: %s roto en %d", ErrCorrupt, k.name(), end)
			}
			if err := f.Truncate(end); err != nil {
				return nil, err
			}
			if err := f.Sync(); err != nil {
				return nil, err
			}
		}
	}
	f, err := s.file(last)
	if err != nil {
		return nil, err
	}
	if last.num < s.ns.AppliedSeg {
		return nil, fmt.Errorf("%w: falta el segmento %d", ErrCorrupt, s.ns.AppliedSeg)
	}
	s.ns.Segment = last.num
	s.seg, s.segEnd = f, end
	return seen, nil
}

// replayRecord devuelve un registro a la cola y ajusta los contadores del nodo.
func (s *Store) replayRecord(k fileKey, off int64, rec record, seen map[uint32]bool) {
	if rec.LSN >= s.ns.NextLSN {
		s.ns.NextLSN = rec.LSN + 1
	}
	s.enqueue(rec.ID, changeOf(rec, k, off))
	if rec.Kind != KindData {
		return
	}
	b := blockOf(rec.ID)
	if _, mine := s.own[b]; !mine {
		return
	}
	seen[b] = true
	if b == s.ns.Spare || s.ns.State == noBlock || (b > s.ns.State && s.own[b] == stateOpen) {
		s.markFull(s.ns.State)
		s.ns.State, s.ns.NextID = b, blockStart(b)
		if b == s.ns.Spare {
			s.ns.Spare = noBlock
		}
		s.own[b] = stateOpen
	}
	if b == s.ns.State && rec.ID >= s.ns.NextID {
		s.ns.NextID = rec.ID + 1
	}
}

// settleBlocks deja coherentes los bloques del nodo: uno abierto en states que no es el actual ni la reserva es un
// bloque lleno (si tuvo ids) o una reserva perdida (si no).
func (s *Store) settleBlocks(seen map[uint32]bool, counts map[uint32]uint32) error {
	for k, st := range s.own {
		if k == s.ns.State || k == s.ns.Spare || st == stateFull {
			continue
		}
		if seen[k] || counts[k] > 0 || k < s.ns.State {
			s.markFull(k)
			continue
		}
		delete(s.own, k)
	}
	return nil
}

// markFull marca lleno el bloque k en memoria y en states (sin fsync: lo cubre el checkpoint).
func (s *Store) markFull(k uint32) {
	if k == noBlock {
		return
	}
	s.own[k] = stateFull
	if err := s.states.write(k, block{Status: stateFull, Node: s.opts.Node, Count: uint32(blockSize)}); err != nil {
		s.fail(err)
	}
}

// newSegment crea el segmento num del nodo y lo deja activo.
func (s *Store) newSegment(num uint32) error {
	f, err := s.createFile(fileKey{node: s.opts.Node, num: num})
	if err != nil {
		return err
	}
	s.posMu.Lock()
	s.seg, s.segEnd = f, fileHeader
	s.posMu.Unlock()
	s.ns.Segment = num
	return nil
}

// refreshStates relee cuántos bloques hay registrados (otros nodos registran los suyos).
func (s *Store) refreshStates() error {
	n, err := s.states.count()
	if err != nil {
		return err
	}
	s.nextState.Store(n)
	return nil
}

// usable dice si el store acepta operaciones.
func (s *Store) usable() error {
	if s.closed {
		return ErrClosed
	}
	if f := s.failed.Load(); f != nil {
		return fmt.Errorf("%w: %v", ErrFailed, f.err)
	}
	return nil
}

// fail deja al store sin escrituras: un pwrite o un fsync que falla no se reintenta.
func (s *Store) fail(err error) {
	s.failed.CompareAndSwap(nil, &failure{err: err})
}

// errNoop: la operación no tiene nada que escribir (Restore de un activo).
var errNoop = errors.New("jstore: nada que hacer")

// commit registra una operación en el segmento activo, espera el fsync de su grupo y encola su cambio.
func (s *Store) commit(prepare func() (record, []byte, error)) (record, error) {
	s.mu.Lock()
	if err := s.usable(); err != nil {
		s.mu.Unlock()
		return record{}, err
	}
	rec, data, err := prepare()
	if err != nil {
		s.mu.Unlock()
		return record{}, err
	}
	key, off, err := s.appendLocked(&rec, data)
	if err != nil {
		s.mu.Unlock()
		return record{}, err
	}
	target := s.written
	s.qmu.Lock()
	s.inflight++
	s.qmu.Unlock()
	s.mu.Unlock()

	err = s.waitSync(target)
	if err == nil {
		s.enqueue(rec.ID, changeOf(rec, key, off))
	}
	s.qmu.Lock()
	s.inflight--
	if s.inflight == 0 {
		s.idle.Broadcast()
	}
	s.qmu.Unlock()
	if err != nil {
		return record{}, err
	}
	s.maintain()
	return rec, nil
}

// appendLocked anexa un registro al segmento activo con el próximo LSN del nodo (rota el segmento si no cabe).
func (s *Store) appendLocked(rec *record, data []byte) (fileKey, int64, error) {
	size := int64(recordHeader + len(data))
	if size > s.opts.SegmentSize-fileHeader {
		return fileKey{}, 0, ErrTooLarge
	}
	rec.LSN = s.ns.NextLSN
	s.ns.NextLSN++
	rec.Node = s.opts.Node
	buf := encodeRecord(*rec, data)
	rec.Length, rec.DataCRC = uint32(len(data)), checksum(data)
	if s.segEnd+size > s.opts.SegmentSize {
		if err := s.rotateLocked(); err != nil {
			return fileKey{}, 0, err
		}
	}
	off := s.segEnd
	if _, err := s.seg.WriteAt(buf, off); err != nil {
		s.fail(err)
		return fileKey{}, 0, err
	}
	s.posMu.Lock()
	s.segEnd += size
	s.written += size
	s.posMu.Unlock()
	return fileKey{node: s.opts.Node, num: s.ns.Segment}, off, nil
}

// rotateLocked sella el segmento activo (fsync) y abre el siguiente.
func (s *Store) rotateLocked() error {
	if err := s.seg.Sync(); err != nil {
		s.fail(err)
		return err
	}
	if err := s.newSegment(s.ns.Segment + 1); err != nil {
		s.fail(err)
		return err
	}
	return nil
}

// waitSync espera a que lo escrito hasta target sea durable: el primero que llega hace un fsync que cubre a todos los
// que escribieron antes (group commit). Un segmento sellado ya hizo su fsync al rotar.
func (s *Store) waitSync(target int64) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.synced >= target {
		return nil
	}
	s.posMu.Lock()
	f, upto := s.seg, s.written
	s.posMu.Unlock()
	if err := f.Sync(); err != nil {
		s.fail(err)
		return err
	}
	s.synced = upto
	return nil
}

// maintain ejecuta la cola si llegó a su tope y hace un checkpoint cada CheckpointBytes de segmento.
func (s *Store) maintain() {
	if s.queued() >= s.opts.QueueMax {
		s.flush()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.written-s.ckptAt >= s.opts.CheckpointBytes {
		s.checkpointLocked()
	}
}

// waitIdle espera a que no quede ninguna operación entre su escritura y su encolado.
func (s *Store) waitIdle() {
	s.qmu.Lock()
	for s.inflight > 0 {
		s.idle.Wait()
	}
	s.qmu.Unlock()
}

// checkpointLocked ejecuta la cola, hace fsync de refs y de states y guarda el NodeState con Applied = el final del
// segmento activo: Open relee desde ahí.
func (s *Store) checkpointLocked() error {
	s.waitIdle()
	if err := s.flush(); err != nil {
		return err
	}
	return s.saveLocked()
}

// saveLocked hace fsync de refs, states y el segmento y guarda el NodeState; la cola tiene que estar vacía.
func (s *Store) saveLocked() error {
	if s.ns.State != noBlock {
		used := uint32(s.ns.NextID - blockStart(s.ns.State))
		if err := s.states.write(s.ns.State, block{Status: stateOpen, Node: s.opts.Node, Count: used}); err != nil {
			s.fail(err)
			return err
		}
	}
	for _, f := range []*os.File{s.refs.f, s.states.f, s.seg} {
		if err := f.Sync(); err != nil {
			s.fail(err)
			return err
		}
	}
	s.ns.AppliedSeg, s.ns.AppliedOff = s.ns.Segment, uint32(s.segEnd)
	if err := saveNodeState(s.nodeFile, &s.ns); err != nil {
		s.fail(err)
		return err
	}
	s.ckptAt = s.written
	return nil
}

// close hace el último checkpoint, cierra los archivos y suelta los candados.
func (s *Store) close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.closed = true
	s.shut.Store(true)
	s.mu.Unlock()
	s.bg.Wait()

	s.mu.Lock()
	var err error
	if s.failed.Load() == nil {
		err = s.checkpointLocked()
	}
	s.mu.Unlock()
	s.release()
	return err
}

// release cierra todo lo abierto, sin checkpoint.
func (s *Store) release() {
	s.closeFiles()
	if s.refs != nil {
		s.refs.Close()
	}
	if s.states != nil {
		s.states.f.Close()
	}
	if s.nodeFile != nil {
		s.nodeFile.Close()
	}
	if s.storeLock != nil {
		s.storeLock.Close()
	}
}

// exclusive toma el store para Compact o Recover: ningún otro nodo abierto; devuelve cómo soltarlo.
func (s *Store) exclusive() (func(), error) {
	if err := lockTry(s.storeLock, true); err != nil {
		lockWait(s.storeLock, false)
		if errors.Is(err, errWouldBlock) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { lockWait(s.storeLock, false) }, nil
}
