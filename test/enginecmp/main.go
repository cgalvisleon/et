// enginecmp corre la misma carga sobre et/store, Pebble y bbolt para comparar sus números (tarea 42 de F-23). Es un
// módulo aparte para que et no dependa de Pebble ni de bbolt: se compila con GOWORK=off.
//
// Cada medida es un proceso (para que el RSS y el CPU sean solo de esa fase):
//
//	enginecmp -engine store -phase rates -dir d1              # Put/s y latencias, durable y diferido, 1/8/64 escritores
//	enginecmp -engine store -phase load  -dir d2 -n 10000000  # carga en lotes de 20.000, Close, disco y amplificación
//	enginecmp -engine store -phase read  -dir d2 -n 10000000  # Open, lecturas fría/en caché, recorridos, lecturas con escritores
//
// -engine es store, pebble o bbolt. Las claves (k0000000000…, 11 B) y los lotes son los de test/storebench; los
// valores son de 100 B pero pseudoaleatorios (storebench usa ceros), para que la compresión de bloques de Pebble no
// gane espacio que no ganaría con datos reales.
package main

import (
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	name := flag.String("engine", "store", "motor: store, pebble o bbolt")
	phase := flag.String("phase", "", "fase: rates, load o read")
	dir := flag.String("dir", "", "directorio del motor (obligatorio)")
	n := flag.Int("n", 1_000_000, "claves a cargar (load) o cargadas (read)")
	batch := flag.Int("batch", 20_000, "claves por lote al cargar")
	size := flag.Int("value", 100, "bytes por valor")
	cacheMB := flag.Int("cache", 128, "caché del motor en MB (store: STORE_CACHE_SIZE; pebble: caché de bloques; bbolt: no tiene)")
	rate := flag.Duration("rate", 5*time.Second, "rates: cuánto dura cada medida")
	writers := flag.String("writers", "1,8,64", "rates: escritores de cada medida, separados por coma")
	readFor := flag.Duration("readfor", 5*time.Second, "read: cuánto dura cada medida de lectura con y sin escritores")
	flag.Parse()

	open, ok := engines[*name]
	if !ok || *dir == "" {
		log.Fatalf("uso: enginecmp -engine store|pebble|bbolt -phase rates|load|read -dir <dir>")
	}
	fmt.Printf("== %s %s: n %d, valor %d B, caché %d MB, %s\n", *name, *phase, *n, *size, *cacheMB, time.Now().Format(time.DateTime))
	switch *phase {
	case "rates":
		writeRates(open, *dir, *cacheMB, *rate, *size, parseWriters(*writers))
	case "load":
		load(open, *dir, *cacheMB, *n, *batch, *size)
	case "read":
		read(open, *dir, *cacheMB, *n, *size, *readFor)
	default:
		log.Fatalf("-phase %q: tiene que ser rates, load o read", *phase)
	}
}

// ---------------------------------------------------------------------------------------------------------------
// rates: escrituras sueltas
// ---------------------------------------------------------------------------------------------------------------

/**
* writeRates mide Put sueltos por segundo y su latencia, durables y diferidos (con un Sync al final que entra en la
* cuenta), con cada número de escritores, sobre un motor nuevo en dir.
* @param open opener, dir string, cacheMB int, d time.Duration, size int, counts []int
**/
func writeRates(open opener, dir string, cacheMB int, d time.Duration, size int, counts []int) {
	engine, err := open(dir, cacheMB)
	check(err)
	for _, writers := range counts {
		for _, durable := range []bool{true, false} {
			mode := "durable"
			if !durable {
				mode = "diferido"
			}
			engine.SetDeferred(!durable)
			from := snapshot()
			ops, took, lat := writeFor(engine, fmt.Sprintf("r%d%s", writers, mode[:1]), writers, durable, d, size)
			engine.SetDeferred(false)
			fmt.Printf("Put %s con %d escritores: %.0f ops/s, %v; %s\n", mode, writers, float64(ops)/took.Seconds(), lat,
				costLine(from, ops))
		}
	}
	report("tras rates")
	check(engine.Close())
	fmt.Printf("disco: %d MB\n", dirBlocks(dir)>>20)
}

