package jsql

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cgalvisleon/et/et"
)

/**
* Read policies (F-89): an untrusted descriptor that may only read (views, report sources): it is a query with from and
* without command keys, every model it touches is read with select, from the allowed schemas and outside the denied
* tables; the catalogs of the engine (pg_*, information_schema…) are refused even if listed. It runs on QueryUntrusted,
* so its other limits (no scripts, no hidden fields, capped rows) still apply.
**/

// readWriteKeys: the keys of a descriptor that are not a query (commands, administration, define and programs)
var readWriteKeys = []string{"insert", "update", "delete", "upsert", "bulk", "drop", "truncate", "create", "alter", "define", "steps"}

// ReadMessages: the messages of a read policy (each one empty: the jsql message); a consumer gives its own words
type ReadMessages struct {
	Invalid      string // the descriptor is not an object
	FromRequired string // the descriptor has no from
	ReadOnly     string // %s: a key or an operation that is not a read
	Denied       string // %s: schema.name of a model it cannot read
}

// ReadPolicy: what an untrusted read-only descriptor may read
type ReadPolicy struct {
	Schemas  []string // schemas it reads (case does not matter)
	Deny     []string // tables it never reads, as schema.name (case does not matter)
	Messages ReadMessages
}

/**
* message: The text of a message of the policy, or def when the consumer did not give one.
* @param custom, def string
* @return string
**/
func message(custom, def string) string {
	if custom != "" {
		return custom
	}
	return def
}

/**
* readQuery: The descriptor of value (an object or its JSON text) when it only reads: it has from and no command key.
* @param value any
* @return et.Json, error
**/
func (p ReadPolicy) readQuery(value any) (et.Json, error) {
	var result et.Json
	switch v := value.(type) {
	case et.Json:
		result = v
	case map[string]any:
		result = et.Json(v)
	case string:
		parsed, err := et.ToJson(v)
		if err != nil {
			return nil, errors.New(message(p.Messages.Invalid, MSG_READ_INVALID))
		}
		result = parsed
	default:
		return nil, errors.New(message(p.Messages.Invalid, MSG_READ_INVALID))
	}

	from := false
	for key := range result {
		name := strings.ToLower(strings.TrimSpace(key))
		if slices.Contains(readWriteKeys, name) {
			return nil, fmt.Errorf(message(p.Messages.ReadOnly, MSG_READ_ONLY), key)
		}
		if name == "from" {
			from = true
		}
	}
	if !from {
		return nil, errors.New(message(p.Messages.FromRequired, MSG_READ_FROM_REQUIRED))
	}

	return result, nil
}

/**
* authorize: Whether the policy lets a descriptor run op on model: only select, an allowed schema, not a denied table
* nor a catalog of the engine.
* @param model *Model, op string
* @return error
**/
func (p ReadPolicy) authorize(model *Model, op string) error {
	if op != "select" {
		return fmt.Errorf(message(p.Messages.ReadOnly, MSG_READ_ONLY), op)
	}
	name := model.Schema + "." + model.Name
	denied := fmt.Errorf(message(p.Messages.Denied, MSG_READ_DENIED), name)
	if isSystemSchema(model.Schema) {
		return denied
	}
	if !slices.ContainsFunc(p.Schemas, func(schema string) bool { return strings.EqualFold(schema, model.Schema) }) {
		return denied
	}
	if slices.ContainsFunc(p.Deny, func(table string) bool { return strings.EqualFold(strings.TrimSpace(table), name) }) {
		return denied
	}

	return nil
}

/**
* options: opts for QueryUntrusted under the policy: its schemas, its Authorize (and the one of opts, if any) and no
* scripts, administration, define, programs nor hidden writes.
* @param opts QueryOptions
* @return QueryOptions
**/
func (p ReadPolicy) options(opts QueryOptions) QueryOptions {
	extra := opts.Authorize
	opts.Schemas = slices.Clone(p.Schemas)
	opts.Authorize = func(model *Model, op string) error {
		if err := p.authorize(model, op); err != nil {
			return err
		}
		if extra != nil {
			return extra(model, op)
		}
		return nil
	}
	opts.AllowScripts = false
	opts.AllowAdmin = false
	opts.AllowDefine = false
	opts.AllowPrograms = false
	opts.AllowHiddenWrite = false
	return opts
}

/**
* queryRead: Runs value under the policy: readQuery first, then QueryUntrusted with options.
* @param tx *Tx, value any, policy ReadPolicy, opts QueryOptions
* @return et.Items, error
**/
func (s *DB) queryRead(tx *Tx, value any, policy ReadPolicy, opts QueryOptions) (et.Items, error) {
	query, err := policy.readQuery(value)
	if err != nil {
		return et.Items{}, err
	}

	return s.queryUntrusted(tx, query, policy.options(opts))
}
