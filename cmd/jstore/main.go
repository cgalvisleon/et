// Ejemplo de jstore (v4) con et.Json: Open, Insert, InsertMany, Update, Delete, Batch, UpdateIf, Exists, Len, Empty,
// Read, ReadMany, ReadFrom, índices (CreateIndex, Find, Range, Count, DropIndex), ReadOps y Retain, Compact, Doctor y Close;
// al final el motor (OpenEngine): dos stores con un solo Op y un Batch entre ellos.
//
// Insert y Update reciben el et.Json y lo guardan como JSON; Read y ReadFrom devuelven esos bytes, que et.ToJson lee.
//
//	go run ./cmd/jstore              # en un directorio temporal que se borra al final
//	go run ./cmd/jstore -dir ./data  # en ./data, que queda para mirarlo
//	go run ./cmd/jstore -assets      # carga js_assets.assets de josephine en el store js_asset (assets.go)
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jstore"
)

func main() {
	dir := flag.String("dir", "", "directorio del store (vacío = uno temporal)")
	assets := flag.Bool("assets", false, "carga una tabla de PostgreSQL en un store y mide la escritura")
	dbName := flag.String("db", "josephine", "base de PostgreSQL de -assets")
	schema := flag.String("schema", "js_assets", "esquema de la tabla de -assets")
	table := flag.String("table", "assets", "tabla de -assets")
	model := flag.String("model", "js_asset", "nombre del store de -assets")
	workers := flag.Int("workers", 256, "escritores concurrentes de -assets")
	page := flag.Int("page", 1000, "bloques de disco (8 KB) por consulta de -assets")
	target := flag.String("target", "jstore", "destino de -assets: jstore o postgres")
	pgDB := flag.String("pgdb", "jstore_bench", "base destino de -target postgres")
	pgConns := flag.Int("pgconns", 80, "conexiones de -target postgres")
	source := flag.String("source", "", "-assets lee las filas de este archivo (JSON por línea, .gz) en lugar de la tabla")
	export := flag.String("export", "", "escribe la tabla de -db/-schema/-table en este archivo (JSON por línea, .gz) y termina")
	preloadAll := flag.Bool("preload", true, "-assets lee toda la tabla a memoria antes de medir la escritura")
	many := flag.Int("many", 1, "filas por llamada de -assets: 1 = Insert, más = InsertMany")
	flag.Parse()

	if *export != "" {
		runExport(assetsConfig{DB: *dbName, Schema: *schema, Table: *table, Page: *page}, *export)
		return
	}
	if *assets {
		runAssets(assetsConfig{Dir: *dir, DB: *dbName, Schema: *schema, Table: *table, Model: *model, Workers: *workers, Page: *page,
			Target: *target, PgDB: *pgDB, PgConns: *pgConns, Preload: *preloadAll, Source: *source, Many: *many})
		return
	}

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

	// Índices: un ordenado por edad, uno único por nombre y un bitmap por ciudad; los que existen se llenan en línea.
	check(s.CreateIndex(jstore.IndexDef{Name: "age", Fields: []string{"age"}, Kind: jstore.IndexSorted}))
	check(s.CreateIndex(jstore.IndexDef{Name: "name", Fields: []string{"name"}, Kind: jstore.IndexSorted, Unique: true}))
	check(s.CreateIndex(jstore.IndexDef{Name: "city", Fields: []string{"city"}, Kind: jstore.IndexBitmap}))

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

	// InsertMany guarda varios en un solo comando y un solo fsync, todo o nada; los ids son consecutivos.
	more, err := s.InsertMany([]any{
		et.Json{"name": "Gina", "age": 33, "city": "Cali"},
		et.Json{"name": "Hugo", "age": 41, "city": "Bogotá"},
	})
	check(err)
	fmt.Println("guardados con InsertMany:", more)
	_, err = s.InsertMany([]any{et.Json{"name": "Iris", "age": 20, "city": "Neiva"}, et.Json{"name": "Gina", "age": 50, "city": "Ibagué"}})
	fmt.Println("InsertMany con otra Gina (no entra ninguno):", err)

	// Update escribe una versión nueva; Delete copia el registro al .recycle y lo marca eliminado.
	beto := people[1].Clone()
	beto.Set("name", "Beto Pérez")
	beto.Set("age", 46)
	check(s.Update(ids[1], beto))
	check(s.Delete(ids[2]))

	// Los índices siguen a Update y Delete; el único rechaza un nombre repetido.
	_, err = s.Insert(et.Json{"name": "Ana", "age": 60, "city": "Tunja"})
	fmt.Println("Insert de otra Ana:", err)
	found, err := s.Find("name", "Beto Pérez", 10)
	check(err)
	fmt.Println("Find name = Beto Pérez:", found)
	between, next, err := s.Range("age", 30, 46, 10, nil)
	check(err)
	fmt.Println("Range age 30..46:", between, "cursor siguiente:", next)
	inCali, err := s.Count("city", "Cali")
	check(err)
	fmt.Println("Count city = Cali:", inCali)
	fmt.Println("Indexes:", s.Indexes())

	// Batch escribe varias ops en un solo comando, todo o nada: aquí Elena cambia de ciudad, Dario se va y llega Jaime.
	// Con IfOp, la op solo entra si el registro sigue en el Op que se leyó (control optimista).
	elena, err := s.Read(ids[4])
	check(err)
	joined, err := s.Batch([]jstore.BatchOp{
		{Kind: jstore.KindUpdate, ID: ids[4], Data: et.Json{"name": "Elena", "age": 39, "city": "Bogotá"}, IfOp: elena.Op},
		{Kind: jstore.KindDelete, ID: ids[3]},
		{Kind: jstore.KindInsert, Data: et.Json{"name": "Jaime", "age": 27, "city": "Cali"}},
	})
	check(err)
	fmt.Println("Batch: Insert dio", joined)
	_, err = s.Batch([]jstore.BatchOp{
		{Kind: jstore.KindInsert, Data: et.Json{"name": "Karen", "age": 30, "city": "Cali"}},
		{Kind: jstore.KindUpdate, ID: ids[4], Data: et.Json{"name": "Elena", "age": 40}, IfOp: elena.Op},
	})
	fmt.Println("Batch con el Op viejo de Elena (no entra ninguna):", err)

	// UpdateIf: leer, decidir y escribir; si otro escribió entre medio responde ErrConflict y se reintenta.
	for {
		r, err := s.Read(more[0])
		check(err)
		gina, err := et.ToJson(string(r.Data))
		check(err)
		gina.Set("age", gina.Int("age")+1)
		if err = s.UpdateIf(more[0], gina, r.Op); err == nil {
			fmt.Println("UpdateIf: Gina cumple", gina.Int("age"))
			break
		}
		if !errors.Is(err, jstore.ErrConflict) {
			check(err)
		}
	}

	ok, err := s.Exists(ids[2])
	check(err)
	fmt.Println("¿existe Carla tras Delete?", ok, "- activos (Len):", s.Len(), "vacío:", s.Empty())
	r, err := s.Read(ids[1])
	check(err)
	print("Read(1)", []jstore.Record{r})

	// ReadMany lee varios ids en el orden pedido; uno eliminado o que no existe llega con Status Deleted y sin datos.
	recs, err := s.ReadMany([]jstore.ID{more[1], ids[0], ids[2], 999})
	check(err)
	for _, r := range recs {
		if r.Status == jstore.Deleted {
			fmt.Printf("ReadMany: %d no está\n", r.ID)
			continue
		}
		print("ReadMany", []jstore.Record{r})
	}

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

	// ReadOps da los cambios en orden de Op para replicar (nunca corta un InsertMany o un Batch); next es desde dónde
	// seguir. Retain(op) pide a Compact conservar los cambios desde op: aquí la réplica va por la mitad.
	changes, nextOp, err := s.ReadOps(0, 100)
	check(err)
	kinds := map[uint8]string{jstore.KindInsert: "insert", jstore.KindUpdate: "update", jstore.KindDelete: "delete"}
	for _, c := range changes {
		fmt.Printf("ReadOps: Op %d %s id %d more=%v\n", c.Op, kinds[c.Kind], c.ID, c.More)
	}
	half := changes[len(changes)/2].Op
	check(s.Retain(half))

	// Compact(true) deja solo la última versión de cada id y descarta los eliminados, salvo lo que retiene Retain.
	check(s.Compact(true))
	rows, _, err := s.ReadFrom(0, 100)
	check(err)
	print("activos tras Compact(true)", rows)
	kept, _, err := s.ReadOps(half, 100)
	check(err)
	fmt.Printf("tras Compact con Retain(%d): ReadOps(%d) sigue dando %d cambios; Gone = %d; next era %d\n", half, half, len(kept), s.Gone(), nextOp)
	check(s.Retain(0))
	check(s.Compact(true))
	_, _, err = s.ReadOps(half, 100)
	fmt.Println("sin Retain, tras otro Compact, ReadOps desde", half, "→", err)
	check(s.Close())

	// Doctor rehace el .ref, el .state y los índices desde los .segment, con el store cerrado.
	check(jstore.Doctor(opts))

	// Al reabrir, el store sigue con el próximo id.
	s, err = jstore.Open(opts)
	check(err)
	id, err := s.Insert(et.Json{"name": "Fabio", "age": 24, "city": "Manizales"})
	check(err)
	fmt.Println("al reabrir, el próximo id es", id)
	young, _, err := s.Range("age", nil, 30, 10, nil)
	check(err)
	fmt.Println("al reabrir, Range age ..30:", young)
	check(s.DropIndex("city"))
	fmt.Println("tras DropIndex(city):", s.Indexes())
	check(s.Close())

	engine(filepath.Join(*dir, "engine"))
}

