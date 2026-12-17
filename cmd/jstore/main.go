// Ejemplo de jstore (v4) con et.Json: Open, Insert, Update, Delete, Exists, Read, ReadFrom, Compact, Doctor y Close.
//
// Insert y Update reciben el et.Json y lo guardan como JSON; Read y ReadFrom devuelven esos bytes, que et.ToJson lee.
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
	opts := jstore.Options{Dir: *dir, Model: "people", Version: 1}

	s, err := jstore.Open(opts)
	check(err)

	// Insert guarda el et.Json como JSON y responde el id que le dio el store.
	people := []et.Json{
		{"name": "Ana", "age": 31, "city": "Bogotá"},
		{"name": "Beto", "age": 45, "city": "Cali"},
		{"name": "Carla", "age": 28, "city": "Medellín"},
		{"name": "Dario", "age": 52, "city": "Pasto"},
		{"name": "Elena", "age": 39, "city": "Cartagena"},
	}
	ids := []jstore.ID{}
	for _, person := range people {
		id, err := s.Insert(person)
		check(err)
		ids = append(ids, id)
	}
	fmt.Println("guardados con Insert:", ids)

	// Update escribe una versión nueva; Delete copia el registro al .recycle y lo marca eliminado.
	beto := people[1].Clone()
	beto.Set("name", "Beto Pérez")
	beto.Set("age", 46)
	check(s.Update(ids[1], beto))
	check(s.Delete(ids[2]))

	ok, err := s.Exists(ids[2])
	check(err)
	fmt.Println("¿existe Carla tras Delete?", ok)
	r, err := s.Read(ids[1])
	check(err)
	print("Read(1)", []jstore.Record{r})

	// ReadFrom lee páginas de activos desde un id; next es el from de la siguiente (0 = no hay más).
	from := jstore.ID(0)
	for page := 1; ; page++ {
		rows, next, err := s.ReadFrom(from, 2)
		check(err)
		print(fmt.Sprintf("ReadFrom página %d", page), rows)
		if next == 0 {
			break
		}
		from = next
	}

	// Compact(true) deja solo la última versión de cada id y descarta los eliminados.
	check(s.Compact(true))
	rows, _, err := s.ReadFrom(0, 100)
	check(err)
	print("activos tras Compact(true)", rows)
	check(s.Close())

	// Doctor rehace el .ref y el .state desde los .segment, con el store cerrado.
	check(jstore.Doctor(opts))

	// Al reabrir, el store sigue con el próximo id.
	s, err = jstore.Open(opts)
	check(err)
	id, err := s.Insert(et.Json{"name": "Fabio", "age": 24, "city": "Manizales"})
	check(err)
	fmt.Println("al reabrir, el próximo id es", id)
	check(s.Close())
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
