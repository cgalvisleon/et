package main

// Carga de una tabla de PostgreSQL en un store de jstore, midiendo los tiempos de escritura.
//
//	go run ./cmd/jstore -assets                     # josephine, ja_assets.assets → store js_asset
//	go run ./cmd/jstore -assets -dir ./data -workers 64 -page 5000
//
// La conexión usa DB_HOST, DB_PORT, DB_USER y DB_PASSWORD del .env de et; la base la da -db.
// Un lector trae páginas de la tabla por ctid (cada fila como JSON) y varios escritores las guardan
// con Insert; el tiempo de escritura se mide aparte del de lectura.

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cgalvisleon/et/jsql"
	_ "github.com/cgalvisleon/et/jsql/drivers/postgres"
	"github.com/cgalvisleon/et/jstore"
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
}

// assetsStats acumula los tiempos de la carga.
type assetsStats struct {
	rows      atomic.Int64
	bytes     atomic.Int64
	readTime  time.Duration // suma de las consultas de páginas
	writeFrom time.Time     // inicio del primer Insert
	writeTo   time.Time     // fin del último Insert
	closeTime time.Duration // Close: fsync final de datos y .ref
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
		tmp, err := os.MkdirTemp("", "jstore-assets-")
		check(err)
		defer os.RemoveAll(tmp)
		cfg.Dir = tmp
	}

	db, err := jsql.LoadTo(cfg.DB)
	check(err)
	defer db.Close()

	s, err := jstore.Open(jstore.Options{Dir: cfg.Dir, Model: cfg.Model, Version: 1})
	check(err)

	fmt.Printf("origen %s.%s.%s → store %s en %s (%d escritores, páginas de %d)\n",
		cfg.DB, cfg.Schema, cfg.Table, cfg.Model, cfg.Dir, cfg.Workers, cfg.Page)

	stats := &assetsStats{}
	rows := make(chan []byte, cfg.Page)
	latencies := make([][]time.Duration, cfg.Workers)
	var first sync.Once
	var wg sync.WaitGroup
	for w := 0; w < cfg.Workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for data := range rows {
				first.Do(func() { stats.writeFrom = time.Now() })
				start := time.Now()
				_, err := s.Insert(data)
				check(err)
				latencies[w] = append(latencies[w], time.Since(start))
				stats.rows.Add(1)
				stats.bytes.Add(int64(len(data)))
			}
		}(w)
	}

	readTable(db, cfg, stats, rows)
	close(rows)
	wg.Wait()
	stats.writeTo = time.Now()

	start := time.Now()
	check(s.Close())
	stats.closeTime = time.Since(start)

	for _, l := range latencies {
		stats.latency = append(stats.latency, l...)
	}
	stats.print()
}

// readTable lee la tabla por páginas ordenadas por ctid y manda cada fila, como JSON, al canal.
// @param db *jsql.DB, cfg assetsConfig, stats *assetsStats, rows chan<- []byte
func readTable(db *jsql.DB, cfg assetsConfig, stats *assetsStats, rows chan<- []byte) {
	query := fmt.Sprintf(`SELECT t.ctid::text AS _ctid, row_to_json(t)::text AS _data
FROM %s.%s t WHERE t.ctid > $1::tid ORDER BY t.ctid LIMIT %d`, cfg.Schema, cfg.Table, cfg.Page)

	last := "(0,0)"
	read := 0
	for {
		start := time.Now()
		page, err := db.Sql(query, last)
		check(err)
		stats.readTime += time.Since(start)
		if page.Count == 0 {
			return
		}
		for _, row := range page.Result {
			data, err := rowData(row["_data"])
			check(err)
			rows <- data
		}
		read += page.Count
		last = page.Result[page.Count-1].Str("_ctid")
		fmt.Printf("  leídas %d filas, escritas %d\n", read, stats.rows.Load())
		if page.Count < cfg.Page {
			return
		}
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
	fmt.Printf("  lectura en PostgreSQL %v\n", s.readTime.Round(time.Millisecond))
	fmt.Printf("  escritura (Insert)    %v → %.0f Insert/s, %.1f MB/s\n",
		write.Round(time.Millisecond), float64(n)/write.Seconds(), mb/write.Seconds())
	fmt.Printf("  Close (fsync final)   %v\n", s.closeTime.Round(time.Millisecond))
	fmt.Printf("  escritura + Close     %v → %.0f Insert/s\n",
		(write + s.closeTime).Round(time.Millisecond), float64(n)/(write+s.closeTime).Seconds())
	fmt.Printf("  latencia de Insert    media %v · p50 %v · p99 %v · máx %v\n",
		(sum / time.Duration(n)).Round(time.Microsecond), at(0.50).Round(time.Microsecond),
		at(0.99).Round(time.Microsecond), s.latency[len(s.latency)-1].Round(time.Microsecond))
}
