package cache

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/redis/go-redis/v9"
)

// TestLoadFallsBackToMemory checks that without REDIS_HOST the package-level
// helpers work against the in-memory store, as a token store (et/jwt) needs.
func TestLoadFallsBackToMemory(t *testing.T) {
	t.Setenv("REDIS_HOST", "")
	if err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Cleanup(Close)

	if !IsLoad() || !HealthCheck() {
		t.Fatal("the in-memory cache should count as loaded and healthy")
	}

	Set("token:a", "value", time.Hour)
	got, exists, err := Get("token:a", "")
	if err != nil || !exists || got != "value" {
		t.Fatalf("Get = %q, %v, %v; want value, true", got, exists, err)
	}

	if got, exists, err := Get("token:missing", "def"); err != nil || exists || got != "def" {
		t.Fatalf("Get of a missing key = %q, %v, %v; want def, false, nil", got, exists, err)
	}

	if n, _ := Delete("token:a"); n != 1 || Exists("token:a") {
		t.Fatalf("Delete removed %d keys, key still exists: %v", n, Exists("token:a"))
	}
}

func TestMemStoreExpiration(t *testing.T) {
	s := newMemStore()
	defer s.close()

	s.set("short", "v", 20*time.Millisecond)
	s.set("forever", "v", 0)
	time.Sleep(40 * time.Millisecond)

	if _, ok := s.get("short"); ok {
		t.Error("an expired key is still readable")
	}
	if _, ok := s.get("forever"); !ok {
		t.Error("a key with no expiration disappeared")
	}
}

func TestMemStoreCounters(t *testing.T) {
	s := newMemStore()
	defer s.close()

	if n, created := s.incrBy("c", 1); n != 1 || !created {
		t.Fatalf("first incr = %d, created %v", n, created)
	}
	if n, created := s.incrBy("c", 1); n != 2 || created {
		t.Fatalf("second incr = %d, created %v", n, created)
	}
	if n, _ := s.incrBy("c", -1); n != 1 {
		t.Fatalf("decr = %d, want 1", n)
	}
}

func TestMemStoreLists(t *testing.T) {
	s := newMemStore()
	defer s.close()

	for _, v := range []string{"a", "b", "c", "b"} {
		s.lpush("l", v)
	}
	if got := s.lrange("l", 0, -1); !slices.Equal(got, []string{"b", "c", "b", "a"}) {
		t.Fatalf("lrange = %v", got)
	}

	s.lrem("l", 1, "b")
	if got := s.lrange("l", 0, -1); !slices.Equal(got, []string{"c", "b", "a"}) {
		t.Fatalf("after lrem = %v", got)
	}

	s.ltrim("l", 0, 1)
	if got := s.lrange("l", 0, -1); !slices.Equal(got, []string{"c", "b"}) {
		t.Fatalf("after ltrim = %v", got)
	}
}

func TestMemStoreHashesAndKeys(t *testing.T) {
	s := newMemStore()
	defer s.close()

	s.hset("h", map[string]string{"x": "1", "y": "2"})
	s.hdel("h", "x")
	if got := s.hgetall("h"); len(got) != 1 || got["y"] != "2" {
		t.Fatalf("hgetall = %v", got)
	}

	s.set("app:1", "", 0)
	s.set("app:2", "", 0)
	s.set("other", "", 0)
	if got := s.keys("app:*"); !slices.Equal(got, []string{"app:1", "app:2"}) {
		t.Fatalf("keys = %v", got)
	}

	s.del(s.keys("app:*")...)
	if got := s.keys(""); !slices.Equal(got, []string{"h", "other"}) {
		t.Fatalf("keys after del = %v", got)
	}
}

/**
* TestMemStoreCounterKeepsExpiring: A counter incremented concurrently with a
* short TTL (as IncrCtx does for et/router's rate limit) always ends up expiring:
* a key that expired during incrBy used to be recreated without a TTL.
**/
func TestMemStoreCounterKeepsExpiring(t *testing.T) {
	s := newMemStore()
	defer s.close()

	stop := time.Now().Add(time.Second)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for time.Now().Before(stop) {
				if _, created := s.incrBy("rate", 1); created {
					s.expire("rate", time.Millisecond)
				}
			}
		})
	}
	wg.Wait()

	time.Sleep(20 * time.Millisecond)
	if s.exists("rate") {
		n, _ := s.incrBy("rate", 0)
		t.Fatalf("counter never expires: %d", n)
	}
}

// TestLoadRedisDown checks that a REDIS_HOST that does not answer is an error, never the in-memory cache.
func TestLoadRedisDown(t *testing.T) {
	Close()
	// envar keeps the first value it reads: t.Setenv would not change it
	envar.Set("REDIS_HOST", "127.0.0.1:1")
	envar.Set("REDIS_MAX_RETRIES", -1)
	t.Cleanup(func() {
		Close()
		envar.Set("REDIS_HOST", "")
		envar.Set("REDIS_MAX_RETRIES", 1000)
	})
	if err := Load(); err == nil || IsLoad() {
		t.Fatalf("Load with Redis down = %v, loaded %v; want an error", err, IsLoad())
	}
}

// TestSetText checks that SetText stores a text and reports a cache that is not loaded or a Redis that fails.
func TestSetText(t *testing.T) {
	Close()
	if err := SetText("a", "x", time.Minute); err == nil {
		t.Error("no error without a loaded cache")
	}

	conn = &Conn{Client: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1}), ctx: context.Background()}
	err := SetText("a", "x", time.Minute)
	conn.Client.Close()
	conn = nil
	if err == nil {
		t.Error("no error with Redis down")
	}

	local = newMemStore()
	t.Cleanup(Close)
	if err := SetText("a", "x", time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, exists, err := Get("a", ""); err != nil || !exists || got != "x" {
		t.Errorf("Get = %q, %v, %v; want x", got, exists, err)
	}
}
