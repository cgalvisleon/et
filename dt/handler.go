// Package dt caches objects by key: in memory always and, when PRODUCTION is true (the default), also in Redis under
// "object:<key>" for CACHE_DURATION (5 minutes by default). With PRODUCTION false nothing reaches Redis. Use it for
// records read often from a database; mem is memory only with a TTL and ephemeral expires unread keys.
package dt

import (
	"encoding/json"
	"fmt"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
)

/**
* Up
* @param key string, data et.Item
* @return Object
**/
func Up(key string, data any) Object {
	key = fmt.Sprintf("object:%s", key)
	obj := newObject(key)
	production := envar.GetBool("PRODUCTION", true)
	obj.up(data, production)

	return *obj
}

/**
* GetObject: Reads into dest what Up stored: a []byte is taken as JSON text and any other value as itself
* @param key string, dest any
* @return bool, error
**/
func GetObject(key string, dest any) (bool, error) {
	key = fmt.Sprintf("object:%s", key)
	// Value stays as it was stored: through any, a big integer would lose digits
	var result struct {
		Value json.RawMessage `json:"value"`
		Ok    bool            `json:"ok"`
		Type  string          `json:"type"`
	}
	exists, err := cache.GetObject(key, &result)
	if err != nil {
		return false, err
	}

	if !exists || !result.Ok {
		return false, nil
	}

	bt := []byte(result.Value)
	if result.Type == typeBytes {
		// bytes are base64 text inside the stored JSON
		var text []byte
		if err := json.Unmarshal(result.Value, &text); err != nil {
			return false, err
		}
		bt = text
	}

	err = json.Unmarshal(bt, dest)
	if err != nil {
		return false, err
	}

	return exists, nil
}

/**
* Get
* @param key string
* @return Object
**/
func Get(key string) *Object {
	key = fmt.Sprintf("object:%s", key)
	var result *Object
	exists, err := cache.GetObject(key, &result)
	if err != nil {
		return newObject(key)
	}

	if !exists {
		return newObject(key)
	}

	return result
}

/**
* Drop
* @param key string
**/
func Drop(key string) error {
	key = fmt.Sprintf("object:%s", key)
	_, err := cache.Delete(key)
	if err != nil {
		return err
	}

	return nil
}
