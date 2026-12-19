package jstore

import (
	"cmp"
	"errors"
	"slices"
)

const (
	// refSpan es cuántos Ref lee ReadFrom de una vez: 24 KB.
	refSpan = 1_000
	// pageBytes es el tope de datos de una página de ReadFrom.
	pageBytes = 16 << 20
	// nearGap es la distancia hasta la que dos registros de un archivo se traen en el mismo pread.
	nearGap = 64 << 10
	// manyGap es la distancia hasta la que ReadMany junta dos registros de un archivo en un pread.
	manyGap = 4 << 10
	// spanBytes es el tope de un pread que junta registros cercanos (un registro más grande se lee solo).
	spanBytes = 1 << 20
	// refGap es la distancia entre dos ids hasta la que ReadMany lee sus Ref en un solo pread del .ref (1,5 KB).
	refGap = 64
)

// errMismatch: el registro no es el que dice su Ref (lo movió Compact o se está escribiendo): se relee el Ref.
var errMismatch = errors.New("jstore: el registro no coincide con su Ref")

// readAt lee el registro de un Ref y lo verifica: el id lo verifica quien llama.
func (s *Store) readAt(ref Ref) (record, []byte, error) {
	f, err := s.file(s.pathOf(ref), false)
	if err != nil {
		return record{}, nil, err
	}
	buf := make([]byte, recordHeader+int64(ref.Length))
	if _, err := f.ReadAt(buf, int64(ref.Offset)); err != nil {
		return record{}, nil, err
	}
	return check(buf, ref)
}

// check verifica que buf (encabezado y datos) sea el registro de ref.
func check(buf []byte, ref Ref) (record, []byte, error) {
	rec, ok := decodeHeader(buf)
	if !ok || rec.Length != ref.Length || rec.DataCRC != ref.CRC || int64(len(buf)) < size(nil)+int64(rec.Length) {
		return record{}, nil, errMismatch
	}
	data := buf[recordHeader : recordHeader+int64(rec.Length)]
	if checksum(data) != rec.DataCRC {
		return record{}, nil, errMismatch
	}
	return rec, data, nil
}

// exists dice si un id tiene un registro activo, mirando solo su Ref.
func (s *Store) exists(id ID) (bool, error) {
	if s.closed.Load() {
		return false, ErrClosed
	}
	if uint64(id) >= s.st.NextID.Load() {
		return false, nil
	}
	ref, err := s.refs.one(id)
	if err != nil {
		return false, err
	}
	return ref.active(), nil
}

// read lee el registro activo de un id, sin candados: si no coincide con su Ref, relee el Ref.
func (s *Store) read(id ID) (Record, error) {
	if s.closed.Load() {
		return Record{}, ErrClosed
	}
	if uint64(id) >= s.st.NextID.Load() {
		return Record{}, ErrNotFound
	}
	for range readRetries {
		ref, err := s.refs.one(id)
		if err != nil {
			return Record{}, err
		}
		if !ref.active() {
			return Record{}, ErrNotFound
		}
		rec, data, err := s.readAt(ref)
		if err == nil && rec.ID == id {
			return Record{ID: id, Op: rec.Op, Version: rec.Version, Status: ref.Status, Data: data}, nil
		}
	}
	return Record{}, ErrCorrupt
}

// readFrom lee una página de activos desde from, en orden de id: Ref por tramos, datos cercanos en un pread. No ve a
// medias un comando de varios registros: los Ref se leen dentro del seqlock (ver gate) y los registros después.
func (s *Store) readFrom(from ID, limit int) ([]Record, ID, error) {
	if s.closed.Load() {
		return nil, 0, ErrClosed
	}
	if limit <= 0 || limit > MaxCount {
		return nil, 0, ErrCount
	}
	var want []wanted
	var next ID
	recs, found, err := s.stableRead(func() (err error) {
		want, next, err = s.refsFrom(from, limit)
		return err
	}, &want, nearGap)
	if err != nil {
		return nil, 0, err
	}
	rows := make([]Record, 0, len(recs))
	for i, r := range recs {
		if found[i] {
			rows = append(rows, r)
		}
	}
	return rows, next, nil
}

