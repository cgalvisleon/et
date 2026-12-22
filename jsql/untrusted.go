package jsql

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/reg"
)

/**
* Untrusted queries (spec §12, F-67): QueryUntrusted runs a JSQL descriptor that comes from outside the service (a client,
* an agent) under limits that DB.Query does not apply: no scripts, administration, define nor programs unless allowed;
* only defined models or the schemas of Schemas, never a system schema; no hidden field in select, where, order or group,
* nor in the data of a command unless AllowHiddenWrite; capped rows, steps, turns, in lists, searches and the validate
* rules of a define; update and delete need a where. DB.Query stays as it is.
**/

// QueryOptions: what QueryUntrusted lets a descriptor do
type QueryOptions struct {
	AllowScripts     bool                                // before_*/after_* triggers of a command and script steps
	AllowAdmin       bool                                // drop, truncate, create and alter
	AllowDefine      bool                                // define, never over a model already defined
	AllowPrograms    bool                                // steps
	AllowHiddenWrite bool                                // hidden fields of a model in the data of insert, update, upsert and bulk
	Authorize        func(model *Model, op string) error // called for every model it reads (op select) or writes (insert, update, delete, upsert, bulk)
	Schemas          []string                            // schemas whose tables, defined in this process or not, it may use; empty: only defined models
	MaxRows          int                                 // rows of a query or command (0: the DB record limit, or 1000)
	MaxSteps         int                                 // steps and for turns of a program (0: 1000)
	MaxIn            int                                 // values of an in / not_in condition (0: 1000)
	MaxSearch        int                                 // characters of a search text (0: 1000)
	Timeout          time.Duration                       // the longest a program runs (0: 30s)
	MaxRelations     int                                 // details, masters and rollups one select resolves (0: 10)
	MaxDepth         int                                 // levels of relations: a relation of a relation is 2 (0: 2)
	MaxDetailRows    int                                 // rows a detail, master or rollup loads per parent; a page past them is empty (0: 100)
	Auth             et.Json                             // the values of the {{auth.x}} of the tags it selects (the token of who asks); nil: empty
}

const (
	defaultUntrustedSteps   = 1000
	defaultUntrustedIn      = 1000
	defaultUntrustedSearch  = 1000
	defaultUntrustedTimeout = 30 * time.Second
	defaultUntrustedRels    = 10
	defaultUntrustedDepth   = 2
	defaultUntrustedDetail  = 100
	maxUntrustedPattern     = 1000 // characters of the pattern of a validate rule in a define
)

// systemSchemas: catalogs of the engines that an untrusted query never reads
var systemSchemas = []string{"information_schema", "mysql", "sys", "performance_schema", "system", "sqlite_master"}

/**
* guard: The limits of one untrusted query; a nil guard (DB.Query) allows everything.
**/
type guard struct {
	db      *DB
	opts    QueryOptions
	started time.Time
	depth   int // levels of relations above the query that holds this guard (0: the query of the descriptor)
}

/**
* queryUntrusted: Runs a JSQL descriptor from outside the service under the limits of opts.
* @param tx *Tx, sql et.Json, opts QueryOptions
* @return et.Items, error
**/
func (s *DB) queryUntrusted(tx *Tx, sql et.Json, opts QueryOptions) (et.Items, error) {
	g := &guard{db: s, opts: opts, started: time.Now()}
	return s.queryJsonWith(tx, sql, g)
}

/**
* child: The guard of the queries that resolve the relations of a query: one level deeper (nil without guard).
* @return *guard
**/
func (g *guard) child() *guard {
	if g == nil {
		return nil
	}
	result := *g
	result.depth++
	return &result
}

