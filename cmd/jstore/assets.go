package main

// Carga de una tabla de PostgreSQL en un store de jstore, midiendo los tiempos de escritura.
//
//	go run ./cmd/jstore -assets                     # josephine, js_assets.assets → store js_asset en ./data/js_asset (se conserva)
//	go run ./cmd/jstore -assets -dir ./data -workers 64 -page 500
//	go run ./cmd/jstore -assets -target postgres    # las mismas filas a PostgreSQL, para comparar
//	go run ./cmd/jstore -export assets.jsonl.gz     # la tabla a un archivo, una fila JSON por línea
//	go run ./cmd/jstore -assets -source assets.jsonl.gz   # carga desde ese archivo, sin la base de origen
//	go run ./cmd/jstore -assets -source assets.jsonl.gz -workers 1 -many 1000   # 1.000 filas por InsertMany
//
// Con -target postgres cada fila es un INSERT confirmado (autocommit) en la tabla public.<model>
// (id bigserial, data jsonb) de la base -pgdb (jstore_bench), que se crea si falta; la tabla se
// borra y se crea de nuevo en cada corrida. Los escritores comparten -pgconns conexiones.
//
// La conexión usa DB_HOST, DB_PORT, DB_USER y DB_PASSWORD del .env de et; la base la da -db.
// Un lector trae la tabla por rangos de bloques de disco (ctid) (cada fila como JSON) y varios escritores las guardan
// con Insert; el tiempo de escritura se mide aparte del de lectura.

import (
	"bufio"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/jsql"
	_ "github.com/cgalvisleon/et/jsql/drivers/postgres"
	"github.com/cgalvisleon/et/jstore"
	"github.com/lib/pq"
)

// assetsConfig son los parámetros de la carga.
type assetsConfig struct {
	Dir     string
	DB      string
	Schema  string
	Table   string
	Model   string
	Workers int
	Page    int
	Target  string // jstore o postgres
	PgDB    string // base destino de -target postgres
	PgConns int    // conexiones de -target postgres
	Preload bool   // lee toda la tabla a memoria antes de escribir, para medir solo la escritura
	Source  string // archivo de filas JSON (una por línea, .gz opcional) en lugar de la tabla
	Many    int    // filas por llamada: 1 = Insert, más = InsertMany (en postgres, un INSERT por fila igual)
}

// sink es el destino de la carga: guarda una o varias filas por llamada y cierra.
type sink struct {
	name   string
	insert func(datas [][]byte) error
	close  func() error
}

// assetsStats acumula los tiempos de la carga.
type assetsStats struct {
	rows      atomic.Int64
	bytes     atomic.Int64
	readTime  time.Duration // suma de las consultas de páginas
	writeFrom time.Time     // inicio del primer Insert
	writeTo   time.Time     // fin del último Insert
	closeTime time.Duration // Close: en jstore, fsync final de datos y .ref
	latency   []time.Duration
}

