package frontend

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"github.com/cgalvisleon/et/cache"
)

/**
* SessionStore: Where the sessions live, by key, with a TTL (renewed on each Set); Lock takes a short lock of a key
* (true if it was free) so two replicas do not renew the same token at once
**/
type SessionStore interface {
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	Lock(ctx context.Context, key string, ttl time.Duration) bool
}

/**
* cacheStore: The sessions in et's cache (Redis: shared by the replicas)
**/
type cacheStore struct{}

/**
* CacheStore: The sessions in et/cache (Redis); the server loads the cache in Listen, an error stops it
* @return SessionStore
**/
func CacheStore() SessionStore {
	return cacheStore{}
}

/**
* Get: The value of a key
* @param ctx context.Context, key string
* @return string, bool, error
**/
func (cacheStore) Get(ctx context.Context, key string) (string, bool, error) {
	if !cache.IsLoad() {
		return "", false, errors.New(MSG_STORE_UNAVAILABLE)
	}

	value, ok, err := cache.GetCtx(ctx, key, "")
	if errors.Is(err, cache.IsNil) {
		return "", false, nil
	}

	return value, ok, err
}

/**
* Set: Writes a key with its TTL
* @param ctx context.Context, key, value string, ttl time.Duration
* @return error
**/
func (cacheStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if !cache.IsLoad() {
		return errors.New(MSG_STORE_UNAVAILABLE)
	}

	cache.SetCtx(ctx, key, value, ttl)
	return nil
}

/**
* Delete: Deletes a key
* @param ctx context.Context, key string
* @return error
**/
func (cacheStore) Delete(ctx context.Context, key string) error {
	if !cache.IsLoad() {
		return errors.New(MSG_STORE_UNAVAILABLE)
	}

	_, err := cache.DeleteCtx(ctx, key)
	return err
}

/**
* Lock: The first Incr of a key in its window takes the lock
* @param ctx context.Context, key string, ttl time.Duration
* @return bool
**/
func (cacheStore) Lock(ctx context.Context, key string, ttl time.Duration) bool {
	return cache.IncrCtx(ctx, key+":lock", ttl) == 1
}

/**
* memoryStore: The sessions in the memory of the process (one replica, a test)
**/
type memoryStore struct {
	mu    sync.Mutex
	items map[string]memoryItem
}

type memoryItem struct {
	value   string
	expires time.Time
}

/**
* MemoryStore: The sessions in the memory of the process: nothing is shared between replicas nor survives a restart
* @return SessionStore
**/
func MemoryStore() SessionStore {
	return &memoryStore{items: map[string]memoryItem{}}
}

/**
* Get: The value of a key that has not expired
* @param ctx context.Context, key string
* @return string, bool, error
**/
func (s *memoryStore) Get(ctx context.Context, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[key]
	if !ok || time.Now().After(item.expires) {
		delete(s.items, key)
		return "", false, nil
	}

	return item.value, true, nil
}

/**
* Set: Writes a key with its TTL (and sweeps the expired ones)
* @param ctx context.Context, key, value string, ttl time.Duration
* @return error
**/
func (s *memoryStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, item := range s.items {
		if now.After(item.expires) {
			delete(s.items, k)
		}
	}
	s.items[key] = memoryItem{value: value, expires: now.Add(ttl)}
	return nil
}

/**
* Delete: Deletes a key
* @param ctx context.Context, key string
* @return error
**/
func (s *memoryStore) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, key)
	return nil
}

/**
* Lock: Takes the lock of a key if it is free or expired
* @param ctx context.Context, key string, ttl time.Duration
* @return bool
**/
func (s *memoryStore) Lock(ctx context.Context, key string, ttl time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	key += ":lock"
	if item, ok := s.items[key]; ok && time.Now().Before(item.expires) {
		return false
	}
	s.items[key] = memoryItem{value: "1", expires: time.Now().Add(ttl)}
	return true
}

/**
* seal: Encrypts with AES-256-GCM (nonce + ciphertext in base64url); aad ties it to its key in the store
* @param key, data, aad []byte
* @return string, error
**/
func seal(key, data, aad []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(gcm.Seal(nonce, nonce, data, aad)), nil
}

/**
* open: Decrypts what seal wrote with the same key and aad
* @param key []byte, value string, aad []byte
* @return []byte, error
**/
func open(key []byte, value string, aad []byte) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("short")
	}

	return gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], aad)
}