/**
* checkRelations: Once the SQL of a query is built (the driver fills Details, Masters and Rollups from its selects),
* caps how many relations it resolves and how deep, and authorizes the models they read.
* @param q *Query
* @return error
**/
func (g *guard) checkRelations(q *Query) error {
	if g == nil {
		return nil
	}
	n := len(q.Details) + len(q.Masters) + len(q.Rollups)
	if n == 0 {
		return nil
	}
	maxRelations := g.opts.MaxRelations
	if maxRelations <= 0 {
		maxRelations = defaultUntrustedRels
	}
	if n > maxRelations {
		return fmt.Errorf(MSG_UNTRUSTED_LIMIT, "relations", maxRelations)
	}
	maxDepth := g.opts.MaxDepth
	if maxDepth <= 0 {
		maxDepth = defaultUntrustedDepth
	}
	if g.depth+1 > maxDepth {
		return fmt.Errorf(MSG_UNTRUSTED_LIMIT, "relation depth", maxDepth)
	}
	models := []*From{}
	for _, detail := range q.Details {
		models = append(models, detail.To)
	}
	for _, master := range q.Masters {
		models = append(models, master.To, master.Bridge)
	}
	for _, rollup := range q.Rollups {
		models = append(models, rollup.To)
	}
	for _, from := range models {
		if from == nil || from.Model == nil {
			continue
		}
		if err := g.authorize(from.Model, "select"); err != nil {
			return err
		}
	}
	return nil
}

/**
* detailRows: The rows a detail, master or rollup loads per parent under the guard (0 without guard: no cap).
* @return int
**/
func (g *guard) detailRows() int {
	if g == nil {
		return 0
	}
	if g.opts.MaxDetailRows > 0 {
		return g.opts.MaxDetailRows
	}
	return defaultUntrustedDetail
}

/**
* untrustedSQLError: An error of the database in an untrusted query. Its text says only that the database refused
* the request and a reference; the error of the driver (with the names of tables and columns) goes to the log with
* that reference, and Unwrap gives it to the service that called QueryUntrusted (errors.As).
**/
type untrustedSQLError struct {
	ref string
	err error
}

func (e *untrustedSQLError) Error() string { return fmt.Sprintf(MSG_UNTRUSTED_SQL, e.ref) }
func (e *untrustedSQLError) Unwrap() error { return e.err }

/**
* sqlError: Under a guard, hides the error of the driver behind untrustedSQLError and logs it whole; without guard
* (DB.Query) the error goes as it is.
* @param err error
* @return error
**/
func (g *guard) sqlError(err error) error {
	if g == nil || err == nil {
		return err
	}
	var hidden *untrustedSQLError
	if errors.As(err, &hidden) {
		return err
	}
	ref := reg.ULID()
	logs.Errorf("untrusted query %s: %v", ref, err)
	return &untrustedSQLError{ref: ref, err: err}
}

/**
* allow: Whether the descriptor may use a kind: steps, scripts, define or an administration op.
* @param kind string
* @return error
**/
func (g *guard) allow(kind string) error {
	if g == nil {
		return nil
	}
	allowed := false
	switch kind {
	case "steps":
		allowed = g.opts.AllowPrograms
	case "scripts":
		allowed = g.opts.AllowScripts
	case "define":
		allowed = g.opts.AllowDefine
	default:
		allowed = g.opts.AllowAdmin
	}
	if !allowed {
		return fmt.Errorf(MSG_UNTRUSTED_DENIED, kind)
	}
	return nil
}

/**
* resolveModel: The model of a reference (modelOf) checked by the guard: never a system schema, and a table not
* defined in this process only in the schemas of QueryOptions.Schemas.
* @param ref jsonFrom, defaultSchema string, g *guard
* @return *Model, error
**/
func (s *DB) resolveModel(ref jsonFrom, defaultSchema string, g *guard) (*Model, error) {
	if g == nil {
		return s.modelOf(ref, defaultSchema)
	}
	schema := ref.Schema
	if schema == "" {
		schema = defaultSchema
	}
	if schema != "" {
		if isSystemSchema(schema) {
			return nil, fmt.Errorf(MSG_UNTRUSTED_SCHEMA, schema)
		}
		// A model read from the catalog by an earlier trusted query is not a defined one: its schema must be allowed
		if model, err := s.GetModel(schema, ref.Model); (err != nil || model.isReflected()) && !g.schemaAllowed(schema) {
			return nil, fmt.Errorf(MSG_UNTRUSTED_SCHEMA, schema)
		}
	}
	model, err := s.modelOf(ref, defaultSchema)
	if err != nil {
		return nil, err
	}
	if isSystemSchema(model.Schema) || (model.isReflected() && !g.schemaAllowed(model.Schema)) {
		return nil, fmt.Errorf(MSG_UNTRUSTED_SCHEMA, model.Schema)
	}
	return model, nil
}

