package jstore

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// stableTries es cuántas veces una lectura de varios registros reintenta sin candado antes de esperar al escritor.
const stableTries = 4

/**
* gate es un seqlock entre el líder y las lecturas de varios registros: el líder lo pone en impar (open) mientras
* publica los Ref y los índices de un tramo con un comando de varios registros (InsertMany o Batch) y en par al
* terminar (close). Una lectura lo lee antes y después y repite si era impar o cambió; tras stableTries intentos toma
* mu en lectura, que el líder sostiene solo en la ventana impar, así que espera a lo más una publicación y no gira sin
* fin con escritura constante.
**/
type gate struct {
	seq atomic.Uint64
	mu  sync.RWMutex
}

// open abre la ventana impar: espera a que no haya un lector con mu tomado.
func (g *gate) open() {
	g.mu.Lock()
	g.seq.Add(1)
}

// close cierra la ventana: el contador vuelve a par.
func (g *gate) close() {
	g.seq.Add(1)
	g.mu.Unlock()
}

/**
* stable corre fn hasta que lo haga sin que el líder publique un comando de varios registros en medio. fn se puede
* repetir: debe dejar su resultado solo en variables que reescribe en cada intento.
* @param fn func() error: la lectura
* @return error: el de fn
**/
func (g *gate) stable(fn func() error) error {
	for range stableTries {
		before := g.seq.Load()
		if before&1 == 0 {
			err := fn()
			if g.seq.Load() == before {
				return err
			}
		}
		runtime.Gosched()
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return fn()
}
