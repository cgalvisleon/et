package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// latency resume una serie de tiempos.
type latency struct{ p50, p99, p999, max time.Duration }

/**
* summarize da la mediana, los percentiles 99 y 99,9 y el máximo (ordena times).
* @param times []time.Duration
* @return latency
**/
func summarize(times []time.Duration) latency {
	if len(times) == 0 {
		return latency{}
	}
	slices.Sort(times)
	n := len(times)
	return latency{p50: times[n/2], p99: times[n*99/100], p999: times[n*999/1000], max: times[n-1]}
}

func (l latency) String() string {
	return fmt.Sprintf("p50 %v p99 %v p999 %v máx %v", round(l.p50), round(l.p99), round(l.p999), round(l.max))
}

/**
* round redondea un tiempo a una precisión legible (100 ns bajo 1 ms, 10 µs bajo 1 s, 1 ms arriba).
* @param d time.Duration
* @return time.Duration
**/
func round(d time.Duration) time.Duration {
	switch {
	case d < time.Millisecond:
		return d.Round(100 * time.Nanosecond)
	case d < time.Second:
		return d.Round(10 * time.Microsecond)
	}
	return d.Round(time.Millisecond)
}

// usage es una foto del costo del proceso: CPU (de getrusage), CPU del recolector y bytes escritos al disco.
type usage struct {
	at      time.Time
	cpu     time.Duration // usuario + sistema
	gcCPU   time.Duration // estimación del runtime: marcado + barrido + pausas
	written int64         // bytes escritos al disco (diskWritten)
}

/**
* snapshot toma la foto de ahora.
* @return usage
**/
func snapshot() usage {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	cpu := time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	samples := []metrics.Sample{{Name: "/cpu/classes/gc/total:cpu-seconds"}}
	metrics.Read(samples)
	gc := time.Duration(samples[0].Value.Float64() * float64(time.Second))
	return usage{at: time.Now(), cpu: cpu, gcCPU: gc, written: diskWritten()}
}

/**
* costLine describe lo gastado desde from para ops operaciones: tiempo, CPU por operación, CPU del recolector y
* bytes escritos al disco.
* @param from usage, ops int64
* @return string
**/
func costLine(from usage, ops int64) string {
	now := snapshot()
	cpu := now.cpu - from.cpu
	wall := now.at.Sub(from.at)
	line := fmt.Sprintf("tiempo %v, CPU %v (%.2f núcleos), GC %v (%.0f %% de la CPU)", round(wall), round(cpu),
		cpu.Seconds()/wall.Seconds(), round(now.gcCPU-from.gcCPU), 100*(now.gcCPU-from.gcCPU).Seconds()/max(cpu.Seconds(), 1e-9))
	if ops > 0 {
		line += fmt.Sprintf(", CPU/op %v", round(cpu/time.Duration(ops)))
	}
	if now.written >= 0 && from.written >= 0 {
		line += fmt.Sprintf(", escrito al disco %d MB", (now.written-from.written)>>20)
	}
	return line
}

/**
* writtenSince da los bytes escritos al disco desde from (-1 si no se pudo medir).
* @param from usage
* @return int64
**/
func writtenSince(from usage) int64 {
	now := diskWritten()
	if now < 0 || from.written < 0 {
		return -1
	}
	return now - from.written
}

/**
* report imprime el heap vivo tras un GC, el RSS actual y el máximo, y la pausa más larga del recolector.
* @param when string
**/
func report(when string) {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	maxRSS := ru.Maxrss // bytes en macOS, KB en Linux
	if runtime.GOOS == "linux" {
		maxRSS *= 1024
	}
	fmt.Printf("memoria %s: heap vivo %d MB, RSS actual %d MB, RSS máximo %d MB, GC: %d ciclos, pausa máx. %v\n",
		when, m.HeapAlloc>>20, currentRSS()>>20, maxRSS>>20, m.NumGC, round(maxGCPause()))
}

/**
* maxGCPause da la pausa de parada del mundo más larga del recolector desde que arrancó el proceso (cota superior del
* histograma de runtime/metrics).
* @return time.Duration
**/
func maxGCPause() time.Duration {
	samples := []metrics.Sample{{Name: "/sched/pauses/total/gc:seconds"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindFloat64Histogram {
		return 0
	}
	h := samples[0].Value.Float64Histogram()
	for i := len(h.Counts) - 1; i >= 0; i-- {
		if h.Counts[i] > 0 {
			upper := h.Buckets[i+1]
			if upper > 1e9 { // +Inf
				upper = h.Buckets[i]
			}
			return time.Duration(upper * float64(time.Second))
		}
	}
	return 0
}

/**
* currentRSS da el RSS actual del proceso: en linux de /proc/self/status (VmRSS), si no preguntando a ps.
* @return int64: bytes; 0 si no se pudo leer
**/
func currentRSS() int64 {
	if status, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(status), "\n") {
			if rest, ok := strings.CutPrefix(line, "VmRSS:"); ok {
				kb, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64)
				return kb << 10
			}
		}
	}
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return 0
	}
	kb, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return kb << 10
}

/**
* dirSize suma los bytes de los archivos bajo path (su largo, no los bloques: un archivo con huecos cuenta entero).
* @param path string
* @return int64
**/
func dirSize(path string) int64 {
	var total int64
	_ = filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

/**
* dirBlocks suma los bloques asignados a los archivos bajo path (lo que de verdad ocupan en el disco).
* @param path string
* @return int64: bytes
**/
func dirBlocks(path string) int64 {
	var total int64
	_ = filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				total += st.Blocks * 512
			}
		}
		return nil
	})
	return total
}

/**
* dirParts describe los bloques ocupados por cada directorio de primer nivel de path (p. ej. data/ y wal/ de
* et/store) y por los archivos de primer nivel agrupados por extensión (p. ej. *.sst y *.log de Pebble).
* @param path string
* @return string
**/
func dirParts(path string) string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err.Error()
	}
	sizes := map[string]int64{}
	var names []string
	for _, e := range entries {
		name := e.Name() + "/"
		if !e.IsDir() {
			name = "*" + filepath.Ext(e.Name())
			if filepath.Ext(e.Name()) == "" {
				name = "otros"
			}
		}
		if _, ok := sizes[name]; !ok {
			names = append(names, name)
		}
		sizes[name] += dirBlocks(filepath.Join(path, e.Name()))
	}
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s %d MB", name, sizes[name]>>20))
	}
	return strings.Join(parts, ", ")
}