var identifier = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// runAssets copia la tabla cfg.Schema.cfg.Table de la base cfg.DB al store cfg.Model e imprime los tiempos.
// @param cfg assetsConfig
func runAssets(cfg assetsConfig) {
	if !identifier.MatchString(cfg.Schema) || !identifier.MatchString(cfg.Table) {
		check(fmt.Errorf("esquema o tabla no válidos: %s.%s", cfg.Schema, cfg.Table))
	}
	if cfg.Dir == "" {
		cfg.Dir = "data" // se conserva al terminar (data está en el .gitignore)
	}
	dir, err := filepath.Abs(cfg.Dir)
	check(err)
	cfg.Dir = dir

	read, origin := sourceOf(cfg)

	var out sink
	switch cfg.Target {
	case "jstore":
		out = jstoreSink(cfg)
	case "postgres":
		out = postgresSink(cfg)
	default:
		check(fmt.Errorf("destino no válido: %s (jstore o postgres)", cfg.Target))
	}

	cfg.Many = max(1, cfg.Many)
	fmt.Printf("origen %s → %s (%d escritores, %d filas por llamada)\n", origin, out.name, cfg.Workers, cfg.Many)

	stats := &assetsStats{}
	rows := make(chan []byte, cfg.Page)
	latencies := make([][]time.Duration, cfg.Workers)
	var first sync.Once
	var wg sync.WaitGroup
	for w := 0; w < cfg.Workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			batch := make([][]byte, 0, cfg.Many)
			put := func() {
				start := time.Now()
				check(out.insert(batch))
				latencies[w] = append(latencies[w], time.Since(start))
				stats.rows.Add(int64(len(batch)))
				for _, data := range batch {
					stats.bytes.Add(int64(len(data)))
				}
				batch = batch[:0]
			}
			for data := range rows {
				first.Do(func() {
					if stats.writeFrom.IsZero() {
						stats.writeFrom = time.Now()
					}
				})
				if batch = append(batch, data); len(batch) == cfg.Many {
					put()
				}
			}
			if len(batch) > 0 {
				put()
			}
		}(w)
	}

	if cfg.Preload {
		all := preload(read, cfg, stats)
		stats.writeFrom = time.Now()
		for _, data := range all {
			rows <- data
		}
	} else {
		read(stats, rows)
	}
	close(rows)
	wg.Wait()
	stats.writeTo = time.Now()

	start := time.Now()
	check(out.close())
	stats.closeTime = time.Since(start)

	for _, l := range latencies {
		stats.latency = append(stats.latency, l...)
	}
	stats.print()
}

// reader manda cada fila del origen, como JSON, al canal.
type reader func(stats *assetsStats, rows chan<- []byte)

// sourceOf da el lector del origen: el archivo cfg.Source o la tabla de PostgreSQL.
// @param cfg assetsConfig
// @return reader, string
func sourceOf(cfg assetsConfig) (reader, string) {
	if cfg.Source != "" {
		return func(stats *assetsStats, rows chan<- []byte) { readFile(cfg.Source, stats, rows) }, cfg.Source
	}
	db, err := jsql.LoadTo(cfg.DB)
	check(err)
	read := func(stats *assetsStats, rows chan<- []byte) {
		readTable(db, cfg, stats, rows)
		db.Close()
	}
	return read, fmt.Sprintf("%s.%s.%s (consultas de %d bloques)", cfg.DB, cfg.Schema, cfg.Table, cfg.Page)
}

// readFile lee un archivo de filas JSON, una por línea, comprimido con gzip si termina en .gz.
// @param path string, stats *assetsStats, rows chan<- []byte
func readFile(path string, stats *assetsStats, rows chan<- []byte) {
	start := time.Now()
	f, err := os.Open(path)
	check(err)
	defer f.Close()
	var in io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		check(err)
		defer gz.Close()
		in = gz
	}
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 1<<20), 64<<20)
	for lines.Scan() {
		rows <- slices.Clone(lines.Bytes())
	}
	check(lines.Err())
	stats.readTime += time.Since(start)
}

// runExport escribe la tabla cfg.Schema.cfg.Table en path, una fila JSON por línea (gzip si termina en .gz), para
// cargarla con -source en una máquina sin esa base.
// @param cfg assetsConfig, path string
func runExport(cfg assetsConfig, path string) {
	if !identifier.MatchString(cfg.Schema) || !identifier.MatchString(cfg.Table) {
		check(fmt.Errorf("esquema o tabla no válidos: %s.%s", cfg.Schema, cfg.Table))
	}
	read, origin := sourceOf(assetsConfig{DB: cfg.DB, Schema: cfg.Schema, Table: cfg.Table, Page: cfg.Page})
	f, err := os.Create(path)
	check(err)
	var out io.Writer = f
	var gz *gzip.Writer
	if strings.HasSuffix(path, ".gz") {
		gz = gzip.NewWriter(f)
		out = gz
	}
	buf := bufio.NewWriterSize(out, 1<<20)
	rows := make(chan []byte, cfg.Page)
	done := make(chan int)
	go func() {
		n := 0
		for data := range rows {
			buf.Write(data)
			buf.WriteByte('\n')
			n++
		}
		done <- n
	}()
	read(&assetsStats{}, rows)
	close(rows)
	n := <-done
	check(buf.Flush())
	if gz != nil {
		check(gz.Close())
	}
	check(f.Close())
	fmt.Printf("%d filas de %s en %s\n", n, origin, path)
}