// engine muestra el motor: dos stores con un solo Op y un Batch entre ellos, todo o nada, con un solo fsync.
func engine(dir string) {
	e, err := jstore.OpenEngine(jstore.EngineOptions{Dir: dir})
	check(err)
	accounts, err := e.Open("accounts")
	check(err)
	moves, err := e.Open("moves")
	check(err)
	ana, err := accounts.Insert(et.Json{"name": "Ana", "balance": 100})
	check(err)
	beto, err := accounts.Insert(et.Json{"name": "Beto", "balance": 20})
	check(err)

	// una transferencia: dos Update con IfOp en accounts y un Insert en moves, en un solo comando del motor
	recs, err := e.ReadMany([]jstore.Key{{Store: accounts, ID: ana}, {Store: accounts, ID: beto}})
	check(err)
	ids, err := e.Batch([]jstore.EngineOp{
		{Store: accounts, Kind: jstore.KindUpdate, ID: ana, Data: et.Json{"name": "Ana", "balance": 70}, IfOp: recs[0].Op},
		{Store: accounts, Kind: jstore.KindUpdate, ID: beto, Data: et.Json{"name": "Beto", "balance": 50}, IfOp: recs[1].Op},
		{Store: moves, Kind: jstore.KindInsert, Data: et.Json{"from": ana, "to": beto, "amount": 30}},
	})
	check(err)
	fmt.Println("motor: Batch entre accounts y moves, Insert dio", ids, "- stores:", e.Stores(), "- Len:", e.Lens())

	// ReadOps del motor: los cambios de todos los stores en orden del Op común
	changes, _, err := e.ReadOps(0, 100)
	check(err)
	for _, c := range changes {
		fmt.Printf("motor ReadOps: Op %d %s id %d more=%v\n", c.Op, c.Store, c.ID, c.More)
	}
	check(e.Close())
}

// print lee cada registro como et.Json y lo imprime.
func print(label string, recs []jstore.Record) {
	fmt.Printf("%s:\n", label)
	for _, r := range recs {
		person, err := et.ToJson(string(r.Data))
		check(err)
		fmt.Printf("  %d op%d %-11s %2d años  %s\n", r.ID, r.Op, person.Str("name"), person.Int("age"), person.Str("city"))
	}
}

// check termina el ejemplo ante un error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
