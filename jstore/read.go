package jstore

import (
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
			return Record{ID: id, Version: rec.Version, Status: ref.Status, Data: data}, nil
		}
	}
	return Record{}, ErrCorrupt
}

// readFrom lee una página de activos desde from, en orden de id: Ref por tramos, datos cercanos en un pread.
func (s *Store) readFrom(from ID, limit int) ([]Record, ID, error) {
	if s.closed.Load() {
		return nil, 0, ErrClosed
	}
	if limit <= 0 || limit > MaxCount {
		return nil, 0, ErrCount
	}
	end := ID(s.st.NextID.Load())
	rows := []Record{}
	var bytes int64
	for id := from; id < end; {
		n := int(min(ID(refSpan), end-id))
		refs, err := s.refs.get(id, n)
		if err != nil {
			return nil, 0, err
		}
		want := []ID{}
		for i, ref := range refs {
			if !ref.active() {
				continue
			}
			if len(rows)+len(want) == limit || (len(rows)+len(want) > 0 && bytes+int64(ref.Length) > pageBytes) {
				n = i
				break
			}
			want = append(want, id+ID(i))
			bytes += int64(ref.Length)
		}
		got, err := s.fetch(want, refs, id)
		if err != nil {
			return nil, 0, err
		}
		rows = append(rows, got...)
		id += ID(n)
		if id >= end {
			break
		}
		if len(rows) == limit || n < len(refs) {
			return rows, id, nil
		}
	}
	return rows, 0, nil
}

// fetch trae los registros de ids (sus Ref en refs desde base), agrupando los cercanos de un mismo archivo.
func (s *Store) fetch(ids []ID, refs []Ref, base ID) ([]Record, error) {
	order := slices.Clone(ids)
	slices.SortFunc(order, func(a, b ID) int {
		ra, rb := refs[a-base], refs[b-base]
		if ra.File != rb.File {
			return int(ra.File) - int(rb.File)
		}
		if ra.Segment != rb.Segment {
			return int(ra.Segment) - int(rb.Segment)
		}
		return int(ra.Offset) - int(rb.Offset)
	})
	found := make(map[ID]Record, len(ids))
	for i := 0; i < len(order); {
		first := refs[order[i]-base]
		j, last := i+1, int64(first.Offset)+size(nil)+int64(first.Length)
		for j < len(order) {
			r := refs[order[j]-base]
			if r.File != first.File || r.Segment != first.Segment || int64(r.Offset) > last+nearGap {
				break
			}
			last = max(last, int64(r.Offset)+size(nil)+int64(r.Length))
			j++
		}
		buf, err := s.span(first, last)
		for _, id := range order[i:j] {
			ref := refs[id-base]
			rec, data, cerr := record{}, []byte(nil), err
			if err == nil {
				at := int64(ref.Offset) - int64(first.Offset)
				rec, data, cerr = check(buf[at:at+size(nil)+int64(ref.Length)], ref)
			}
			if cerr != nil || rec.ID != id {
				r, err := s.read(id) // otra vez, solo: el Ref pudo cambiar
				if errors.Is(err, ErrNotFound) {
					continue
				}
				if err != nil {
					return nil, err
				}
				found[id] = r
				continue
			}
			found[id] = Record{ID: id, Version: rec.Version, Status: ref.Status, Data: slices.Clone(data)}
		}
		i = j
	}
	out := make([]Record, 0, len(found))
	for _, id := range ids {
		if r, ok := found[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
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