// preload lee todo el origen a memoria antes de que empiece la escritura.
// @param read reader, cfg assetsConfig, stats *assetsStats
// @return [][]byte
func preload(read reader, cfg assetsConfig, stats *assetsStats) [][]byte {
	all := [][]byte{}
	rows := make(chan []byte, cfg.Page)
	done := make(chan struct{})
	go func() {
		for data := range rows {
			all = append(all, data)
		}
		close(done)
	}()
	read(stats, rows)
	close(rows)
	<-done
	fmt.Printf("  %d filas en memoria; empieza la escritura\n", len(all))
	return all
}

// jstoreSink abre el store cfg.Model en cfg.Dir: una fila con Insert, varias con InsertMany.
// @param cfg assetsConfig
// @return sink
func jstoreSink(cfg assetsConfig) sink {
	s, err := jstore.Open(jstore.Options{Dir: cfg.Dir, Model: cfg.Model, Version: 1})
	check(err)
	return sink{
		name: fmt.Sprintf("store jstore %s en %s", cfg.Model, cfg.Dir),
		insert: func(datas [][]byte) error {
			if len(datas) == 1 {
				_, err := s.Insert(datas[0])
				return err
			}
			many := make([]any, len(datas))
			for i, data := range datas {
				many[i] = data
			}
			_, err := s.InsertMany(many)
			return err
		},
		close: s.Close,
	}
}

// postgresSink crea la base cfg.PgDB si falta y la tabla public.<model> de nuevo, y escribe con un INSERT por fila.
// @param cfg assetsConfig
// @return sink
func postgresSink(cfg assetsConfig) sink {
	if !identifier.MatchString(cfg.PgDB) || !identifier.MatchString(cfg.Model) {
		check(fmt.Errorf("base o modelo no válidos: %s, %s", cfg.PgDB, cfg.Model))
	}
	admin := pgOpen("postgres")
	var found bool
	check(admin.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, cfg.PgDB).Scan(&found))
	if !found {
		_, err := admin.Exec("CREATE DATABASE " + pq.QuoteIdentifier(cfg.PgDB))
		check(err)
	}
	check(admin.Close())

	db := pgOpen(cfg.PgDB)
	db.SetMaxOpenConns(cfg.PgConns)
	db.SetMaxIdleConns(cfg.PgConns)
	table := "public." + pq.QuoteIdentifier(cfg.Model)
	_, err := db.Exec(fmt.Sprintf(`DROP TABLE IF EXISTS %s; CREATE TABLE %s (id BIGSERIAL PRIMARY KEY, data JSONB NOT NULL)`, table, table))
	check(err)
	insert, err := db.Prepare(fmt.Sprintf(`INSERT INTO %s (data) VALUES ($1) RETURNING id`, table))
	check(err)
	return sink{
		name: fmt.Sprintf("PostgreSQL %s.%s (%d conexiones)", cfg.PgDB, table, cfg.PgConns),
		insert: func(datas [][]byte) error {
			for _, data := range datas {
				var id int64
				if err := insert.QueryRow(string(data)).Scan(&id); err != nil {
					return err
				}
			}
			return nil
		},
		close: db.Close,
	}
}

// pgOpen abre la base name con DB_HOST, DB_PORT, DB_USER y DB_PASSWORD.
// @param name string
// @return *sql.DB
func pgOpen(name string) *sql.DB {
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(envar.GetStr("DB_USER", "postgres"), envar.GetStr("DB_PASSWORD", "")),
		Host:     fmt.Sprintf("%s:%d", envar.GetStr("DB_HOST", "localhost"), envar.GetInt("DB_PORT", 5432)),
		Path:     "/" + name,
		RawQuery: "sslmode=disable",
	}
	db, err := sql.Open("postgres", dsn.String())
	check(err)
	check(db.Ping())
	return db
}

