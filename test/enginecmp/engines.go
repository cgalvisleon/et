package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/cgalvisleon/et/store"
	"github.com/cockroachdb/pebble/v2"
	bolt "go.etcd.io/bbolt"
)

// Engine es lo mínimo que la carga necesita de un motor clave/valor. Las claves y valores son los mismos para los
// tres motores (ver key y valueOf en main.go).
type Engine interface {
	// Put escribe una clave suelta: durable = vuelve con su fsync hecho (group commit si el motor lo tiene);
	// diferido = vuelve sin esperar el fsync (lo hace durable un Sync posterior).
	Put(key string, value []byte, durable bool) error
	// PutBatch escribe las claves en una sola transacción durable (la carga inicial, como storebench).
	PutBatch(keys []string, values [][]byte) error
	// Get lee una clave y devuelve el largo de su valor.
	Get(key string) (int, bool, error)
	// Scan recorre [from, to) en orden ascendente ("" = sin límite) hasta que fn devuelve false; value vale solo
	// dentro de fn.
	Scan(from, to string, fn func(key string, value []byte) bool) error
	// Sync deja durable todo lo escrito en diferido.
	Sync() error
	// SetDeferred avisa que empieza (o termina) una medida de escrituras diferidas: solo bbolt la usa (NoSync).
	SetDeferred(on bool)
	Close() error
}

// opener abre (o crea) un motor en dir con una caché de cacheMB.
type opener func(dir string, cacheMB int) (Engine, error)

// engines son los motores comparados, por nombre de -engine.
var engines = map[string]opener{
	"store":  openStore,
	"pebble": openPebble,
	"bbolt":  openBolt,
}

// ---------------------------------------------------------------------------------------------------------------
// et/store (API pública)
// ---------------------------------------------------------------------------------------------------------------

type etStore struct {
	engine *store.Engine
	keys   *store.Store
}

/**
* openStore abre et/store con la caché de páginas de cacheMB (STORE_CACHE_SIZE); lo demás, por omisión.
* @param dir string, cacheMB int
* @return Engine, error
**/
func openStore(dir string, cacheMB int) (Engine, error) {
	engine, err := store.OpenWith(dir, store.Options{CacheMB: cacheMB})
	if err != nil {
		return nil, err
	}
	keys, err := engine.Store("keys")
	if err != nil {
		engine.Close()
		return nil, err
	}
	return &etStore{engine: engine, keys: keys}, nil
}

func (e *etStore) Put(key string, value []byte, durable bool) error {
	if durable {
		return e.keys.Put(key, value)
	}
	return e.keys.Deferred().Put(key, value)
}

