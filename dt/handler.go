// Package dt keeps objects by key in the cache, under "object:<key>" for CACHE_DURATION (5 minutes by default), and
// reads them back with the type they were stored with. With PRODUCTION false (true by default) the cache is neither
// written nor read: the value lives only in the object Up returns. Use it for records read often from a database; mem
// is memory only with a TTL and ephemeral expires unread keys.
package dt

import (
	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
)

/**
* keyOf: The cache key of an object
* @param key string
* @return string
**/
func keyOf(key string) string {
	return "object:" + key
}

/**
* useCache: Whether the objects go to the cache (PRODUCTION)
* @return bool
**/
func useCache() bool {
	return envar.GetBool("PRODUCTION", true)
}

/**
* Up: Stores value under key; an empty et.Json, et.Item, et.Items or et.List removes the key
* @param key string, value any
* @return *Object, error (the object, never nil, keeps the value even if the cache could not store it)
**/
func Up(key string, value any) (*Object, error) {
	result := newObject(keyOf(key))
	err := result.up(value)
	return result, err
}

/**
* Get: Reads what Up stored under key
* @param key string
* @return *Object (never nil; Ok is false if the key is missing or could not be read)
**/
func Get(key string) *Object {
	key = keyOf(key)
	if !useCache() {
		return newObject(key)
	}

	var data stored
	exists, err := cache.GetObject(key, &data)
	if err != nil || !exists || !data.Ok {
		return newObject(key)
	}

	return data.object(key)
}

/**
* Drop: Removes key from the cache
* @param key string
* @return error
**/
func Drop(key string) error {
	return newObject(keyOf(key)).drop()
}