/**
* schemaAllowed: Whether QueryOptions.Schemas lists the schema (case-insensitive).
* @param schema string
* @return bool
**/
func (g *guard) schemaAllowed(schema string) bool {
	return slices.ContainsFunc(g.opts.Schemas, func(name string) bool { return strings.EqualFold(name, schema) })
}

/**
* isSystemSchema: Whether a schema is a catalog of the engine (pg_*, information_schema, mysql, sys…).
* @param schema string
* @return bool
**/
func isSystemSchema(schema string) bool {
	name := strings.ToLower(strings.TrimSpace(schema))
	return strings.HasPrefix(name, "pg_") || slices.Contains(systemSchemas, name)
}

/**
* authorize: Calls QueryOptions.Authorize for a model and an operation.
* @param model *Model, op string
* @return error
**/
func (g *guard) authorize(model *Model, op string) error {
	if g == nil || g.opts.Authorize == nil {
		return nil
	}
	return g.opts.Authorize(model, op)
}

/**
* maxRows: The rows a query or command may give or touch.
* @return int
**/
func (g *guard) maxRows() int {
	switch {
	case g.opts.MaxRows > 0:
		return g.opts.MaxRows
	case g.db != nil && g.db.RecordLimit > 0:
		return g.db.RecordLimit
	}
	return defaultRecordLimit
}

/**
* capSteps: The steps (or for turns) a program may run: the asked ones, at most MaxSteps; unchanged without guard.
* @param asked int
* @return int
**/
func (g *guard) capSteps(asked int) int {
	if g == nil {
		return asked
	}
	limit := g.opts.MaxSteps
	if limit <= 0 {
		limit = defaultUntrustedSteps
	}
	if asked <= 0 || asked > limit {
		return limit
	}
	return asked
}

/**
* startProgram: Starts the clock of a program (its Timeout counts from here).
**/
func (g *guard) startProgram() {
	if g != nil {
		g.started = time.Now()
	}
}

/**
* checkTime: Fails once a program ran over QueryOptions.Timeout.
* @return error
**/
func (g *guard) checkTime() error {
	if g == nil {
		return nil
	}
	timeout := g.opts.Timeout
	if timeout <= 0 {
		timeout = defaultUntrustedTimeout
	}
	if time.Since(g.started) > timeout {
		return fmt.Errorf(MSG_UNTRUSTED_TIMEOUT, timeout)
	}
	return nil
}

/**
* checkQuery: Checks a query loaded from JSON: authorization of each model, no hidden field, capped rows, in lists and
* searches.
* @param q *Query
* @return error
**/
func (g *guard) checkQuery(q *Query) error {
	if g == nil {
		return nil
	}
	for _, from := range q.Froms {
		if err := g.authorize(from.Model, "select"); err != nil {
			return err
		}
	}
	for _, join := range q.Joins {
		if err := g.authorize(join.To.Model, "select"); err != nil {
			return err
		}
	}

	fields := slices.Clone(q.Selects)
	fields = append(fields, q.GroupsBy...)
	for _, order := range q.OrdersBy {
		fields = append(fields, order.Name)
	}
	conditions := slices.Clone(q.Conditions)
	conditions = append(conditions, q.Havings...)
	if q.fullText != nil {
		conditions = append(conditions, q.fullText)
	}
	for _, join := range q.Joins {
		conditions = append(conditions, join.Condition...)
		for _, cond := range join.Condition {
			if text, ok := cond.Value.Value.(string); ok && strings.Contains(text, ".") {
				fields = append(fields, text) // a join compares "alias.field" values as columns
			}
		}
	}
	for _, cond := range conditions {
		fields = append(fields, conditionFields(cond)...)
	}
	for _, field := range fields {
		if err := g.checkHidden(q, field); err != nil {
			return err
		}
	}
	if err := g.checkConditions(conditions); err != nil {
		return err
	}

	max := g.maxRows()
	if q.Rows <= 0 || q.Rows > max {
		q.Rows = max
	}
	q.MaxRows = max
	q.unlimited = false
	if q.Offset < 0 {
		q.Offset = 0
	}
	return nil
}

