package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/msg"
	"github.com/cgalvisleon/et/reg"
	"github.com/cgalvisleon/et/utility"
	"github.com/redis/go-redis/v9"
)

/**
* Invariants of the cache package.
*
* Keys the library writes to Redis (one place to look them up):
*   ratelimit:<METHOD>:<path>            router (rate limit, 1 s)
*   telemetry:requests                   middleware (list of in-flight <METHOD>:<path>)
*   <app>:<device>:<userId>              jwt (the token itself)
*   base64("verify:<device>:<key>")      SetVerify/GetVerify/DeleteVerify
*   base64("<METHOD>:<path>:<period>")   CallMetrics, one per second/minute/hour/day
*   instance:<id>, instance:<id>:stop    jwf
*   resilience:instance:<id>             resilience
*   object:<key>                         dt
*   <name>:<version>, Apigateway-v0.0.1  ettp/v2 (routes; the second is the legacy storage it migrates)
*
* Set stores every value as text: float64 with strconv.FormatFloat(v, 'f', -1, 64), time.Time as
* RFC3339, time.Duration as Duration.String(); et.Json/Item/Items/List as their JSON.
* Expirations are clamped to the Redis minimum of 1 ms (clampExpiration).
* Without REDIS_HOST, Load keeps the cache in this process (memory.go): nothing is shared or persisted.
**/

const IsNil = redis.Nil

/**
* Load: Opens the Redis of REDIS_HOST or, without it, a cache in this process (with a warning in the log); a Redis that
* does not answer is an error
* @return error
**/
func Load() error {
	if conn != nil || local != nil {
		return nil
	}
	if strings.TrimSpace(envar.GetStr("REDIS_HOST", "")) == "" {
		local = newMemStore()
		logs.Alertf("%s", MSG_IN_MEMORY)
		return nil
	}

	var err error
	conn, err = LoadTo(Params{
		Host:       envar.GetStr("REDIS_HOST", ""),
		Dbname:     envar.GetInt("REDIS_DB", 0),
		Password:   envar.GetStr("REDIS_PASSWORD", ""),
		MaxRetries: envar.GetInt("REDIS_MAX_RETRIES", 1000),
	})
	if err != nil {
		return err
	}
	return nil
}

/**
* FromId
* @return string
**/
func FromId() string {
	if local != nil {
		return local.id
	}

	if conn == nil {
		return ""
	}

	return conn.Id
}

/**
* IsLoad
* @return bool
**/
func IsLoad() bool {
	return conn != nil || local != nil
}

/**
* bg: Context for the package-level helpers (the Redis connection's, or a
* background one for the in-memory cache).
* @return context.Context
**/
func bg() context.Context {
	if conn != nil {
		return conn.ctx
	}

	return context.Background()
}

/**
* Close terminates the Redis connection.
**/
func Close() {
	if local != nil {
		local.close()
		local = nil
	}

	if conn == nil {
		return
	}

	conn.Close()
	conn = nil
}

/**
* HealthCheck
* @return bool
**/
func HealthCheck() bool {
	if local != nil {
		return true
	}

	if conn == nil {
		return false
	}

	return conn.HealthCheck()
}

/**
* TextOf: The text a value is stored as in the cache (et.Json, et.Item, et.Items and et.List as JSON, numbers, bools,
* bytes, times in RFC3339, durations and strings); false for any other type
* @param val interface{}
* @return string, bool
**/
func TextOf(val interface{}) (string, bool) {
	switch v := val.(type) {
	case et.Json:
		return v.ToString(), true
	case et.Item:
		return v.ToString(), true
	case et.Items:
		return v.ToString(), true
	case et.List:
		return v.ToString(), true
	case int:
		return fmt.Sprintf(`%d`, v), true
	case int64:
		return fmt.Sprintf(`%d`, v), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case bool:
		return fmt.Sprintf(`%t`, v), true
	case []byte:
		return string(v), true
	case time.Time:
		return v.Format(time.RFC3339), true
	case time.Duration:
		return v.String(), true
	case string:
		return v, true
	}

	return "", false
}

/**
* SetWithDuration: Stores val as text (TextOf) under key for the given expiration; a type TextOf does not know is not
* stored (nil)
* @params key string, val interface{}, expiration time.Duration
* @return interface{}
**/
func SetWithDuration(key string, val interface{}, expiration time.Duration) interface{} {
	if !IsLoad() {
		return val
	}

	text, ok := TextOf(val)
	if !ok {
		return nil
	}

	return SetCtx(bg(), key, text, expiration)
}

/**
* IncrDuration: Increments key and sets its expiration when missing.
* @params key string, expiration time.Duration
* @return int64
**/
func IncrDuration(key string, expiration time.Duration) int64 {
	if !IsLoad() {
		return 0
	}

	return IncrCtx(bg(), key, expiration)
}