/**
* refsFrom lee los Ref de la página de readFrom, por tramos de refSpan, sin leer registros.
* @param from ID
* @param limit int
* @return []wanted, ID, error: los activos en orden de id y el from de la página siguiente (0 = no hay más)
**/
func (s *Store) refsFrom(from ID, limit int) ([]wanted, ID, error) {
	end := ID(s.st.NextID.Load())
	want := []wanted{}
	var bytes int64
	for id := from; id < end; id += ID(refSpan) {
		refs, err := s.refs.get(id, int(min(ID(refSpan), end-id)))
		if err != nil {
			return nil, 0, err
		}
		for i, ref := range refs {
			if !ref.active() {
				continue
			}
			if len(want) == limit || (len(want) > 0 && bytes+int64(ref.Length) > pageBytes) {
				return want, id + ID(i), nil
			}
			want = append(want, wanted{id + ID(i), ref})
			bytes += int64(ref.Length)
		}
	}
	return want, 0, nil
}

/**
* stableRead lee los Ref con refs dentro del seqlock y después trae los registros sin él: un registro no cambia en su
* lugar, así que basta con que los Ref sean de un mismo momento. Si uno no coincide con su Ref (Compact lo movió o
* borró su archivo) repite todo con el seqlock tomado y deja que gather lo relea.
* @param refs func() error: llena *want
* @param want *[]wanted
* @param gap int64: la distancia de gather
* @return []Record, []bool, error: como gather
**/
func (s *Store) stableRead(refs func() error, want *[]wanted, gap int64) ([]Record, []bool, error) {
	if err := s.gate.stable(refs); err != nil {
		return nil, nil, err
	}
	recs, found, err := s.gather(*want, gap, true)
	if !errors.Is(err, errMismatch) {
		return recs, found, err
	}
	s.gate.mu.RLock()
	defer s.gate.mu.RUnlock()
	if err := refs(); err != nil {
		return nil, nil, err
	}
	return s.gather(*want, gap, false)
}

// wanted es un id por leer con el Ref que se leyó para él.
type wanted struct {
	id  ID
	ref Ref
}

/**
* gather trae los registros de want en el orden de want: los ordena por archivo y posición y trae en un solo pread los
* de un archivo que están a menos de gap, sin pasar de spanBytes por pread (salvo un registro más grande, solo).
* Verifica cada uno contra su Ref; si no coincide (Compact lo movió o cambió) lo lee de nuevo con read, o con strict
* responde errMismatch.
* @param want []wanted: Ref activos
* @param gap int64: nearGap (ReadFrom) o manyGap (ReadMany)
* @param strict bool: no releer; errMismatch si un registro no coincide
* @return []Record, []bool, error: found[i] false si el registro i ya no existe o fue eliminado
**/
func (s *Store) gather(want []wanted, gap int64, strict bool) ([]Record, []bool, error) {
	order := make([]int, len(want))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int {
		ra, rb := want[a].ref, want[b].ref
		if ra.File != rb.File {
			return int(ra.File) - int(rb.File)
		}
		if ra.Segment != rb.Segment {
			return cmp.Compare(ra.Segment, rb.Segment)
		}
		return cmp.Compare(ra.Offset, rb.Offset)
	})
	out, found := make([]Record, len(want)), make([]bool, len(want))
	for i := 0; i < len(order); {
		first := want[order[i]].ref
		j, last := i+1, int64(first.Offset)+size(nil)+int64(first.Length)
		for j < len(order) {
			r := want[order[j]].ref
			end := max(last, int64(r.Offset)+size(nil)+int64(r.Length))
			if r.File != first.File || r.Segment != first.Segment || int64(r.Offset) > last+gap || end-int64(first.Offset) > spanBytes {
				break
			}
			last = end
			j++
		}
		buf, err := s.span(first, last)
		for _, k := range order[i:j] {
			id, ref := want[k].id, want[k].ref
			rec, data, cerr := record{}, []byte(nil), err
			if err == nil {
				at := int64(ref.Offset) - int64(first.Offset)
				rec, data, cerr = check(buf[at:at+size(nil)+int64(ref.Length)], ref)
			}
			if (cerr != nil || rec.ID != id) && strict {
				return nil, nil, errMismatch
			}
			if cerr != nil || rec.ID != id {
				r, err := s.read(id) // otra vez, solo: el Ref pudo cambiar
				if errors.Is(err, ErrNotFound) {
					continue
				}
				if err != nil {
					return nil, nil, err
				}
				out[k], found[k] = r, true
				continue
			}
			out[k], found[k] = Record{ID: id, Op: rec.Op, Version: rec.Version, Status: ref.Status, Data: slices.Clone(data)}, true
		}
		i = j
	}
	return out, found, nil
}