/**
* conditionFields: The fields a condition names: its field and a {"field": …} value.
* @param cond *et.Condition
* @return []string
**/
func conditionFields(cond *et.Condition) []string {
	result := []string{}
	switch v := cond.Field.Value.(type) {
	case et.Field:
		result = append(result, v.Str())
	case string:
		result = append(result, v)
	}
	if v, ok := cond.Value.Value.(et.Field); ok {
		result = append(result, v.Str())
	}
	return result
}

/**
* checkHidden: Fails when a field reference names a hidden field of its model (or its whole source field, which
* holds the hidden attributes).
* @param q *Query, ref string
* @return error
**/
func (g *guard) checkHidden(q *Query, ref string) error {
	def, ok := et.ToField(ref)
	if !ok {
		return nil
	}
	from := q.getFrom(def.Source)
	if from == nil || from.Model == nil {
		return nil
	}
	model := from.Model
	name := strings.Split(def.Name, "->")[0]
	if slices.Contains(model.Hiddens, name) || (name == model.SourceField && len(model.Hiddens) > 0) {
		return fmt.Errorf(MSG_UNTRUSTED_HIDDEN, ref)
	}
	if search, ok := model.getSearch(name); ok {
		for _, field := range search.Fields {
			if slices.Contains(model.Hiddens, field) {
				return fmt.Errorf(MSG_UNTRUSTED_HIDDEN, field)
			}
		}
	}
	return nil
}

/**
* checkConditions: Caps the values of in / not_in lists and the text of searches.
* @param conditions []*et.Condition
* @return error
**/
func (g *guard) checkConditions(conditions []*et.Condition) error {
	maxIn := g.maxIn()
	maxSearch := g.opts.MaxSearch
	if maxSearch <= 0 {
		maxSearch = defaultUntrustedSearch
	}
	for _, cond := range conditions {
		switch cond.Operator {
		case et.IN, et.NOT_IN:
			if n := lengthOf(cond.Value.Value); n > maxIn {
				return fmt.Errorf(MSG_UNTRUSTED_LIMIT, "in", maxIn)
			}
		case et.SEARCH:
			if text, _, ok := SearchOf(cond); ok && len([]rune(text)) > maxSearch {
				return fmt.Errorf(MSG_UNTRUSTED_LIMIT, "search", maxSearch)
			}
		}
	}
	return nil
}

/**
* maxIn: The most values of an in list (or of the values of a validate rule): MaxIn, or 1000.
* @return int
**/
func (g *guard) maxIn() int {
	if g.opts.MaxIn <= 0 {
		return defaultUntrustedIn
	}
	return g.opts.MaxIn
}

/**
* lengthOf: The length of a list value (0 for anything else).
* @param value any
* @return int
**/
func lengthOf(value any) int {
	rv := reflect.ValueOf(value)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		return rv.Len()
	}
	return 0
}

/**
* checkCommand: Checks a command descriptor before it is built: authorization, no scripts unless allowed, no hidden
* field in its where nor in its data (unless AllowHiddenWrite), a where for update and delete, and at most MaxRows rows
* of bulk data.
* @param model *Model, kind string, desc et.Json
* @return error
**/
func (g *guard) checkCommand(model *Model, kind string, desc et.Json) error {
	if g == nil {
		return nil
	}
	if err := g.authorize(model, kind); err != nil {
		return err
	}
	for key, value := range desc {
		if isScriptKey(key) && lengthOf(value) > 0 {
			if err := g.allow("scripts"); err != nil {
				return err
			}
		}
	}
	where := desc.ArrayJson("where")
	if (kind == "update" || kind == "delete") && len(where) == 0 {
		return fmt.Errorf(MSG_UNTRUSTED_WHERE, kind)
	}
	conditions, err := et.ToConditions(where)
	if err != nil {
		return err
	}
	q := newQuery(model)
	for _, cond := range conditions {
		for _, field := range conditionFields(cond) {
			if err := g.checkHidden(q, field); err != nil {
				return err
			}
		}
	}
	if err := g.checkConditions(conditions); err != nil {
		return err
	}
	if kind == "bulk" && len(desc.ArrayJson("data")) > g.maxRows() {
		return fmt.Errorf(MSG_UNTRUSTED_LIMIT, "bulk", g.maxRows())
	}
	return g.checkHiddenData(model, kind, desc)
}

