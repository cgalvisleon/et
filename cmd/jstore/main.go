// Ejemplo de jstore con et.Json: Open, Put, Set, Remove, Restore, Get, Read, Compact, Recover y Close.
//
// Put y Set reciben el et.Json y lo guardan como JSON; Get y Read devuelven esos bytes, que et.ToJson lee.
//
//	go run ./cmd/jstore              # en un directorio temporal que se borra al final
//	go run ./cmd/jstore -dir ./data  # en ./data, que queda para mirarlo
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jstore"
)

func main() {
	dir := flag.String("dir", "", "directorio del store (vacío = uno temporal)")
	flag.Parse()

	if *dir == "" {
		tmp, err := os.MkdirTemp("", "jstore-")
		check(err)
		defer os.RemoveAll(tmp)
		*dir = tmp
	}
	fmt.Println("directorio:", *dir)

	// Refs, segmentos y backup en el mismo directorio; este proceso es el nodo de escritura 0.
	s, err := jstore.Open(jstore.Options{RefsDir: *dir, Node: 0, Version: 1})
	check(err)

	// Put es ciego: guarda el et.Json como JSON y responde el id asignado.
	people := []et.Json{
		{"name": "Ana", "age": 31, "city": "Bogotá"},
		{"name": "Beto", "age": 45, "city": "Cali"},
		{"name": "Carla", "age": 28, "city": "Medellín"},
		{"name": "Dario", "age": 52, "city": "Pasto"},
		{"name": "Elena", "age": 39, "city": "Cartagena"},
	}
	ids := []jstore.ID{}
	for _, person := range people {
		id, err := s.Put(person)
		check(err)
		ids = append(ids, id)
	}
	fmt.Println("guardados con Put:", ids)

	// Set crea una versión nueva en el segmento; Remove marca el id como eliminado.
	beto := people[1].Clone()
	beto.Set("name", "Beto Pérez")
	beto.Set("age", 46)
	check(s.Set(ids[1], beto))
	check(s.Remove(ids[2]))

	show(s, "activos", ids[0], len(ids), jstore.Active)
	show(s, "eliminados", ids[0], len(ids), jstore.Deleted)

	// Restore vuelve a activo un eliminado.
	check(s.Restore(ids[2]))
	show(s, "después de Restore", ids[0], len(ids), jstore.Active)

	// Read recorre los activos en orden: offset es la posición del primero (0 = el primer registro), rows cuántos.
	recs, err := s.Read(1, 2, 0)
	check(err)
	print("Read(offset 1, rows 2)", recs)
	recs, err = s.Read(0, 0, 0)
	check(err)
	print("Read(offset 0): todos", recs)

	// Compact(true) deja solo la última versión de cada id y manda los eliminados al backup.
	check(s.Remove(ids[4]))
	check(s.Compact(true))
	show(s, "eliminados tras Compact(true)", ids[0], len(ids), jstore.Deleted)

	// Recover rehace refs leyendo todos los segmentos y backups.
	check(s.Recover())
	show(s, "activos tras Recover", ids[0], len(ids), jstore.Active)

	check(s.Close())

	// Al reabrir, el nodo sigue con el próximo id.
	s, err = jstore.Open(jstore.Options{RefsDir: *dir, Node: 0, Version: 1})
	check(err)
	id, err := s.Put(et.Json{"name": "Fabio", "age": 24, "city": "Manizales"})
	check(err)
	fmt.Println("al reabrir, el próximo id es", id)
	check(s.Close())
}

// show lee n ids desde id con ese status y los imprime.
func show(s *jstore.Store, label string, id jstore.ID, n int, status int8) {
	recs, err := s.Get(id, n, status)
	check(err)
	print(label, recs)
}

// print lee cada registro como et.Json y lo imprime.
func print(label string, recs []jstore.Record) {
	fmt.Printf("%s:\n", label)
	for _, r := range recs {
		person, err := et.ToJson(string(r.Data))
		check(err)
		fmt.Printf("  %d v%d %-11s %2d años  %s\n", r.ID, r.Version, person.Str("name"), person.Int("age"), person.Str("city"))
	}
}

// check termina el ejemplo ante un error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