/**
* readMany lee varios ids sin candados: lee sus Ref por tramos de ids cercanos, trae los registros con gather y
* responde en el orden pedido. No ve a medias un comando de varios registros: los Ref se leen dentro del seqlock.
* @param ids []ID: en cualquier orden, con repetidos
* @return []Record, error: uno por id pedido; el que no existe, es un hueco o está eliminado va con Status Deleted y
* Data nil; un repetido lleva su propia copia de Data
**/
func (s *Store) readMany(ids []ID) ([]Record, error) {
	if s.closed.Load() {
		return nil, ErrClosed
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > MaxCount {
		return nil, ErrCount
	}
	var want []wanted
	recs, found, err := s.stableRead(func() (err error) {
		want, err = s.refsOf(ids)
		return err
	}, &want, manyGap)
	if err != nil {
		return nil, err
	}
	return answer(ids, want, recs, found), nil
}

// answer arma la respuesta de ReadMany: uno por id pedido, en ese orden; el que no está va con Status Deleted y Data
// nil, y un repetido lleva su propia copia de Data.
func answer(ids []ID, want []wanted, recs []Record, found []bool) []Record {
	at := make(map[ID]int, len(want))
	for i, w := range want {
		if found[i] {
			at[w.id] = i
		}
	}
	out := make([]Record, len(ids))
	used := make(map[ID]bool, len(at))
	for i, id := range ids {
		k, ok := at[id]
		if !ok {
			out[i] = Record{ID: id, Status: Deleted}
			continue
		}
		out[i] = recs[k]
		if used[id] {
			out[i].Data = slices.Clone(recs[k].Data)
		}
		used[id] = true
	}
	return out
}

// refsOf lee los Ref activos de ids (ordenados y sin repetir) en un pread por tramo de ids cercanos.
func (s *Store) refsOf(ids []ID) ([]wanted, error) {
	end := ID(s.st.NextID.Load())
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	want := []wanted{}
	for i := 0; i < len(sorted) && sorted[i] < end; {
		j := i + 1
		for j < len(sorted) && sorted[j] < end && sorted[j]-sorted[j-1] <= refGap && sorted[j]-sorted[i] < refSpan {
			j++
		}
		refs, err := s.refs.get(sorted[i], int(sorted[j-1]-sorted[i])+1)
		if err != nil {
			return nil, err
		}
		for _, id := range sorted[i:j] {
			if ref := refs[id-sorted[i]]; ref.active() {
				want = append(want, wanted{id, ref})
			}
		}
		i = j
	}
	return want, nil
}

// span lee de un archivo desde el registro de first hasta end.
func (s *Store) span(first Ref, end int64) ([]byte, error) {
	f, err := s.file(s.pathOf(first), false)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, end-int64(first.Offset))
	if _, err := f.ReadAt(buf, int64(first.Offset)); err != nil {
		return nil, err
	}
	return buf, nil
}
