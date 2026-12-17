package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// walHead es el encabezado del .wal de un lote (40 B): «JWAL», CRC de los bytes 8..39, Batch, FirstOp, Count,
// Segment y el Offset del .segment donde empieza el lote. Con Segment y Offset el lote se rehace en el mismo
// lugar: rehacerlo dos veces escribe lo mismo.
const walHead = 40

var errCrash = errors.New("caída simulada")

func walHeader(batch, firstOp uint64, count int, seg uint32, off int64) []byte {
	h := make([]byte, walHead)
	copy(h, "JWAL")
	binary.BigEndian.PutUint64(h[8:], batch)
	binary.BigEndian.PutUint64(h[16:], firstOp)
	binary.BigEndian.PutUint32(h[24:], uint32(count))
	binary.BigEndian.PutUint32(h[28:], seg)
	binary.BigEndian.PutUint64(h[32:], uint64(off))
	binary.BigEndian.PutUint32(h[4:], crc32.Checksum(h[8:], crcTable))
	return h
}

// recover deja el store listo al abrir: NextID desde el tope del .state, rehace los .wal que quedaron (en orden de
// lote) y asegura .segment y .ref antes de borrarlos. Un .wal roto es un lote que nunca se confirmó: se descarta.
func (s *store) recover() error {
	var b [8]byte
	if n, _ := s.state.ReadAt(b[:], 0); n == 8 {
		s.st.Limit = binary.BigEndian.Uint64(b[:])
		s.st.NextID = s.st.Limit
	}
	names, err := filepath.Glob(filepath.Join(s.dir, "wal", "*.wal"))
	if err != nil {
		return err
	}
	slices.SortFunc(names, func(a, b string) int { return int(batchOf(a) - batchOf(b)) })
	for _, name := range names {
		if err := s.replay(name); err != nil {
			return err
		}
	}
	info, err := s.seg.Stat()
	if err != nil {
		return err
	}
	s.st.Offset = info.Size()
	if err := syncAll(s.seg, s.ref); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.Remove(name); err != nil {
			return err
		}
	}
	s.settledAt, s.settledID = s.st.Offset, s.st.NextID
	return s.walDir.Sync()
}

func batchOf(name string) uint64 {
	n, _ := strconv.ParseUint(strings.TrimSuffix(filepath.Base(name)[len("m-0-"):], ".wal"), 10, 64)
	return n
}

// replay rehace un lote: cada registro en su lugar del .segment y su Ref; un .wal incompleto no se aplica.
func (s *store) replay(name string) error {
	buf, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	if len(buf) < walHead || string(buf[:4]) != "JWAL" || binary.BigEndian.Uint32(buf[4:]) != crc32.Checksum(buf[8:walHead], crcTable) {
		s.discarded++
		return nil
	}
	count := int(binary.BigEndian.Uint32(buf[24:]))
	seg, off := binary.BigEndian.Uint32(buf[28:]), int64(binary.BigEndian.Uint64(buf[32:]))
	type rec struct {
		id   uint64
		body []byte
	}
	recs := make([]rec, 0, count)
	for p := walHead; len(recs) < count; {
		if p+headSize > len(buf) {
			s.discarded++
			return nil
		}
		n := int(binary.BigEndian.Uint32(buf[p+16:]))
		if p+headSize+n > len(buf) || crc32.Checksum(buf[p+headSize:p+headSize+n], crcTable) != binary.BigEndian.Uint32(buf[p+20:]) {
			s.discarded++
			return nil
		}
		recs = append(recs, rec{binary.BigEndian.Uint64(buf[p:]), buf[p : p+headSize+n]})
		p += headSize + n
	}
	for _, r := range recs {
		if _, err := s.seg.WriteAt(r.body, off); err != nil {
			return err
		}
		if err := s.writeRefs(r.id, appendRef(nil, seg, uint32(off), r.body[headSize:])); err != nil {
			return err
		}
		off += int64(len(r.body))
		s.st.NextID = max(s.st.NextID, r.id+1)
	}
	s.replayed += count
	return nil
}