/**
* writeFor escribe claves nuevas (prefix-escritor-i) con writers goroutines durante d; al final un Sync.
* @param engine Engine, prefix string, writers int, durable bool, d time.Duration, size int
* @return int64: Put hechos, time.Duration: con el Sync, latency: de cada Put
**/
func writeFor(engine Engine, prefix string, writers int, durable bool, d time.Duration, size int) (int64, time.Duration, latency) {
	var ops atomic.Int64
	var wg sync.WaitGroup
	times := make([][]time.Duration, writers)
	start := time.Now()
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value := make([]byte, size)
			for i := 0; time.Since(start) < d; i++ {
				valueOf(w<<32|i, value)
				t := time.Now()
				check(engine.Put(fmt.Sprintf("%s-%02d-%010d", prefix, w, i), value, durable))
				times[w] = append(times[w], time.Since(t))
				ops.Add(1)
			}
		}()
	}
	wg.Wait()
	check(engine.Sync())
	took := time.Since(start)
	var all []time.Duration
	for _, t := range times {
		all = append(all, t...)
	}
	return ops.Load(), took, summarize(all)
}

// ---------------------------------------------------------------------------------------------------------------
// load: carga en lotes
// ---------------------------------------------------------------------------------------------------------------

/**
* load carga n claves en lotes durables de batch en un motor nuevo, cierra y mide disco y amplificación.
* La amplificación de escritura = bytes que el proceso escribió al disco (incluido Close) ÷ bytes lógicos
* (n × (11 + size)); la de espacio = bloques ocupados tras Close ÷ bytes lógicos.
* @param open opener, dir string, cacheMB, n, batch, size int
**/
func load(open opener, dir string, cacheMB, n, batch, size int) {
	from := snapshot()
	engine, err := open(dir, cacheMB)
	check(err)
	keys := make([]string, 0, batch)
	values := make([][]byte, batch)
	for i := range values {
		values[i] = make([]byte, size)
	}
	var commits []time.Duration
	start := time.Now()
	for lo := 0; lo < n; lo += batch {
		keys = keys[:0]
		for i := lo; i < min(lo+batch, n); i++ {
			keys = append(keys, key(i))
			valueOf(i, values[i-lo])
		}
		t := time.Now()
		check(engine.PutBatch(keys, values[:len(keys)]))
		commits = append(commits, time.Since(t))
		if lo > 0 && lo%(n/10+1) < batch {
			fmt.Printf("  %d%% (%v)\n", lo*100/n, round(time.Since(start)))
		}
	}
	loaded := time.Since(start)
	fmt.Printf("carga: %d claves en %v (%.0f claves/s); lote de %d: %v\n", n, round(loaded), float64(n)/loaded.Seconds(),
		batch, summarize(commits))
	report("tras cargar")
	t := time.Now()
	check(engine.Close())
	fmt.Printf("Close: %v\n", round(time.Since(t)))
	logical := int64(n) * int64(11+size)
	written := writtenSince(from)
	blocks := dirBlocks(dir)
	fmt.Printf("disco tras Close: %d MB ocupados (%d MB de largo); amplificación de espacio %.2f\n", blocks>>20,
		dirSize(dir)>>20, float64(blocks)/float64(logical))
	fmt.Printf("  por parte: %s\n", dirParts(dir))
	if written >= 0 {
		fmt.Printf("escrito al disco: %d MB; amplificación de escritura %.2f\n", written>>20, float64(written)/float64(logical))
	}
	fmt.Printf("costo de la carga: %s\n", costLine(from, int64(n)))
}

// ---------------------------------------------------------------------------------------------------------------
// read: Open y lecturas
// ---------------------------------------------------------------------------------------------------------------

/**
* read abre lo cargado por load midiendo Open y mide lecturas al azar (fría y en caché), recorridos completos y de
* 100 claves, y la latencia de lectura sin escritores y con 64 escritores diferidos.
* @param open opener, dir string, cacheMB, n, size int, d time.Duration
**/
func read(open opener, dir string, cacheMB, n, size int, d time.Duration) {
	start := time.Now()
	engine, err := open(dir, cacheMB)
	check(err)
	fmt.Printf("Open: %v\n", round(time.Since(start)))

	from := snapshot()
	cold := readRandom(engine, n, 100_000)
	fmt.Printf("lectura al azar (100.000, fría al principio): %v; %s\n", cold, costLine(from, 100_000))
	from = snapshot()
	warm := readHot(engine, 1_000, 200_000)
	fmt.Printf("lectura en caché (1.000 claves × 200): %v; %s\n", warm, costLine(from, 200_000))

	from = snapshot()
	t := time.Now()
	count := 0
	// las claves k… de la carga van antes que las x… que escribe readWhile en una corrida anterior: se para en la primera x
	check(engine.Scan("", "", func(id string, _ []byte) bool {
		if id[0] != 'k' {
			return false
		}
		count++
		return true
	}))
	took := time.Since(t)
	if count != n {
		log.Fatalf("el recorrido vio %d claves, no %d", count, n)
	}
	fmt.Printf("recorrido completo: %d claves en %v (%.0f claves/s); %s\n", count, round(took),
		float64(count)/took.Seconds(), costLine(from, int64(count)))
	from = snapshot()
	short := scanShort(engine, n, 10_000, 100)
	fmt.Printf("recorrido de 100 claves desde una al azar (10.000): %v; %s\n", short, costLine(from, 10_000))

	from = snapshot()
	quiet, reads := readWhile(engine, n, 0, d, size)
	fmt.Printf("lectura al azar con 0 escritores (%v): %v; %s\n", d, quiet, costLine(from, reads))
	engine.SetDeferred(true)
	from = snapshot()
	busy, reads := readWhile(engine, n, 64, d, size)
	engine.SetDeferred(false)
	fmt.Printf("lectura al azar con 64 escritores diferidos (%v): %v; %s\n", d, busy, costLine(from, reads))

	report("tras abrir y leer")
	check(engine.Close())
}