// readTable lee la tabla por rangos de cfg.Page bloques de disco (Tid Range Scan: cada consulta lee solo sus
// bloques, sin ordenar) y manda cada fila, como JSON, al canal.
// @param db *jsql.DB, cfg assetsConfig, stats *assetsStats, rows chan<- []byte
func readTable(db *jsql.DB, cfg assetsConfig, stats *assetsStats, rows chan<- []byte) {
	size, err := db.Sql(fmt.Sprintf(`SELECT pg_relation_size('%s.%s') / current_setting('block_size')::bigint AS blocks`, cfg.Schema, cfg.Table))
	check(err)
	blocks := size.Result[0].Int("blocks")
	read := 0
	for from := 0; from < blocks; from += cfg.Page {
		// Dos columnas: con una sola, jsql toma el JSON como la fila y _data sería una columna de la tabla.
		query := fmt.Sprintf(`SELECT t.ctid::text AS _ctid, row_to_json(t)::text AS _data FROM %s.%s t
WHERE t.ctid >= '(%d,0)'::tid AND t.ctid < '(%d,0)'::tid`, cfg.Schema, cfg.Table, from, from+cfg.Page)
		start := time.Now()
		page, err := db.Sql(query)
		check(err)
		stats.readTime += time.Since(start)
		for _, row := range page.Result {
			data, err := rowData(row["_data"])
			check(err)
			rows <- data
		}
		read += page.Count
		fmt.Printf("  leídas %d filas (bloques %d de %d), escritas %d\n", read, min(from+cfg.Page, blocks), blocks, stats.rows.Load())
	}
}

// rowData da los bytes JSON de la fila, la entregue el driver como texto o ya leída como objeto.
// @param v any
// @return []byte, error
func rowData(v any) ([]byte, error) {
	switch d := v.(type) {
	case string:
		return []byte(d), nil
	case []byte:
		return d, nil
	case nil:
		return nil, fmt.Errorf("fila sin datos")
	}
	return json.Marshal(v)
}

// print muestra filas, volumen, tiempos y latencias de Insert.
func (s *assetsStats) print() {
	n := s.rows.Load()
	write := s.writeTo.Sub(s.writeFrom)
	if n == 0 {
		fmt.Println("la tabla no tiene filas")
		return
	}
	mb := float64(s.bytes.Load()) / (1 << 20)
	slices.Sort(s.latency)
	var sum time.Duration
	for _, l := range s.latency {
		sum += l
	}
	at := func(p float64) time.Duration { return s.latency[int(p*float64(len(s.latency)-1))] }

	fmt.Println("resultado:")
	fmt.Printf("  filas                 %d (%.1f MB, %.0f B por fila)\n", n, mb, float64(s.bytes.Load())/float64(n))
	fmt.Printf("  lectura del origen    %v\n", s.readTime.Round(time.Millisecond))
	fmt.Printf("  escritura (Insert)    %v → %.0f Insert/s, %.1f MB/s\n",
		write.Round(time.Millisecond), float64(n)/write.Seconds(), mb/write.Seconds())
	fmt.Printf("  Close                 %v\n", s.closeTime.Round(time.Millisecond))
	fmt.Printf("  escritura + Close     %v → %.0f Insert/s\n",
		(write + s.closeTime).Round(time.Millisecond), float64(n)/(write+s.closeTime).Seconds())
	fmt.Printf("  latencia por llamada  media %v · p50 %v · p99 %v · máx %v\n",
		(sum / time.Duration(len(s.latency))).Round(time.Microsecond), at(0.50).Round(time.Microsecond),
		at(0.99).Round(time.Microsecond), s.latency[len(s.latency)-1].Round(time.Microsecond))
}