func (e *etStore) PutBatch(keys []string, values [][]byte) error {
	tx := e.engine.NewBatch()
	for i, key := range keys {
		if err := e.keys.PutIn(tx, key, values[i]); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (e *etStore) Get(key string) (int, bool, error) {
	data, found, err := e.keys.Read(key)
	return len(data), found, err
}

func (e *etStore) Scan(from, to string, fn func(key string, value []byte) bool) error {
	visit := func(id string, data []byte) (bool, error) { return fn(id, data), nil }
	if from == "" && to == "" {
		return e.keys.ForEachBorrowed(visit) // sin copia por valor, como los iteradores de Pebble y bbolt
	}
	return e.keys.ForEachRange(from, to, visit, true, 0, 0) // copia cada valor: no hay forma «borrowed» por rango
}

func (e *etStore) Sync() error      { return e.engine.WaitDurable() }
func (e *etStore) SetDeferred(bool) {}
func (e *etStore) Close() error     { return e.engine.Close() }

// ---------------------------------------------------------------------------------------------------------------
// Pebble
// ---------------------------------------------------------------------------------------------------------------

type pebbleDB struct {
	db    *pebble.DB
	cache *pebble.Cache
}

/**
* openPebble abre Pebble con un caché de bloques de cacheMB; lo demás, por omisión (memtable 4 MB, compresión de
* bloques por omisión, WAL con fsync en cada Commit con pebble.Sync).
* @param dir string, cacheMB int
* @return Engine, error
**/
func openPebble(dir string, cacheMB int) (Engine, error) {
	cache := pebble.NewCache(int64(cacheMB) << 20)
	db, err := pebble.Open(dir, &pebble.Options{Cache: cache, Logger: quietLogger{}})
	if err != nil {
		cache.Unref()
		return nil, err
	}
	return &pebbleDB{db: db, cache: cache}, nil
}

func (p *pebbleDB) Put(key string, value []byte, durable bool) error {
	if durable {
		return p.db.Set([]byte(key), value, pebble.Sync)
	}
	return p.db.Set([]byte(key), value, pebble.NoSync)
}

func (p *pebbleDB) PutBatch(keys []string, values [][]byte) error {
	b := p.db.NewBatch()
	for i, key := range keys {
		if err := b.Set([]byte(key), values[i], nil); err != nil {
			b.Close()
			return err
		}
	}
	return b.Commit(pebble.Sync)
}

func (p *pebbleDB) Get(key string) (int, bool, error) {
	value, closer, err := p.db.Get([]byte(key))
	if err == pebble.ErrNotFound {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	n := len(value)
	return n, true, closer.Close()
}

func (p *pebbleDB) Scan(from, to string, fn func(key string, value []byte) bool) error {
	opts := &pebble.IterOptions{}
	if from != "" {
		opts.LowerBound = []byte(from)
	}
	if to != "" {
		opts.UpperBound = []byte(to)
	}
	it, err := p.db.NewIter(opts)
	if err != nil {
		return err
	}
	for ok := it.First(); ok; ok = it.Next() {
		if !fn(string(it.Key()), it.Value()) {
			break
		}
	}
	return it.Close()
}

// Sync escribe un registro vacío en el WAL con fsync: deja durable lo escrito antes con NoSync.
func (p *pebbleDB) Sync() error      { return p.db.LogData(nil, pebble.Sync) }
func (p *pebbleDB) SetDeferred(bool) {}

func (p *pebbleDB) Close() error {
	err := p.db.Close()
	p.cache.Unref()
	return err
}

// quietLogger calla los avisos de Pebble (compactaciones, etc.) para no ensuciar la salida.
type quietLogger struct{}

func (quietLogger) Infof(string, ...interface{}) {}
func (quietLogger) Errorf(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "pebble: "+format+"\n", args...)
}
func (quietLogger) Fatalf(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "pebble: "+format+"\n", args...)
	os.Exit(1)
}

// ---------------------------------------------------------------------------------------------------------------
// bbolt
// ---------------------------------------------------------------------------------------------------------------

var bucket = []byte("keys")

type boltDB struct {
	db *bolt.DB
	mu sync.Mutex // guarda el cambio de NoSync (solo entre medidas)
}

/**
* openBolt abre bbolt en dir/bolt.db. No tiene caché propia (lee por mmap: la caché es la del SO), así que cacheMB
* no se usa. Durable = un Update por Put (bbolt hace fsync en cada Commit); diferido = el mismo Update con
* DB.NoSync = true (sin fsync) y un DB.Sync al final.
* @param dir string, cacheMB int: ignorado
* @return Engine, error
**/
func openBolt(dir string, _ int) (Engine, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	db, err := bolt.Open(filepath.Join(dir, "bolt.db"), 0o600, nil)
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(bucket)
		return err
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &boltDB{db: db}, nil
}

func (b *boltDB) Put(key string, value []byte, _ bool) error {
	return b.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte(key), value)
	})
}

// PutBatch escribe todo en un Update (un fsync). FillPercent 0,9 porque la carga es en orden (con el 0,5 por
// omisión las hojas quedarían a medias y el archivo casi al doble).
func (b *boltDB) PutBatch(keys []string, values [][]byte) error {
	return b.db.Update(func(tx *bolt.Tx) error {
		bk := tx.Bucket(bucket)
		bk.FillPercent = 0.9
		for i, key := range keys {
			if err := bk.Put([]byte(key), values[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func (b *boltDB) Get(key string) (int, bool, error) {
	n, found := 0, false
	err := b.db.View(func(tx *bolt.Tx) error {
		if v := tx.Bucket(bucket).Get([]byte(key)); v != nil {
			n, found = len(v), true
		}
		return nil
	})
	return n, found, err
}

func (b *boltDB) Scan(from, to string, fn func(key string, value []byte) bool) error {
	return b.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(bucket).Cursor()
		var k, v []byte
		if from == "" {
			k, v = c.First()
		} else {
			k, v = c.Seek([]byte(from))
		}
		for ; k != nil; k, v = c.Next() {
			if to != "" && bytes.Compare(k, []byte(to)) >= 0 {
				break
			}
			if !fn(string(k), v) {
				break
			}
		}
		return nil
	})
}

func (b *boltDB) Sync() error { return b.db.Sync() }

func (b *boltDB) SetDeferred(on bool) {
	b.mu.Lock()
	b.db.NoSync = on
	b.mu.Unlock()
}

func (b *boltDB) Close() error { return b.db.Close() }