/**
* Expire: Sets the expiration of key.
* @params key string, expiration time.Duration
* @return error
**/
func Expire(key string, expiration time.Duration) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return ExpireCtx(bg(), key, expiration)
}

/**
* Incr
* @params key string, expiration time.Duration
* @return int64
**/
func Incr(key string, expiration time.Duration) int64 {
	return IncrDuration(key, expiration)
}

/**
* Decr
* @params key string
* @return int64
**/
func Decr(key string) int64 {
	if !IsLoad() {
		return 0
	}

	return DecrCtx(bg(), key)
}

/**
* Set
* @params key string, val interface{}, expiration time.Duration
* @return interface{}
**/
func Set(key string, val interface{}, expiration time.Duration) interface{} {
	if !IsLoad() {
		return val
	}

	return SetWithDuration(key, val, expiration)
}

/**
* SetText: Stores a text like Set, but reports the failure
* @param key string, val string, expiration time.Duration
* @return error
**/
func SetText(key, val string, expiration time.Duration) error {
	return setText(bg(), key, val, expiration)
}

/**
* SetObject
* @params key string, val interface{}, expiration time.Duration
* @return interface{}, error
**/
func SetObject(key string, val interface{}, expiration time.Duration) (interface{}, error) {
	bt, ok := val.([]byte)
	if !ok {
		var err error
		bt, err = json.Marshal(val)
		if err != nil {
			return nil, err
		}
	}

	return SetWithDuration(key, bt, expiration), nil
}

/**
* Get
* @params key string, defaultvalue string
* @return string, bool, error
**/
func Get(key, defaultvalue string) (string, bool, error) {
	if !IsLoad() {
		return defaultvalue, false, errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return GetCtx(bg(), key, defaultvalue)
}

/**
* GetObject
* @params key string, dest any
* @return bool, error
**/
func GetObject(key string, dest any) (bool, error) {
	result, exists, err := Get(key, "")
	if err != nil {
		return false, err
	}

	if !exists {
		return false, nil
	}

	err = json.Unmarshal([]byte(result), dest)
	if err != nil {
		return false, err
	}

	return true, nil
}

/**
* Exists
* @params key string
* @return bool
**/
func Exists(key string) bool {
	if !IsLoad() {
		return false
	}

	return ExistsCtx(bg(), key)
}

/**
* Delete
* @params key string
* @return int64, error
**/
func Delete(key string) (int64, error) {
	if !IsLoad() {
		return 0, errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return DeleteCtx(bg(), key)
}

/**
* DeleteByPrefix
* @params prefix string
* @return error
**/
func DeleteByPrefix(prefix string) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}
	return DeleteByPrefixCtx(bg(), prefix)
}

/**
* LPush
* @params key string, val string
* @return error
**/
func LPush(key, val string) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return LPushCtx(bg(), key, val)
}

/**
* LRem
* @params key string, val string
* @return error
**/
func LRem(key, val string) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return LRemCtx(bg(), key, val)
}

/**
* LRange
* @params key string, start int64, stop int64
* @return []string, error
**/
func LRange(key string, start, stop int64) ([]string, error) {
	if !IsLoad() {
		return []string{}, errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return LRangeCtx(bg(), key, start, stop)
}

/**
* LTrim
* @params key string, start int64, stop int64
* @return error
**/
func LTrim(key string, start, stop int64) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return LTrimCtx(bg(), key, start, stop)
}

/**
* SetH
* @params key string, val interface{}, expiration int
* @return interface{}
**/
func SetH(key string, val interface{}, expiration int) interface{} {
	duration := time.Duration(expiration) * time.Hour
	return Set(key, val, duration)
}

/**
* SetD
* @params key string, val interface{}, expiration int64
* @return interface{}
**/
func SetD(key string, val interface{}, expiration int) interface{} {
	return SetH(key, val, expiration*24)
}

/**
* SetW
* @params key string, val interface{}, expiration int64
* @return interface{}
**/
func SetW(key string, val interface{}, expiration int) interface{} {
	return SetH(key, val, expiration*24*7)
}

/**
* SetM
* @params key string, val interface{}, expiration int64
* @return interface{}
**/
func SetM(key string, val interface{}, expiration int) interface{} {
	return SetH(key, val, expiration*24*30)
}

/**
* SetY
* @params key string, val interface{}, expiration int64
* @return interface{}
**/
func SetY(key string, val interface{}, expiration int) interface{} {
	return SetH(key, val, expiration*24*365)
}

/**
* Empty
* @return error
**/
func Empty(match string) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	if local != nil {
		local.del(local.keys(match)...)
		return nil
	}

	iter := conn.Scan(bg(), 0, match, 0).Iterator()
	for iter.Next(bg()) {
		key := iter.Val()
		DeleteCtx(bg(), key)
	}

	return nil
}