/**
* readRandom lee count claves al azar entre las n cargadas.
* @param engine Engine, n, count int
* @return latency
**/
func readRandom(engine Engine, n, count int) latency {
	times := make([]time.Duration, 0, count)
	for range count {
		times = append(times, timedGet(engine, rand.IntN(n)))
	}
	return summarize(times)
}

/**
* readHot lee una y otra vez las mismas hot claves (quedan en la caché) count veces en total.
* @param engine Engine, hot, count int
* @return latency
**/
func readHot(engine Engine, hot, count int) latency {
	for i := range hot {
		timedGet(engine, i)
	}
	times := make([]time.Duration, 0, count)
	for i := range count {
		times = append(times, timedGet(engine, i%hot))
	}
	return summarize(times)
}

/**
* scanShort recorre count veces length claves desde una al azar.
* @param engine Engine, n, count, length int
* @return latency: de cada recorrido
**/
func scanShort(engine Engine, n, count, length int) latency {
	times := make([]time.Duration, 0, count)
	for range count {
		seen := 0
		t := time.Now()
		check(engine.Scan(key(rand.IntN(n)), "", func(string, []byte) bool { seen++; return seen < length }))
		times = append(times, time.Since(t))
	}
	return summarize(times)
}

/**
* readWhile lee al azar con un lector durante d mientras writers goroutines escriben claves nuevas en diferido.
* @param engine Engine, n, writers int, d time.Duration, size int
* @return latency: de cada lectura, int64: lecturas hechas
**/
func readWhile(engine Engine, n, writers int, d time.Duration, size int) (latency, int64) {
	var stop atomic.Bool
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value := make([]byte, size)
			for i := 0; !stop.Load(); i++ {
				valueOf(w<<32|i, value)
				check(engine.Put(fmt.Sprintf("x-%02d-%010d", w, i), value, false))
			}
		}()
	}
	var times []time.Duration
	for start := time.Now(); time.Since(start) < d; {
		times = append(times, timedGet(engine, rand.IntN(n)))
	}
	stop.Store(true)
	wg.Wait()
	check(engine.Sync())
	return summarize(times), int64(len(times))
}

/**
* timedGet lee la clave i (tiene que existir) y devuelve cuánto tardó.
* @param engine Engine, i int
* @return time.Duration
**/
func timedGet(engine Engine, i int) time.Duration {
	id := key(i)
	t := time.Now()
	_, found, err := engine.Get(id)
	took := time.Since(t)
	check(err)
	if !found {
		log.Fatalf("falta %s", id)
	}
	return took
}

// ---------------------------------------------------------------------------------------------------------------
// utilidades
// ---------------------------------------------------------------------------------------------------------------

/**
* valueOf llena value con bytes pseudoaleatorios que dependen solo de i (no se comprimen).
* @param i int, value []byte
**/
func valueOf(i int, value []byte) {
	r := rand.New(rand.NewPCG(uint64(i), 0x9e3779b97f4a7c15))
	for j := 0; j < len(value); j += 8 {
		x := r.Uint64()
		for k := 0; k < 8 && j+k < len(value); k++ {
			value[j+k] = byte(x >> (8 * k))
		}
	}
}

/**
* parseWriters lee la lista de escritores de -writers ("1,8,64").
* @param list string
* @return []int
**/
func parseWriters(list string) []int {
	var counts []int
	for _, part := range strings.Split(list, ",") {
		w, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || w < 1 {
			log.Fatalf("-writers: %q no es un número de escritores", part)
		}
		counts = append(counts, w)
	}
	return counts
}

func key(i int) string { return fmt.Sprintf("k%010d", i) }

func check(err error) {
	if err != nil {
		log.Output(2, err.Error())
		os.Exit(1)
	}
}
