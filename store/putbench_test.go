package store_test

// Benchmarks de las escrituras sueltas (tarea 139 de F-23): cuánto cuesta y cuánto asigna un Put durable, uno diferido
// y un lote con un Put, sin el JSON ni los índices de recursive_test.go. Las claves y el valor se arman antes del
// bucle, así allocs/op es solo del motor.

import (
	"fmt"
	"testing"

	"github.com/cgalvisleon/et/store"
)

/**
* benchKeys arma n claves distintas antes de medir.
* @param n int
* @return []string
**/
func benchKeys(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("k%010d", i)
	}
	return keys
}

/**
* benchStorePut mide put sobre un store nuevo con claves nuevas y un valor de 100 B.
* @param b *testing.B, put func(e *store.Engine, s *store.Store, key string, value []byte) error
**/
func benchStorePut(b *testing.B, put func(e *store.Engine, s *store.Store, key string, value []byte) error) {
	e := openEngine(b, b.TempDir())
	defer e.Close()
	s, err := e.Store("bench")
	if err != nil {
		b.Fatal(err)
	}
	keys := benchKeys(b.N)
	value := make([]byte, 100)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := put(e, s, keys[i], value); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if err := e.WaitDurable(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkStorePut: Put durable (espera su fsync) y diferido, y un lote con un Put confirmado con Commit.
func BenchmarkStorePut(b *testing.B) {
	b.Run("durable", func(b *testing.B) {
		benchStorePut(b, func(_ *store.Engine, s *store.Store, key string, value []byte) error {
			return s.Put(key, value)
		})
	})
	b.Run("deferred", func(b *testing.B) {
		benchStorePut(b, func(_ *store.Engine, s *store.Store, key string, value []byte) error {
			return s.Deferred().Put(key, value)
		})
	})
	b.Run("batch", func(b *testing.B) {
		benchStorePut(b, func(e *store.Engine, s *store.Store, key string, value []byte) error {
			tx := e.NewBatch()
			if err := s.PutIn(tx, key, value); err != nil {
				_ = tx.Rollback()
				return err
			}
			return tx.Commit()
		})
	})
}
