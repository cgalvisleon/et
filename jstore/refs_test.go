package jstore

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func ref(n uint32) Ref {
	return Ref{Version: n, Segment: n + 1, Offset: n * 100, Length: n * 10, CRC: n * 7, Node: uint16(n), Status: Active, File: FileSegment}
}

func TestRefs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "refs")
	r, err := OpenRefs(path)
	if err != nil {
		t.Fatal(err)
	}

	// Put ciego de 3 refs continuos desde el id 10.
	if err := r.Put(10, ref(1), ref(2), ref(3)); err != nil {
		t.Fatal(err)
	}

	// Get de 5 desde el 9: el 9 y el 13 no existen.
	got, err := r.Get(9, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != 10 || got[2].ID != 12 || got[1].Ref != ref(2) {
		t.Fatalf("Get = %+v", got)
	}

	// Un hueco antes de lo escrito no existe.
	if got, _ := r.Get(0, 10); len(got) != 0 {
		t.Fatalf("huecos = %+v", got)
	}

	// Reescribir a ciegas el 12.
	if err := r.Put(12, ref(9)); err != nil {
		t.Fatal(err)
	}
	r.Close()

	// Al reabrir queda lo escrito.
	r, err = OpenRefs(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, _ = r.Get(10, 3)
	if len(got) != 3 || got[1].Ref != ref(2) || got[2].Ref != ref(9) {
		t.Fatalf("al reabrir = %+v", got)
	}

	// Límites.
	if _, err := r.Get(0, 0); !errors.Is(err, ErrCount) {
		t.Fatalf("Get n = 0: %v", err)
	}
	if err := r.Put(0); !errors.Is(err, ErrCount) {
		t.Fatalf("Put vacío: %v", err)
	}
	if _, err := r.Get(maxID+1, 1); !errors.Is(err, ErrID) {
		t.Fatalf("id fuera de rango: %v", err)
	}
}

func TestPageLayout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "refs")
	r, err := OpenRefs(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if PerPage != 682 || pageHeader+PerPage*EntrySize != PageSize {
		t.Fatalf("PerPage = %d", PerPage)
	}
	if offsetOf(681) != pageHeader+681*EntrySize || offsetOf(682) != PageSize+pageHeader {
		t.Fatalf("offsets %d %d", offsetOf(681), offsetOf(682))
	}

	// Un Put que cruza de la página 0 a la 1 es un solo pwrite con el encabezado de la página 1.
	if err := r.Put(680, ref(1), ref(2), ref(3), ref(4)); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(680, 4)
	if err != nil || len(got) != 4 || got[3].ID != 683 || got[3].Ref != ref(4) {
		t.Fatalf("Get que cruza = %+v, %v", got, err)
	}
	raw, _ := os.ReadFile(path)
	if page := binary.BigEndian.Uint64(raw[PageSize:]); page != 1 {
		t.Fatalf("encabezado de la página 1 = %d", page)
	}
}