// cut simula un corte de luz en el peor caso: se pierde todo lo que no tuvo fsync (el .segment desde el último
// fsync y los Ref escritos después), quedan los .wal confirmados y un lote en vuelo deja un .wal a medias.
func (s *store) cut() error {
	if err := s.seg.Truncate(s.settledAt); err != nil {
		return err
	}
	zero := make([]byte, refSize)
	for id := s.settledID; id < s.st.NextID; id++ {
		if _, err := s.ref.WriteAt(zero, refOffset(id)); err != nil {
			return err
		}
	}
	torn := walHeader(s.st.Batch+1, s.st.NextOp+1, 3, s.st.Segment, s.st.Offset)
	torn = append(torn, appendRecord(nil, s.st.NextID, s.st.NextOp+1, bytes.Repeat([]byte{7}, 300))[:150]...)
	if err := os.WriteFile(filepath.Join(s.dir, "wal", fmt.Sprintf("m-0-%d.wal", s.st.Batch+1)), torn, 0o644); err != nil {
		return err
	}
	for _, f := range []*os.File{s.seg, s.ref, s.state, s.walDir} {
		f.Close()
	}
	return nil
}

// crashTest escribe con varios escritores, corta la luz, reabre y comprueba que cada Insert confirmado sigue ahí,
// con sus datos, y que los ids nuevos no reusan ninguno.
func crashTest(root string, rounds, writers, size int, block uint64, secs time.Duration) error {
	dir, err := os.MkdirTemp(root, "jstorev4-crash-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	acked := map[uint64]uint32{} // id → CRC de los datos confirmados
	var top uint64               // el mayor id confirmado + 1
	fmt.Printf("prueba de caída: %d caídas, %d escritores, registros de %d B, bloque de %d ids\n", rounds, writers, size, block)
	fmt.Printf("%5s %9s %9s %9s %9s %9s\n", "caída", "Insert", "rehechos", "rotos", "1er id", "verif.")
	for round := 1; round <= rounds; round++ {
		s, err := open(dir, noBuffer, block)
		if err != nil {
			return err
		}
		if round > 1 {
			if err := check(dir, acked); err != nil {
				return fmt.Errorf("caída %d, al reabrir: %w", round-1, err)
			}
		}
		replayed, discarded, first := s.replayed, s.discarded, s.st.NextID
		if first < top {
			return fmt.Errorf("caída %d: el store sigue en el id %d y ya se confirmó el %d", round, first, top-1)
		}
		var mu sync.Mutex
		var wg sync.WaitGroup
		start, n := time.Now(), 0
		stop := secs/2 + time.Duration(rand.Int64N(int64(secs)))
		for range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				data := make([]byte, size)
				for time.Since(start) < stop {
					for i := range data {
						data[i] = byte(rand.Uint32())
					}
					id, err := s.insert(data)
					if errors.Is(err, errCrash) {
						return
					}
					if err != nil {
						panic(err)
					}
					mu.Lock()
					if _, dup := acked[id]; dup {
						panic(fmt.Sprintf("id %d entregado dos veces", id))
					}
					acked[id], top, n = crc32.Checksum(data, crcTable), max(top, id+1), n+1
					mu.Unlock()
				}
			}()
		}
		time.Sleep(stop - time.Duration(rand.Int64N(int64(stop/4))))
		s.crashed.Store(true)
		wg.Wait()
		if err := s.cut(); err != nil {
			return err
		}
		fmt.Printf("%5d %9d %9d %9d %9d %9s\n", round, n, replayed, discarded, first, "ok")
	}
	s, err := open(dir, noBuffer, block)
	if err != nil {
		return err
	}
	fmt.Printf("final: rehechos %d, rotos %d; ", s.replayed, s.discarded)
	if err := s.close(); err != nil {
		return err
	}
	if err := check(dir, acked); err != nil {
		return err
	}
	fmt.Printf("%d Insert confirmados, todos con sus datos\n", len(acked))
	return nil
}

// check lee cada id confirmado por su Ref y compara id, largo y CRC de los datos.
func check(dir string, acked map[uint64]uint32) error {
	seg, err := os.ReadFile(filepath.Join(dir, "data/m-0-1.segment"))
	if err != nil {
		return err
	}
	refs, err := os.ReadFile(filepath.Join(dir, "refs/m.ref"))
	if err != nil {
		return err
	}
	for id, sum := range acked {
		at := refOffset(id)
		if at+refSize > int64(len(refs)) {
			return fmt.Errorf("id %d: sin Ref", id)
		}
		r := refs[at : at+refSize]
		off, n := binary.BigEndian.Uint32(r[8:]), binary.BigEndian.Uint32(r[12:])
		if r[23] != 1 || int64(off)+headSize+int64(n) > int64(len(seg)) {
			return fmt.Errorf("id %d: Ref vacío o fuera del .segment", id)
		}
		rec := seg[off:]
		if binary.BigEndian.Uint64(rec) != id || crc32.Checksum(rec[headSize:headSize+n], crcTable) != sum {
			return fmt.Errorf("id %d: los datos no son los confirmados", id)
		}
	}
	return nil
}