/**
* CollectionSet
* @params key string, val map[string]string
* @return error
**/
func CollectionSet(name string, val map[string]string) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return HSetCtx(bg(), name, val)
}

/**
* CollectionGet
* @params name string
* @return map[string]string, error
**/
func CollectionGet(name string) (map[string]string, error) {
	if !IsLoad() {
		return map[string]string{}, errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return HGetCtx(bg(), name)
}

/**
* CollectionDelete
* @params name string, key string
* @return error
**/
func CollectionDelete(name, key string) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return HDeleteCtx(bg(), name, key)
}

/**
* CollectionPut
* @params name string, key string, val string
* @return error
**/
func CollectionPut(name, key, val string) error {
	if !IsLoad() {
		return errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	return HSetCtx(bg(), name, map[string]string{key: val})
}

/**
* CollectionFind
* @params name string, key string
* @return string, bool, error
**/
func CollectionFind(name, key string) (string, bool, error) {
	if !IsLoad() {
		return "", false, errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	atribs, err := HGetCtx(bg(), name)
	if err != nil {
		return "", false, err
	}

	result, exists := atribs[key]
	return result, exists, nil
}

/**
* ObjectAll
* @params name string
* @return []et.Json, error
**/
func ObjectAll(name string) ([]et.Json, error) {
	result := []et.Json{}
	items, err := CollectionGet(name)
	if err != nil {
		return result, err
	}

	for _, item := range items {
		var obj et.Json
		err = json.Unmarshal([]byte(item), &obj)
		if err != nil {
			return result, err
		}

		result = append(result, obj)
	}

	return result, nil
}

/**
* ObjectSet
* @params name string, key string, val []byte
* @return error
**/
func ObjectSet(name string, key string, obj et.Json) error {
	val := obj.ToString()
	return CollectionPut(name, key, val)
}

/**
* ObjectGet
* @params name string, key string, v any
* @return et.Json, bool, error
**/
func ObjectGet(name, key string) (et.Json, bool, error) {
	scr, exists, err := CollectionFind(name, key)
	if err != nil {
		return et.Json{}, false, err
	}

	if !exists {
		return et.Json{}, false, nil
	}

	var result et.Json
	err = json.Unmarshal([]byte(scr), &result)
	if err != nil {
		return et.Json{}, false, err
	}

	return result, true, nil
}

/**
* ObjectDelete
* @params name string, key string
* @return error
**/
func ObjectDelete(name, key string) error {
	return CollectionDelete(name, key)
}

// ObjetAll: Deprecated: use ObjectAll.
func ObjetAll(name string) ([]et.Json, error) { return ObjectAll(name) }

// ObjetSet: Deprecated: use ObjectSet.
func ObjetSet(name string, key string, obj et.Json) error { return ObjectSet(name, key, obj) }

// ObjetGet: Deprecated: use ObjectGet.
func ObjetGet(name, key string) (et.Json, bool, error) { return ObjectGet(name, key) }

// ObjetDelete: Deprecated: use ObjectDelete.
func ObjetDelete(name, key string) error { return ObjectDelete(name, key) }

/**
* genKey
* @params args ...interface{}
* @return string
**/
func genKey(args ...interface{}) string {
	result := reg.GenKey(args...)
	return utility.ToBase64(result)
}

/**
* SetVerify
* @params device string, key string, val string, expiration time.Duration
* @return interface{}
**/
func SetVerify(device, key, val string, expiration time.Duration) interface{} {
	key = genKey("verify", device, key)
	return Set(key, val, expiration)
}

/**
* GetVerify
* @params device string, key string
* @return string, bool, error
**/
func GetVerify(device string, key string) (string, bool, error) {
	key = genKey("verify", device, key)
	result, exists, err := Get(key, "")
	if err != nil {
		return "", false, err
	}

	if exists {
		Delete(key)
	}

	return result, exists, nil
}

/**
* DeleteVerify
* @params device string, key string
* @return int64, error
**/
func DeleteVerify(device string, key string) (int64, error) {
	key = genKey("verify", device, key)
	return Delete(key)
}

/**
* AllCache: Scans all keys matching search and returns the requested page.
* Redis SCAN cursor is opaque — offset-based pagination is done in memory after a full scan,
* over the keys sorted so pages are stable. page < 1 is 1 and rows < 1 is 30.
* @param search string, page int, rows int
* @return et.List, error
**/
func AllCache(search string, page, rows int) (et.List, error) {
	if !IsLoad() {
		return et.List{}, errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	if page < 1 {
		page = 1
	}
	if rows < 1 {
		rows = 30
	}

	keys, err := scanKeys(search)
	if err != nil {
		return et.List{}, err
	}

	slices.Sort(keys)
	total := len(keys)
	offset := (page - 1) * rows
	end := offset + rows
	if offset > total {
		offset = total
	}
	if end > total {
		end = total
	}

	var items et.Items
	for _, key := range keys[offset:end] {
		items.Result = append(items.Result, et.Json{"key": key})
		items.Count++
	}

	return items.ToList(total, page, rows), nil
}

/**
* scanKeys: Returns every key matching the glob pattern (full SCAN on Redis).
* @param match string
* @return []string, error
**/
func scanKeys(match string) ([]string, error) {
	if local != nil {
		return local.keys(match), nil
	}

	var cursor uint64
	var keys []string
	for {
		batch, next, err := conn.Scan(bg(), cursor, match, 100).Result()
		if err != nil {
			return nil, err
		}
		keys = append(keys, batch...)
		cursor = next
		if cursor == 0 {
			return keys, nil
		}
	}
}

/**
* GetJson
* @params key string
* @return et.Json, bool, error
**/
func GetJson(key string) (et.Json, bool, error) {
	return getParsed(key, et.Json{}, func(s string) (et.Json, error) {
		var result et.Json
		err := json.Unmarshal([]byte(s), &result)
		return result, err
	})
}

/**
* GetItem
* @params key string
* @return et.Item, bool, error
**/
func GetItem(key string) (et.Item, bool, error) {
	return getParsed(key, et.Item{}, func(s string) (et.Item, error) {
		var result et.Item
		err := json.Unmarshal([]byte(s), &result)
		return result, err
	})
}

/**
* GetItems
* @params key string
* @return et.Items, bool, error
**/
func GetItems(key string) (et.Items, bool, error) {
	return getParsed(key, et.Items{}, func(s string) (et.Items, error) {
		var result et.Items
		err := json.Unmarshal([]byte(s), &result)
		return result, err
	})
}

/**
* getParsed: Reads key and converts its value with parse.
* @param key string, def T, parse func(string) (T, error)
* @return T, bool, error (def when the key is missing or the value does not parse)
**/
func getParsed[T any](key string, def T, parse func(string) (T, error)) (T, bool, error) {
	val, exists, err := Get(key, "")
	if err != nil {
		return def, false, err
	}

	if !exists {
		return def, false, nil
	}

	result, err := parse(val)
	if err != nil {
		return def, true, err
	}

	return result, true, nil
}

/**
* GetStr
* @params key string, def string
* @return string, bool, error
**/
func GetStr(key, def string) (string, bool, error) {
	return Get(key, def)
}

/**
* GetInt
* @params key string, def int
* @return int, bool, error
**/
func GetInt(key string, def int) (int, bool, error) {
	return getParsed(key, def, strconv.Atoi)
}

/**
* GetInt64
* @params key string, def int64
* @return int64, bool, error
**/
func GetInt64(key string, def int64) (int64, bool, error) {
	return getParsed(key, def, func(s string) (int64, error) {
		return strconv.ParseInt(s, 10, 64)
	})
}

/**
* GetFloat
* @params key string, def float64
* @return float64, bool, error
**/
func GetFloat(key string, def float64) (float64, bool, error) {
	return getParsed(key, def, func(s string) (float64, error) {
		return strconv.ParseFloat(s, 64)
	})
}

/**
* GetBool
* @params key string, def bool
* @return bool, bool, error
**/
func GetBool(key string, def bool) (bool, bool, error) {
	return getParsed(key, def, strconv.ParseBool)
}

/**
* GetTime: Reads a value stored by Set as RFC3339.
* @params key string, def time.Time
* @return time.Time, bool, error
**/
func GetTime(key string, def time.Time) (time.Time, bool, error) {
	return getParsed(key, def, func(s string) (time.Time, error) {
		return time.Parse(time.RFC3339, s)
	})
}

/**
* GetDuration: Reads a value stored by Set as time.Duration.String().
* @params key string, def time.Duration
* @return time.Duration, bool, error
**/
func GetDuration(key string, def time.Duration) (time.Duration, bool, error) {
	return getParsed(key, def, time.ParseDuration)
}

/**
* GetBytes
* @params key string
* @return []byte, bool, error
**/
func GetBytes(key string) ([]byte, bool, error) {
	return getParsed(key, nil, func(s string) ([]byte, error) {
		return []byte(s), nil
	})
}

/**
* GetList
* @params key string
* @return et.List, bool, error
**/
func GetList(key string) (et.List, bool, error) {
	return getParsed(key, et.List{}, func(s string) (et.List, error) {
		var result et.List
		err := json.Unmarshal([]byte(s), &result)
		return result, err
	})
}