/**
* checkHiddenData: Fails when the data of a command writes a hidden field of the model: a key, a nested key
* ("field->…") whose root is hidden, or a hidden key inside the source field. AllowHiddenWrite lets it pass.
* @param model *Model, kind string, desc et.Json
* @return error
**/
func (g *guard) checkHiddenData(model *Model, kind string, desc et.Json) error {
	if g.opts.AllowHiddenWrite || len(model.Hiddens) == 0 || kind == "delete" {
		return nil
	}
	rows := []et.Json{desc.Json("data")}
	if kind == "bulk" {
		rows = desc.ArrayJson("data")
	}
	for _, row := range rows {
		for key, value := range row {
			name := strings.TrimSpace(strings.Split(key, "->")[0])
			if slices.Contains(model.Hiddens, name) {
				return fmt.Errorf(MSG_UNTRUSTED_HIDDEN, key)
			}
			if source, ok := jsonOf(value); ok && name == model.SourceField {
				for _, hidden := range model.Hiddens {
					if _, ok := source[hidden]; ok {
						return fmt.Errorf(MSG_UNTRUSTED_HIDDEN, hidden)
					}
				}
			}
		}
	}
	return nil
}

/**
* checkCommandRows: Caps the rows an update, delete or upsert works on (limit 0 or over MaxRows → MaxRows).
* @param command *Command
* @return error
**/
func (g *guard) checkCommandRows(command *Command) error {
	if g == nil || command.Type == INSERT || command.Type == BULK {
		return nil
	}
	if rows := command.rowsLimit(); rows <= 0 || rows > g.maxRows() {
		command.Limit(g.maxRows())
	}
	return nil
}

/**
* checkDefine: A define may run only when allowed, in a schema of Schemas or one the DB already has, never a system
* schema, never over a model already defined, and with capped validate rules.
* @param db *DB, define Define
* @return error
**/
func (g *guard) checkDefine(db *DB, define Define) error {
	if g == nil {
		return nil
	}
	if err := g.allow("define"); err != nil {
		return err
	}
	if isSystemSchema(define.Schema) {
		return fmt.Errorf(MSG_UNTRUSTED_SCHEMA, define.Schema)
	}
	if _, ok := db.lookupSchema(define.Schema); !ok && !g.schemaAllowed(define.Schema) {
		return fmt.Errorf(MSG_UNTRUSTED_SCHEMA, define.Schema)
	}
	if _, err := db.GetModel(define.Schema, define.Name); err == nil {
		return fmt.Errorf(MSG_UNTRUSTED_REDEFINE, define.Schema+"."+define.Name)
	}
	return g.checkRules(define.Columns)
}

/**
* checkRules: Caps the validate rules of the columns of a define: values with at most MaxIn items and a pattern of at
* most 1000 characters.
* @param columns []Column
* @return error
**/
func (g *guard) checkRules(columns []Column) error {
	for _, column := range columns {
		if n := lengthOf(column.Validate["values"]); n > g.maxIn() {
			return fmt.Errorf(MSG_UNTRUSTED_RULE, "values", column.Name, g.maxIn())
		}
		if n := len([]rune(column.Validate.Str("pattern"))); n > maxUntrustedPattern {
			return fmt.Errorf(MSG_UNTRUSTED_RULE, "pattern", column.Name, maxUntrustedPattern)
		}
	}
	return nil
}
