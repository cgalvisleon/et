package jsql

import (
	"database/sql"
	"time"

	"github.com/cgalvisleon/et/et"
)

// catalog.go is the public API of jsql. Every exported function and method is declared
// here as a thin wrapper over its private implementation in the rest of the package,
// so the whole surface of the package can be read in one place, grouped by functionality.
//
// Índice de la API pública (funciones y métodos por sección; cuenta del 2026-11-14):
//
//	#   Sección                         Cantidad
//	1   Conexión y base de datos        23
//	2   Definición de modelos (DDL)     30
//	3   Relaciones y campos calculados  21
//	4   Consultas                       50
//	5   Condiciones                     19
//	6   Comandos                        18
//	7   Triggers                        22
//	8   Transacciones                   4
//	9   Series                          16
//	10  Auditoría                       3
//	11  Utilidades                      30
//	    Total                           236
//
// Exportan directo, fuera de este archivo, lo que es de su propio archivo: connection.go (los tipos de
// conexión, ConnectionFromJson, TimeoutContext, Tester, TestConnection, Probe, RootAttribs, AttribsAtRoot), wrapper.go (Wrapper,
// BindWrapper, ToJsMapWrapper), define.go (ToArrayAny), helpers.go (Bind), model.go (Replace),
// query.go (HasStar, StarFields, SourceHiddens) y search.go (TextSearch, DefSearch, Indexer, IndexApplier, LikeSearch,
// INDEX_TRGM, FULL_TEXT, SEARCH_LANG_SIMPLE).

// =============================================================================
// 1. Conexión y base de datos (23)
// =============================================================================

/**
* NewDB: Creates a DB for the driver of params without initializing it (call Init afterwards).
* @param params ConnectParams
* @return *DB, error
**/
func NewDB(params ConnectParams) (*DB, error) {
	return newDB(params)
}

/**
* LoadDb: Rebuilds a DB (connection, schemas and audit log) from its ToJson, without Init.
* @param params et.Json
* @return *DB, error
**/
func LoadDb(params et.Json) (*DB, error) {
	return loadDb(params)
}

/**
* GetConnection: Returns the connection by driver and host.
* @param driver, host string
* @return Connection, error
**/
func GetConnection(driver, host string) (Connection, error) {
	return getConnection(driver, host)
}

/**
* ToJson: Returns the DB metadata as an et.Json map.
* @return et.Json
**/
func (s *DB) ToJson() et.Json {
	return s.toJson()
}

/**
* Init: Opens the driver connection and initializes every schema already defined; a no-op once connected.
* @return error
**/
func (s *DB) Init() error {
	return s.init()
}

/**
* Close: Closes the underlying *sql.DB connection pool.
* @return error
**/
func (s *DB) Close() error {
	return s.close()
}

/**
* SetDebug: Sets the debug flag to the given value.
* @param debug bool
**/
func (s *DB) SetDebug(debug bool) {
	s.setDebug(debug)
}

/**
* Debug: Enables debug logging for all queries and commands.
**/
func (s *DB) Debug() {
	s.debug()
}

/**
* SqlTx: Executes a SQL query inside the given transaction (or directly on the pool if nil).
* @param tx *Tx, query string, args ...any
* @return et.Items, error
**/
func (s *DB) SqlTx(tx *Tx, query string, arg ...any) (et.Items, error) {
	return s.sqlTx(tx, query, arg...)
}

/**
* MaxOpenConns: How many connections the pool may open (0: no limit, or the database is not connected).
* @return int
**/
func (s *DB) MaxOpenConns() int {
	if s.db == nil {
		return 0
	}
	return s.db.Stats().MaxOpenConnections
}

/**
* Sql: Executes a SQL query directly on the DB (no transaction).
* @param query string, args ...any
* @return et.Items, error
**/
func (s *DB) Sql(query string, args ...any) (et.Items, error) {
	return s.sql(query, args...)
}

/**
* Register: Registers a Driver implementation under the given name so jsql can resolve it by config.
* @param name string
* @param driver Driver
**/
func Register(name string, driver Driver) {
	register(name, driver)
}

/**
* Query: Executes a query.
* @param sql et.Json
* @return et.Items, error
**/
func (s *DB) Query(sql et.Json) (et.Items, error) {
	return s.queryJson(sql)
}

/**
* QueryTx: Runs a query or command described in JSON within the transaction tx.
* @param tx *Tx, sql et.Json
* @return et.Items, error
**/
func (s *DB) QueryTx(tx *Tx, sql et.Json) (et.Items, error) {
	return s.queryJsonTx(tx, sql)
}

/**
* QueryUntrusted: Runs a JSQL descriptor that comes from outside the service (a client, an agent) under the limits of
* opts: no scripts, administration, define nor programs unless allowed, allowed schemas only, no hidden fields, capped
* rows and lists, a where for update and delete. Query stays the trusted entry.
* @param sql et.Json, opts QueryOptions
* @return et.Items, error
**/
func (s *DB) QueryUntrusted(sql et.Json, opts QueryOptions) (et.Items, error) {
	return s.queryUntrusted(nil, sql, opts)
}

/**
* QueryUntrustedTx: QueryUntrusted within the transaction tx.
* @param tx *Tx, sql et.Json, opts QueryOptions
* @return et.Items, error
**/
func (s *DB) QueryUntrustedTx(tx *Tx, sql et.Json, opts QueryOptions) (et.Items, error) {
	return s.queryUntrusted(tx, sql, opts)
}

/**
* QueryRead: Runs a read-only descriptor from outside the service (an object or its JSON text) under policy: only a
* query with from, select on the allowed schemas outside the denied tables, and the limits of opts.
* @param value any, policy ReadPolicy, opts QueryOptions
* @return et.Items, error
**/
func (s *DB) QueryRead(value any, policy ReadPolicy, opts QueryOptions) (et.Items, error) {
	return s.queryRead(nil, value, policy, opts)
}

/**
* QueryReadTx: QueryRead within the transaction tx.
* @param tx *Tx, value any, policy ReadPolicy, opts QueryOptions
* @return et.Items, error
**/
func (s *DB) QueryReadTx(tx *Tx, value any, policy ReadPolicy, opts QueryOptions) (et.Items, error) {
	return s.queryRead(tx, value, policy, opts)
}

/**
* ReadQuery: The descriptor of value (an object or its JSON text) when it only reads: it has from and no command key
* (insert, update, delete, upsert, bulk, drop, truncate, create, alter, define, steps).
* @param value any
* @return et.Json, error
**/
func (p ReadPolicy) ReadQuery(value any) (et.Json, error) {
	return p.readQuery(value)
}

/**
* Authorize: Whether the policy lets a descriptor run op on model (QueryOptions.Authorize).
* @param model *Model, op string
* @return error
**/
func (p ReadPolicy) Authorize(model *Model, op string) error {
	return p.authorize(model, op)
}

/**
* Options: opts for QueryUntrusted under the policy: its schemas and Authorize, without scripts, admin, define,
* programs nor hidden writes.
* @param opts QueryOptions
* @return QueryOptions
**/
func (p ReadPolicy) Options(opts QueryOptions) QueryOptions {
	return p.options(opts)
}

/**
* ConnectTo: Creates the DB from params and opens its connection (Init).
* @param params ConnectParams
* @return *DB, error
**/
func ConnectTo(params ConnectParams) (*DB, error) {
	return connectTo(params)
}

/**
* LoadTo: Connects to the database dbName with the DB_* settings; hostName overrides DB_HOST.
* @param dbName string, hostName ...string
* @return *DB, error
**/
func LoadTo(dbName string, hostName ...string) (*DB, error) {
	return loadTo(dbName, hostName...)
}

/**
* Load: Connects to the default database reading configuration from environment variables.
* @return *DB, error
**/
func Load() (*DB, error) {
	return load()
}

/**
* CreateDB: Creates the database of the connection params with the driver, when it does not exist.
* @param connection *ConnectParams, timeout ...time.Duration (none or 0: no timeout)
* @return error
**/
func CreateDB(connection *ConnectParams, timeout ...time.Duration) error {
	return createDB(connection, timeout...)
}

/**
* DropDB: Closes the connection pool (if open) and drops the database of the connection params with the driver.
* @param db *DB, timeout ...time.Duration (none or 0: no timeout)
* @return error
**/
func DropDB(db *DB, timeout ...time.Duration) error {
	return dropDB(db, timeout...)
}

// =============================================================================
// 2. Definición de modelos (DDL) (30)
// =============================================================================

/**
* NewModel: Returns (or creates) a Model under the given schema name.
* @param schema, name string, version int, userId string
* @return *Model, error
**/
func (s *DB) NewModel(schema, name string, version int, userId string) *Model {
	return s.newModel(schema, name, version, userId)
}

/**
* RemoveModel: Drops the model's table and removes the model from its schema.
* @param schema, name string
* @return error
**/
func (s *DB) RemoveModel(schema, name string) error {
	return s.removeModel(schema, name)
}

/**
* GetModel: Looks up a model by schema and name, returning an error if not found.
* @param schema, name string
* @return *Model, error
**/
func (s *DB) GetModel(schema, name string) (*Model, error) {
	return s.getModel(schema, name)
}

/**
* ForgetReflected: Removes from memory the models read from the catalog (tables this process did not define) of a
* schema, or of every schema with ""; the next query that names one reads it again. Returns how many it removed.
* @param schema string
* @return int
**/
func (s *DB) ForgetReflected(schema string) int {
	return s.forgetReflected(schema)
}

/**
* ForgetModel: Removes a model from memory, defined or read from the catalog, without touching its table (RemoveModel drops
* it); the next query that names it reads it from the catalog. Returns whether it was there.
* @param schema, name string
* @return bool
**/
func (s *DB) ForgetModel(schema, name string) bool {
	model, err := s.getModel(schema, name)
	if err != nil {
		return false
	}
	s.forgetModel(model)
	return true
}

/**
* SetReflectTTL: How long a model read from the catalog is kept before the next query reads it again (0: forever,
* the default; DB_REFLECT_TTL in seconds).
* @param ttl time.Duration
**/
func (s *DB) SetReflectTTL(ttl time.Duration) {
	s.setReflectTTL(ttl)
}

/**
* ApplySearchIndexes: Creates the missing or invalid search and trgm indexes of the model and drops the orphan search
* indexes jsql made, even with DB_SEARCH_INDEXES=off (for a maintenance window); in Postgres without blocking writes.
* @param model *Model
* @return error
**/
func (s *DB) ApplySearchIndexes(model *Model) error {
	return s.applySearchIndexes(model)
}

/**
* Define: Creates (or replaces) a model from a declarative definition.
* @param define Define
* @return *Model, error
**/
func (s *DB) Define(define Define) (*Model, error) {
	return s.define(define)
}

/**
* DefineSource: Defines the source column for the model.
* @return *Column
**/
func (s *Model) DefineSource() *Column {
	return s.defineSource()
}

/**
* DefineIdxField: Defines the idx field column for the model.
* @return *Index
**/
func (s *Model) DefineIdxField() *Index {
	return s.defineIdxField()
}

/**
* DefineSearch: Defines a text search of the model (spec §6.1): a virtual field name over fields (columns or attributes
* of the SourceField) with the lang of its queries (ISO code or engine configuration; empty: DB_SEARCH_LANG or
* spanish), indexed by the driver.
* @param name, lang string, fields ...string
* @return *TextSearch, error
**/
func (s *Model) DefineSearch(name, lang string, fields ...string) (*TextSearch, error) {
	return s.defineSearch(name, lang, nil, fields...)
}

/**
* DefineSearchLangs: Sets the langs a search of the model is indexed in besides its lang (one index per lang in
* Postgres); lang, when it is not empty, also replaces the lang of the search.
* @param name, lang string, langs ...string
* @return *TextSearch, error
**/
func (s *Model) DefineSearchLangs(name, lang string, langs ...string) (*TextSearch, error) {
	return s.defineSearchLangs(name, lang, langs...)
}

/**
* DefineFullText: Defines the search of the model, full_text (the key "search" of a query), over fields; a full_text
* already defined keeps its langs.
* @param fields ...string
* @return *TextSearch, error
**/
func (s *Model) DefineFullText(fields ...string) (*TextSearch, error) {
	return s.defineFullText(fields...)
}

/**
* DefineFullTextLang: Sets the lang of the full_text of the model (empty keeps it) and the langs it is indexed in
* besides it; MSG_FULLTEXT_UNDEFINED without full_text.
* @param lang string, langs ...string
* @return *TextSearch, error
**/
func (s *Model) DefineFullTextLang(lang string, langs ...string) (*TextSearch, error) {
	return s.defineSearchLangs(FULL_TEXT, lang, langs...)
}

/**
* DefineIndex: Defines a new index column for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Index
**/
func (s *Model) DefineIndex(name string, tp et.TypeData, defaultValue any) *Index {
	return s.defineIndex(name, tp, defaultValue)
}

/**
* DefinePrimaryKey: Defines a new primary key column for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Index
**/
func (s *Model) DefinePrimaryKey(name string, tp et.TypeData, defaultValue any) *Index {
	return s.definePrimaryKey(name, tp, defaultValue)
}

/**
* DefineForeignKeys: Defines a new foreign key column for the model.
* @param to *Model, keys map[string]string, onDeleteCascade bool, onUpdateCascade bool
* @return *Detail
**/
func (s *Model) DefineForeignKeys(to *Model, keys map[string]string, onDeleteCascade, onUpdateCascade bool) *Detail {
	return s.defineForeignKeys(to, keys, onDeleteCascade, onUpdateCascade)
}

/**
* DefineUnique: Defines a new unique index for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Index
**/
func (s *Model) DefineUnique(name string, tp et.TypeData, defaultValue any) *Index {
	return s.defineUnique(name, tp, defaultValue)
}

/**
* DefineRequired: Defines a new required column for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Index
**/
func (s *Model) DefineRequired(name string, tp et.TypeData, defaultValue any) *Index {
	return s.defineRequired(name, tp, defaultValue)
}

/**
* DefineOmitUpdate: Adds columns or attributes that update commands must not change (e.g. created_at,
* created_by). They are kept as they were even when the data or a before-update trigger changes them.
* @param names ...string
* @return *Model
**/
func (s *Model) DefineOmitUpdate(names ...string) *Model {
	return s.defineOmitUpdate(names...)
}

/**
* DefineValidate: Sets the rules of et/validator (the keys of a field of validator.ByJson: is_email, max_length…) that
* the data written in a column or attribute must meet. Every command checks them after its before triggers; an update,
* only on the fields that change. Empty rules remove them.
* @param name string, rules et.Json
* @return error: an unknown rule, an invalid pattern, required, or a column that does not store data
**/
func (s *Model) DefineValidate(name string, rules et.Json) error {
	return s.defineValidate(name, rules)
}

/**
* DefineHidden: Defines a new hidden column for the model.
* @param name ...string
**/
func (s *Model) DefineHidden(name ...string) {
	s.defineHidden(name...)
}

/**
* DefineColumn: Defines a new column for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Column
**/
func (s *Model) DefineColumn(name string, tp et.TypeData, defaultValue any) *Column {
	return s.defineRealColumn(name, tp, defaultValue)
}

/**
* DefineAttrib: Defines a new attribute for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Column
**/
func (s *Model) DefineAttrib(name string, tp et.TypeData, defaultValue any) *Column {
	return s.defineAttrib(name, tp, defaultValue)
}

/**
* DefineModel: Defines the standard columns for the model.
* @return *Model
**/
func (s *Model) DefineModel() *Model {
	return s.defineModel()
}

/**
* DefineModel: Defines a new model for the database.
* @param schema string, name string, version int
* @return *Model, error
**/
func (s *DB) DefineModel(schema, name string, version int, userId string) (*Model, error) {
	return s.defineModel(schema, name, version, userId)
}

/**
* DefineTenantModel: Defines a new tenant model for the database.
* @param schema string, name string, version int
* @return *Model, error
**/
func (s *DB) DefineTenantModel(schema, name string, version int, userId string) (*Model, error) {
	return s.defineTenantModel(schema, name, version, userId)
}

/**
* DefineProjectModel: Defines a new project model for the database.
* @param schema string, name string, version int
* @return *Model, error
**/
func (s *DB) DefineProjectModel(schema, name string, version int, userId string) (*Model, error) {
	return s.defineProjectModel(schema, name, version, userId)
}

/**
* GetKind: Returns the kind of the model.
* @return string
**/
func (s *Model) GetKind() string {
	return s.getKind()
}

/**
* GetSchema: Returns the schema of the model.
* @return *Schema
**/
func (s *Model) GetSchema() *Schema {
	return s.getSchema()
}

/**
* Init: Runs DDL for the model the first time it is called; subsequent calls are no-ops.
* @return error
**/
func (s *Model) Init() error {
	return s.init()
}

/**
* SetTable: Sets the model's Table (schema.name, schema_name or name, by the driver) without running DDL, for a model
* that is only queried
**/
func (s *Model) SetTable() {
	s.setTable()
}

/**
* Stricted: Enables strict mode — unknown field names are not treated as ATTRIBs.
**/
func (s *Model) Stricted() {
	s.stricted()
}

// =============================================================================
// 3. Relaciones y campos calculados (25)
// =============================================================================

/**
* DefineRollup: Defines a new rollup for the model.
* Selects are required except for RollupCount (counts rows) and RollupObject (whole row).
* An empty operation defaults to RollupObject. where filters the To model (joined to the keys with AND,
* also when it has OR); a {field: "..."} value (et.FIELD) is read from the resulting row.
* @param name string, to *Model, keys map[string]string, selects []string, operation RollupOperation, where ...*et.Condition
* @return (*Rollups, error)
**/
func (s *Model) DefineRollup(name string, to *Model, keys map[string]string, selects []string, operation RollupOperation, where ...*et.Condition) (*Rollups, error) {
	return s.defineRollup(name, to, keys, selects, operation, where)
}

/**
* DefineDetail: Defines a new detail for the model: keys join the master with the detail, rows is how
* many records are shown and selects (optional) the fields shown; without selects, all fields.
* @param name string, keys map[string]string, rows int, selects ...string
* @return (*Model, error)
**/
func (s *Model) DefineDetail(name string, keys map[string]string, rows int, selects ...string) (*Model, error) {
	return s.defineDetail(name, keys, rows, selects...)
}

/**
* DefineMaster: Defines a new master for the model through a bridge model: keys go from the master to
* the bridge, toKeys from the destination to the bridge, selects are the fields shown and rows (optional)
* how many records are shown. With rows = 1 the relation is 1 to 1 and the row gets an object;
* otherwise it gets a list (up to DB_RECORD_LIMIT when rows is not set).
* @param name string, to *Model, keys, toKeys map[string]string, selects []string, rows ...int
* @return (*Model, error)
**/
func (s *Model) DefineMaster(name string, to *Model, keys, toKeys map[string]string, selects []string, rows ...int) (*Model, error) {
	return s.defineMaster(name, to, keys, toKeys, selects, rows...)
}

/**
* DefineCalcFunc: Defines a new calculation for the model.
* @param name string, calc CalcFunction
* @return *Model
**/
func (s *Model) DefineCalcFunc(name string, calc CalcFunction) *Model {
	return s.defineCalcFunc(name, calc)
}

/**
* DefineCalc: Defines a CALC column: a JavaScript script run on each row that selects it.
* @param name, script string
* @return *Model
**/
func (s *Model) DefineCalc(name, script string) *Model {
	return s.defineCalc(name, script)
}

/**
* DefineTemplate: Defines a TEMPLATE column: a text built from other fields of the row when it is read, not stored in the
* table ("Código: {{code}}, {{name|upper}}; Clase: {{clase.name|default:\"—\"}}"). It is read like a column; it cannot
* be filtered or ordered by. Define it after the fields it uses.
* @param name, template string
* @return *Model, error
**/
func (s *Model) DefineTemplate(name, template string) (*Model, error) {
	return s.defineTemplate(name, template)
}

/**
* DefineTag: Defines a TAG column: a value taken from a REST consumption built with the data of the row ({{campo}},
* {{auth.x}}), not stored in the table; computed only when a select names it. Define it after the fields it uses.
* @param name string, config TagConfig
* @return *Model, error
**/
func (s *Model) DefineTag(name string, config TagConfig) (*Model, error) {
	return s.defineTag(name, config)
}

/**
* TestTag: Runs the consumption of a TAG column with test values and keeps the outcome in its config (Tag.Test).
* @param name string, values, auth et.Json
* @return et.Json {method, url, status, ok, value, response, error}, error
**/
func (s *Model) TestTag(name string, values, auth et.Json) (et.Json, error) {
	return s.testTag(name, values, auth)
}

/**
* TestTagConfig: Runs the consumption of a tag config with test values, without keeping it (for an editor).
* @param config TagConfig, values, auth et.Json
* @return et.Json {method, url, status, ok, value, response, error}, error
**/
func (s *Model) TestTagConfig(config TagConfig, values, auth et.Json) (et.Json, error) {
	return s.testTagConfig(config, values, auth)
}

/**
* DetailKeys: The keys of a DETAIL relation: the parent key mapped to the foreign key of the detail.
* @param key, foreignKey string
* @return map[string]string
**/
func DetailKeys(key, foreignKey string) map[string]string {
	return detailKeys(key, foreignKey)
}

/**
* RollupKeys: The keys of a ROLLUP relation: the foreign key of the model mapped to the key of the related model.
* @param key, foreignKey string
* @return map[string]string
**/
func RollupKeys(key, foreignKey string) map[string]string {
	return rollupKeys(key, foreignKey)
}

/**
* Ref: Returns the reference of the detail.
* @return et.Json
**/
func (s *Detail) Ref() et.Json {
	return s.ref()
}

/**
* GetQuery: Returns the query for the detail.
* @param item et.Json
* @return *Query
**/
func (s *Detail) GetQuery(item et.Json, page, rows int) *Query {
	return s.getQuery(item, page, rows)
}

/**
* IsAggregate: Returns true if the operation is a SQL aggregate (count, sum, avg, min, max).
* @return bool
**/
func (s RollupOperation) IsAggregate() bool {
	return s.isAggregate()
}

/**
* IsValid: Returns true if the operation is one of the defined rollup operations.
* @return bool
**/
func (s RollupOperation) IsValid() bool {
	return s.isValid()
}

/**
* Ref: Returns the reference of the master.
* @return et.Json
**/
func (s *Master) Ref() et.Json {
	return s.ref()
}

/**
* GetCalcFunc: Returns the CalcFunction for the given name, if it exists.
* @param name string
* @return CalcFunction, bool
**/
func (s *Model) GetCalcFunc(name string) (CalcFunction, bool) {
	return s.getCalcFunc(name)
}

/**
* Detail: Returns the detail for the given name.
* @param name string
* @return *Model, bool
**/
func (s *Model) Detail(name string) (*Model, bool) {
	return s.detail(name)
}

/**
* Master: Returns the master for the given name.
* @param name string
* @return *Query, bool
**/
func (s *Model) Master(name string) (*Query, bool) {
	return s.master(name)
}

/**
* Bridge: Returns the bridge for the given name.
* @param name string
* @return *Model, bool
**/
func (s *Model) Bridge(name string) (*Model, bool) {
	return s.bridge(name)
}

/**
* Ref: Returns the reference of the from.
* @return et.Json
**/
func (s *From) Ref() et.Json {
	return s.ref()
}

/**
* GetQuery: Returns the query for the rollup filtered by the keys and the where of the given row
* ({field: "..."} values are read from the row).
* Returns false when the row lacks any of the keys or of the fields its where references, so the rollup is not applied.
* @param item et.Json
* @return *Query, bool
**/
func (s *QueryRollups) GetQuery(item et.Json) (*Query, bool) {
	return s.getQuery(item)
}

/**
* OrderBy: Adds an order to the rollup, which picks the first record for RollupRow and RollupObject
* (without one the database returns any). sorted true is ascending (the default).
* @param field string, sorted ...bool
* @return *Rollups
**/
func (s *Rollups) OrderBy(field string, sorted ...bool) *Rollups {
	return s.orderBy(field, sorted...)
}

/**
* QueryRollups: Returns the rollup resolved for a query (to, keys, select, operation and where); used by the drivers
* when the select asks for it.
* @return *QueryRollups
**/
func (s *Rollups) QueryRollups() *QueryRollups {
	return s.queryRollups()
}

/**
* GetQuery: Returns the query for the detail.
* @param item et.Json
* @return *Query
**/
func (s *QueryDetail) GetQuery(item et.Json) *Query {
	return s.getQuery(item)
}

// =============================================================================
// 4. Consultas (51)
// =============================================================================

/**
* GetColumn: Returns the Column for the given name. For non-strict models with a SourceField,
* unknown names are returned as synthetic ATTRIB columns.
* @param name string
* @return *Column
**/
func (s *Model) GetColumn(name string) (*Column, bool) {
	return s.getColumn(name)
}

/**
* GetField: Returns the Field for the given name.
* @param name string
* @return *Field, bool
**/
func (s *Model) GetField(name string) (*Field, bool) {
	return s.getField(name)
}

/**
* GetFrom: Returns the From for the model.
* @return *From
**/
func (s *Model) GetFrom() *From {
	return s.getFrom()
}

/**
* As: Creates a new Query for this model with the given alias.
* @param as ...string
* @return *Query
**/
func (s *Model) As(as ...string) *Query {
	return s.as(as...)
}

/**
* Join: Creates a new Query for this model with the given model as the INNER JOIN clause.
* @param model *Model, as string, on *et.Condition
* @return *Query
**/
func (s *Model) Join(to *Model, as string, on []*et.Condition) *Query {
	return s.join(to, as, on)
}

/**
* Select: Creates a new Query for this model with the given fields as the SELECT clause.
* @param fields ...string
* @return *Query
**/
func (s *Model) Select(fields ...string) *Query {
	return s.selects(fields...)
}

/**
* Calc: Creates a new Query for this model that adds its CALC/CALCFUNC columns named in fields.
* @param fields ...string
* @return *Query
**/
func (s *Model) Calc(fields ...string) *Query {
	return s.calc(fields...)
}

/**
* Where: Creates a new Query for this model with the given condition as the first WHERE clause.
* @param cond *et.Condition
* @return *Query
**/
func (s *Model) Where(cond *et.Condition) *Query {
	return s.where(cond)
}

/**
* WhereByJson: Creates a new Query for this model with the conditions described in JSON ({field: {op: value}}, or/and).
* @param cond []et.Json
* @return *Query
**/
func (s *Model) WhereByJson(cond []et.Json) *Query {
	return s.whereByJson(cond)
}

/**
* Count: Returns the count of records in the model.
* @return (int, error)
**/
func (s *Model) Count() (int, error) {
	return s.count()
}

/**
* First: Returns the first record in the model.
* @return (et.Item, error)
**/
func (s *Model) First(n int) (et.Items, error) {
	return s.first(n)
}

/**
* Query: Creates a new Query for this model with the given condition as the first WHERE clause.
* @param query et.Json
* @return *Query
**/
func (s *Model) Query(query et.Json) *Query {
	return s.query(query)
}

/**
* NewQuery: Creates a Query with the model as the primary FROM source.
* @param model *Model, as ...string
* @return *Query
**/
func NewQuery(model *Model, as ...string) *Query {
	return newQuery(model, as...)
}

/**
* ToJson: Returns the query metadata as an et.Json map.
* @return et.Json
**/
func (s *Query) ToJson() et.Json {
	return s.toJson()
}

/**
* Debug: Enables SQL logging for this query and returns it for chaining.
* @return *Query
**/
func (s *Query) Debug() *Query {
	return s.debug()
}

/**
* Auth: Sets the values the tags of the query use as {{auth.x}} (e.g. {"Authorization": "Bearer …"}).
* @param auth et.Json
* @return *Query
**/
func (s *Query) Auth(auth et.Json) *Query {
	return s.setAuth(auth)
}

/**
* Test: Enables test mode — SQL is generated but not executed.
* @return *Query
**/
func (s *Query) Test() *Query {
	return s.test()
}

/**
* GetField: Parses a field reference with et.ToField and resolves it against the query's origins.
* Supports "field", "field:as", "from.field", "from.field:as", "agg(field)", "agg(field):as",
* "field->a->b" and the "|page:n" suffix.
* @param field string
* @return (*Field, bool)
**/
func (s *Query) GetField(field string) (*Field, bool) {
	return s.getField(field)
}

/**
* Join: Appends an INNER JOIN clause.
* @param model *Model, as string, on *et.Condition
* @return *Query
**/
func (s *Query) Join(model *Model, as string, on []*et.Condition) *Query {
	return s.joinInner(model, as, on)
}

/**
* LeftJoin: Appends a LEFT JOIN clause.
* @param model *Model, as string, on *et.Condition
* @return *Query
**/
func (s *Query) LeftJoin(model *Model, as string, on []*et.Condition) *Query {
	return s.leftJoin(model, as, on)
}

/**
* RightJoin: Appends a RIGHT JOIN clause.
* @param model *Model, as string, on *et.Condition
* @return *Query
**/
func (s *Query) RightJoin(model *Model, as string, on []*et.Condition) *Query {
	return s.rightJoin(model, as, on)
}

/**
* FullJoin: Appends a FULL JOIN clause.
* @param model *Model, as string, on *et.Condition
* @return *Query
**/
func (s *Query) FullJoin(model *Model, as string, on []*et.Condition) *Query {
	return s.fullJoin(model, as, on)
}

/**
* Select: Appends fields to the SELECT clause.
* @param fields ...string
* @return *Query
**/
func (s *Query) Select(fields ...string) *Query {
	return s.selects(fields...)
}

/**
* Calc: Appends fields to the DETAIL clause.
* @param fields ...string
* @return *Query
**/
func (s *Query) Calc(fields ...string) *Query {
	return s.calc(fields...)
}

/**
* Detail: Appends fields to the DETAIL clause.
* @param fields ...string
* @return *Query
**/
func (s *Query) Detail(fields ...string) *Query {
	return s.detail(fields...)
}

/**
* Master: Appends fields to the MASTER clause.
* @param fields ...string
* @return *Query
**/
func (s *Query) Master(fields ...string) *Query {
	return s.master(fields...)
}

/**
* Hidden: Appends fields to the HIDDEN clause.
* @param fields ...string
* @return *Query
**/
func (s *Query) Hidden(fields ...string) *Query {
	return s.hidden(fields...)
}

/**
* AddCondition: Appends a condition to the WHERE clause.
* @param cond *et.Condition
* @return *Query
**/
func (s *Query) AddCondition(cond *et.Condition) *Query {
	return s.addOneCondition(cond)
}

/**
* Where: Appends a condition to the WHERE clause and sets the active section to where.
* @param cond *et.Condition
* @return *Query
**/
func (s *Query) Where(cond *et.Condition) *Query {
	return s.where(cond)
}

/**
* WhereByJson: Appends the conditions described in JSON ({field: {op: value}}, or/and) to the WHERE clause.
* @param cond []et.Json
* @return *Query
**/
func (s *Query) WhereByJson(cond []et.Json) *Query {
	return s.whereByJson(cond)
}

/**
* And: Appends an AND condition to the active clause section (WHERE, JOIN ON, or HAVING).
* @param cond *et.Condition
* @return *Query
**/
func (s *Query) And(cond *et.Condition) *Query {
	return s.and(cond)
}

/**
* Or: Appends an OR condition to the active clause section (WHERE, JOIN ON, or HAVING).
* @param cond *et.Condition
* @return *Query
**/
func (s *Query) Or(cond *et.Condition) *Query {
	return s.or(cond)
}

/**
* GetSelectField: Returns the field of the select list whose alias is name (e.g. "n" for "count(id):n"),
* so ORDER BY can refer to a selected field or aggregate by its alias.
* @param name string
* @return *Field, bool
**/
func (s *Query) GetSelectField(name string) (*Field, bool) {
	return s.getSelectField(name)
}

/**
* Search: Searches text (web syntax) in the full_text of the model of the query, in lang (ISO code; empty: the lang
* of the full_text), with AND over the whole where; without orders it sorts by relevance. Without full_text the query
* fails with MSG_FULLTEXT_UNDEFINED.
* @param text string, lang ...string
* @return *Query
**/
func (s *Query) Search(text string, lang ...string) *Query {
	return s.setSearch(text, lang...)
}

/**
* SearchCondition: The search condition of the where over the search field name, whose text orders by relevance
* ("orders": [{"fts": false}]); without it, ordering by a search is ignored.
* @param name string
* @return *et.Condition, bool
**/
func (s *Query) SearchCondition(name string) (*et.Condition, bool) {
	return s.searchCondition(name)
}

/**
* GroupBy: Adds one or more fields to the GROUP BY clause.
* @param fields ...string
* @return *Query
**/
func (s *Query) GroupBy(fields ...string) *Query {
	return s.groupBy(fields...)
}

/**
* Having: Appends a condition to the HAVING clause and sets the active section to having.
* @param cond *et.Condition
* @return *Query
**/
func (s *Query) Having(cond *et.Condition) *Query {
	return s.having(cond)
}

/**
* Page: Sets the result offset based on the 1-based page number and current Rows limit.
* @param page int
* @return *Query
**/
func (s *Query) Page(page int) *Query {
	return s.setPage(page)
}

/**
* OrderBy: Appends a field to the ORDER BY clause; sorted=true means ASC, false means DESC.
* @param field string
* @param sorted bool
* @return *Query
**/
func (s *Query) OrderBy(field string, sorted ...bool) *Query {
	return s.orderBy(field, sorted...)
}

/**
* AllTx: Generates and executes a SELECT query inside the given transaction.
* @param tx *Tx
* @return et.Items, error
**/
func (s *Query) AllTx(tx *Tx) (et.Items, error) {
	return s.allTx(tx)
}

/**
* All: Generates and executes a SELECT query without an explicit transaction.
* @return et.Items, error
**/
func (s *Query) All() (et.Items, error) {
	return s.all()
}

/**
* OneTx: Executes the query limited to one row inside the given transaction.
* @param tx *Tx
* @return et.Item, error
**/
func (s *Query) OneTx(tx *Tx) (et.Item, error) {
	return s.oneTx(tx)
}

/**
* One: Executes the query limited to one row without an explicit transaction.
* @return et.Item, error
**/
func (s *Query) One() (et.Item, error) {
	return s.one()
}

/**
* FirstTx: Executes the query limited to the first n rows inside the given transaction.
* @param tx *Tx, n int
* @return et.Items, error
**/
func (s *Query) FirstTx(tx *Tx, n int) (et.Items, error) {
	return s.firstTx(tx, n)
}

/**
* First: Executes the query limited to the first n rows without an explicit transaction.
* @param n int
* @return et.Items, error
**/
func (s *Query) First(n int) (et.Items, error) {
	return s.first(n)
}

/**
* LimitTx: Sets the maximum number of rows to return.
* @param tx *Tx, page int, rows int
* @return et.Items, error
**/
func (s *Query) LimitTx(tx *Tx, page, rows int) (et.Items, error) {
	return s.limitTx(tx, page, rows)
}

/**
* Limit: Sets the maximum number of rows to return.
* @param page int, rows int
* @return et.Items, error
**/
func (s *Query) Limit(page, rows int) (et.Items, error) {
	return s.limit(page, rows)
}

/**
* ExistsTx: Whether any row matches the query, within the transaction tx.
* @param tx *Tx
* @return bool, error
**/
func (s *Query) ExistsTx(tx *Tx) (bool, error) {
	return s.existsTx(tx)
}

/**
* Exists: Checks if any rows match the query conditions.
* @return bool, error
**/
func (s *Query) Exists() (bool, error) {
	return s.exists()
}

/**
* CountTx: Executes the query and returns the count of matching rows within the given transaction.
* @param tx *Tx
* @return int, error
**/
func (s *Query) CountTx(tx *Tx) (int, error) {
	return s.countTx(tx)
}

/**
* Count: Executes the query and returns the count of matching rows.
* @return int, error
**/
func (s *Query) Count() (int, error) {
	return s.count()
}

// =============================================================================
// 5. Condiciones (19)
// =============================================================================

/**
* Where: Returns a WHERE condition (field = value).
* @param field, value interface{}
* @return *et.Condition
**/
func Where(field, value interface{}) *et.Condition {
	return where(field, value)
}

/**
* And: Returns a AND condition (field = value).
* @param field, operator et.Operator, value interface{}
* @return *et.Condition
**/
func And(field interface{}, operator et.Operator, value interface{}) *et.Condition {
	return and(field, operator, value)
}

/**
* Or: Returns a OR condition (field = value).
* @param field, operator et.Operator, value interface{}
* @return *et.Condition
**/
func Or(field interface{}, operator et.Operator, value interface{}) *et.Condition {
	return or(field, operator, value)
}

/**
* Eq: Returns an equality condition (field = value).
* @param field string, value interface{}
* @return *et.Condition
**/
func Eq(field string, value interface{}) *et.Condition {
	return eq(field, value)
}

/**
* Neg: Returns a not-equal condition (field <> value).
* @param field string, value interface{}
* @return *et.Condition
**/
func Neg(field string, value interface{}) *et.Condition {
	return neg(field, value)
}

/**
* Less: Returns a less-than condition (field < value).
* @param field string, value interface{}
* @return *et.Condition
**/
func Less(field string, value interface{}) *et.Condition {
	return less(field, value)
}

/**
* LessEq: Returns a less-than-or-equal condition (field <= value).
* @param field string, value interface{}
* @return *et.Condition
**/
func LessEq(field string, value interface{}) *et.Condition {
	return lessEq(field, value)
}

/**
* More: Returns a greater-than condition (field > value).
* @param field string, value interface{}
* @return *et.Condition
**/
func More(field string, value interface{}) *et.Condition {
	return more(field, value)
}

/**
* MoreEq: Returns a greater-than-or-equal condition (field >= value).
* @param field string, value interface{}
* @return *et.Condition
**/
func MoreEq(field string, value interface{}) *et.Condition {
	return moreEq(field, value)
}

/**
* Like: Returns a case-insensitive pattern match condition (field ILIKE value).
* @param field string, value interface{}
* @return *et.Condition
**/
func Like(field string, value interface{}) *et.Condition {
	return like(field, value)
}

/**
* Search: Returns a text search condition over a search of the model or a field: value has the web syntax (words,
* "phrase", -excluded, or), or is {"text": "…", "lang": "en"} with the lang of the search.
* @param field string, value interface{}
* @return *et.Condition
**/
func Search(field string, value interface{}) *et.Condition {
	return search(field, value)
}

/**
* In: Returns an inclusion condition (field IN (values...)).
* @param field string, value []interface{}
* @return *et.Condition
**/
func In(field string, value []interface{}) *et.Condition {
	return in(field, value)
}

/**
* NotIn: Returns an exclusion condition (field NOT IN (values...)).
* @param field string, value []interface{}
* @return *et.Condition
**/
func NotIn(field string, value []interface{}) *et.Condition {
	return notIn(field, value)
}

/**
* Is: Returns an IS condition (field IS value), typically used with NULL or booleans.
* @param field string, value interface{}
* @return *et.Condition
**/
func Is(field string, value interface{}) *et.Condition {
	return is(field, value)
}

/**
* IsNot: Returns an IS NOT condition (field IS NOT value).
* @param field string, value interface{}
* @return *et.Condition
**/
func IsNot(field string, value interface{}) *et.Condition {
	return isNot(field, value)
}

/**
* Null: Returns an IS NULL condition (field IS NULL).
* @param field string
* @return *et.Condition
**/
func Null(field string) *et.Condition {
	return null(field)
}

/**
* NotNull: Returns an IS NOT NULL condition (field IS NOT NULL).
* @param field string
* @return *et.Condition
**/
func NotNull(field string) *et.Condition {
	return notNull(field)
}

/**
* Between: Returns a range condition (field BETWEEN min AND max).
* @param field string, min any, max any
* @return *et.Condition
**/
func Between(field string, min, max any) *et.Condition {
	return between(field, min, max)
}

/**
* NotBetween: Returns a negated range condition (field NOT BETWEEN min AND max).
* @param field string, min any, max any
* @return *et.Condition
**/
func NotBetween(field string, min, max any) *et.Condition {
	return notBetween(field, min, max)
}

// =============================================================================
// 6. Comandos (18)
// =============================================================================

/**
* ToJson: Returns the command metadata as an et.Json map.
* @return et.Json
**/
func (s *Command) ToJson() et.Json {
	return s.toJson()
}

/**
* Debug: Enables debug mode — SQL is logged to stdout.
* @return *Command
**/
func (s *Command) Debug() *Command {
	return s.debug()
}

/**
* Test: Enables test mode — SQL is generated but not executed.
* @return *Command
**/
func (s *Command) Test() *Command {
	return s.test()
}

/**
* Where: Sets the first WHERE condition and returns the command for chaining.
* @param cond *et.Condition
* @return *Command
**/
func (s *Command) Where(cond *et.Condition) *Command {
	return s.where(cond)
}

/**
* WhereByJson: Sets the first WHERE condition and returns the command for chaining.
* @param cond []et.Json
* @return *Command
**/
func (s *Command) WhereByJson(cond []et.Json) *Command {
	return s.whereByJson(cond)
}

/**
* And: Appends a condition joined with AND to the WHERE clause.
* @param cond *et.Condition
* @return *Command
**/
func (s *Command) And(cond *et.Condition) *Command {
	return s.and(cond)
}

/**
* Or: Appends a condition joined with OR to the WHERE clause.
* @param cond *et.Condition
* @return *Command
**/
func (s *Command) Or(cond *et.Condition) *Command {
	return s.or(cond)
}

/**
* Return: Sets the fields to return in the result.
* @param fields ...string
* @return *Command
**/
func (s *Command) Return(fields ...string) *Command {
	return s.returning(fields...)
}

/**
* Limit: Sets how many rows an update or delete works on: n > 0 at most n rows, 0 every row that
* matches the where. Without Limit, DB_RECORD_LIMIT is used with a maximum of 1000.
* @param rows int
* @return *Command
**/
func (s *Command) Limit(rows int) *Command {
	return s.limit(rows)
}

/**
* ExecTx: Dispatches the command to the appropriate handler and commits if no external Tx was given.
* @param tx *Tx
* @return et.Items, error
**/
func (s *Command) ExecTx(tx *Tx) (et.Items, error) {
	return s.execTx(tx)
}

/**
* Exec: Executes the command without an explicit transaction.
* @return et.Items, error
**/
func (s *Command) Exec() (et.Items, error) {
	return s.execute()
}

/**
* OneTx: Executes the command and returns the first result within the given transaction.
* @param tx *Tx
* @return et.Item, error
**/
func (s *Command) OneTx(tx *Tx) (et.Item, error) {
	return s.oneTx(tx)
}

/**
* One: Executes the command and returns the first result without an explicit transaction.
* @return et.Item, error
**/
func (s *Command) One() (et.Item, error) {
	return s.one()
}

/**
* Insert: Creates a Command of type INSERT pre-loaded with the given data row.
* @param data et.Json
* @return *Command
**/
func (s *Model) Insert(data et.Json) *Command {
	return s.insert(data)
}

/**
* Bulk: Creates a Command of type BULK pre-loaded with multiple data rows.
* @param data []et.Json
* @return *Command
**/
func (s *Model) Bulk(data []et.Json) *Command {
	return s.bulk(data)
}

/**
* Update: Creates a Command of type UPDATE pre-loaded with the given data row.
* @param data et.Json
* @return *Command
**/
func (s *Model) Update(data et.Json) *Command {
	return s.update(data)
}

/**
* Delete: Creates a Command of type DELETE (conditions must be added with Where/And).
* @return *Command
**/
func (s *Model) Delete() *Command {
	return s.delete()
}

/**
* Upsert: Creates a Command of type UPSERT pre-loaded with data and primary-key conditions.
* @param data et.Json
* @return *Command
**/
func (s *Model) Upsert(data et.Json) *Command {
	return s.upsert(data)
}

// =============================================================================
// 7. Triggers (22)
// =============================================================================

/**
* BeforeInsert: Registers a trigger function to run before each INSERT execution.
* @param fn TriggerFunction
* @return *Command
**/
func (s *Command) BeforeInsert(fn TriggerFunction) *Command {
	return s.beforeInsert(fn)
}

/**
* BeforeUpdate: Registers a trigger function to run before each UPDATE execution.
* @param fn TriggerFunction
* @return *Command
**/
func (s *Command) BeforeUpdate(fn TriggerFunction) *Command {
	return s.beforeUpdate(fn)
}

/**
* BeforeDelete: Registers a trigger function to run before each DELETE execution.
* @param fn TriggerFunction
* @return *Command
**/
func (s *Command) BeforeDelete(fn TriggerFunction) *Command {
	return s.beforeDelete(fn)
}

/**
* BeforeInsertOrUpdate: Registers a trigger function to run before INSERT and UPDATE.
* @param fn TriggerFunction
* @return *Command
**/
func (s *Command) BeforeInsertOrUpdate(fn TriggerFunction) *Command {
	return s.beforeInsertOrUpdate(fn)
}

/**
* AfterInsert: Registers a trigger function to run after each INSERT execution.
* @param fn TriggerFunction
* @return *Command
**/
func (s *Command) AfterInsert(fn TriggerFunction) *Command {
	return s.afterInsert(fn)
}

/**
* AfterUpdate: Registers a trigger function to run after each UPDATE execution.
* @param fn TriggerFunction
* @return *Command
**/
func (s *Command) AfterUpdate(fn TriggerFunction) *Command {
	return s.afterUpdate(fn)
}

/**
* AfterInsertOrUpdate: Registers a trigger function to run after INSERT and UPDATE.
* @param fn TriggerFunction
* @return *Command
**/
func (s *Command) AfterInsertOrUpdate(fn TriggerFunction) *Command {
	return s.afterInsertOrUpdate(fn)
}

/**
* AfterDelete: Registers a trigger function to run after each DELETE execution.
* @param fn TriggerFunction
* @return *Command
**/
func (s *Command) AfterDelete(fn TriggerFunction) *Command {
	return s.afterDelete(fn)
}

/**
* DefineBeforeInsert: Defines (or replaces, by name) a JavaScript before insert hook for the model.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) DefineBeforeInsert(name, code string, version int) *Model {
	return s.defineBeforeInsert(name, code, version)
}

/**
* DefineBeforeUpdate: Defines (or replaces, by name) a JavaScript before update hook for the model.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) DefineBeforeUpdate(name, code string, version int) *Model {
	return s.defineBeforeUpdate(name, code, version)
}

/**
* DefineBeforeDelete: Defines (or replaces, by name) a JavaScript before delete hook for the model.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) DefineBeforeDelete(name, code string, version int) *Model {
	return s.defineBeforeDelete(name, code, version)
}

/**
* DefineAfterInsert: Defines (or replaces, by name) a JavaScript after insert hook for the model.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) DefineAfterInsert(name, code string, version int) *Model {
	return s.defineAfterInsert(name, code, version)
}

/**
* DefineAfterUpdate: Defines (or replaces, by name) a JavaScript after update hook for the model.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) DefineAfterUpdate(name, code string, version int) *Model {
	return s.defineAfterUpdate(name, code, version)
}

/**
* DefineAfterDelete: Defines (or replaces, by name) a JavaScript after delete hook for the model.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) DefineAfterDelete(name, code string, version int) *Model {
	return s.defineAfterDelete(name, code, version)
}

/**
* BeforeInsert: Registers a trigger function to run before each INSERT.
* @param fn TriggerFunction
* @return *Model
**/
func (s *Model) BeforeInsert(fn TriggerFunction) *Model {
	return s.beforeInsert(fn)
}

/**
* BeforeUpdate: Registers a trigger function to run before each UPDATE.
* @param fn TriggerFunction
* @return *Model
**/
func (s *Model) BeforeUpdate(fn TriggerFunction) *Model {
	return s.beforeUpdate(fn)
}

/**
* BeforeDelete: Registers a trigger function to run before each DELETE.
* @param fn TriggerFunction
* @return *Model
**/
func (s *Model) BeforeDelete(fn TriggerFunction) *Model {
	return s.beforeDelete(fn)
}

/**
* BeforeInsertOrUpdate: Registers a trigger function to run before INSERT and UPDATE.
* @param fn TriggerFunction
* @return *Model
**/
func (s *Model) BeforeInsertOrUpdate(fn TriggerFunction) *Model {
	return s.beforeInsertOrUpdate(fn)
}

/**
* AfterInsert: Registers a trigger function to run after each INSERT.
* @param fn TriggerFunction
* @return *Model
**/
func (s *Model) AfterInsert(fn TriggerFunction) *Model {
	return s.afterInsert(fn)
}

/**
* AfterUpdate: Registers a trigger function to run after each UPDATE.
* @param fn TriggerFunction
* @return *Model
**/
func (s *Model) AfterUpdate(fn TriggerFunction) *Model {
	return s.afterUpdate(fn)
}

/**
* AfterDelete: Registers a trigger function to run after each DELETE.
* @param fn TriggerFunction
* @return *Model
**/
func (s *Model) AfterDelete(fn TriggerFunction) *Model {
	return s.afterDelete(fn)
}

/**
* AfterInsertOrUpdate: Registers a trigger function to run after INSERT and UPDATE.
* @param fn TriggerFunction
* @return *Model
**/
func (s *Model) AfterInsertOrUpdate(fn TriggerFunction) *Model {
	return s.afterInsertOrUpdate(fn)
}

// =============================================================================
// 8. Transacciones (5)
// =============================================================================

/**
* NewTx: Creates a new transaction
* @return *Tx
**/
func NewTx() *Tx {
	return newTx()
}

/**
* Commit: Commits the transaction and marks it as committed.
* @return error
**/
func (s *Tx) Commit() error {
	return s.commit()
}

/**
* OnCommit: Adds a function to run after the commit, in order; a rollback discards it. Use it in a trigger for what must see the saved data.
* @param fn func()
**/
func (s *Tx) OnCommit(fn func()) {
	s.onCommit(fn)
}

/**
* Rollback: Rolls back the transaction and marks it as rolled back.
* @return error
**/
func (s *Tx) Rollback() error {
	return s.rollback()
}

/**
* Query: Executes a query within the transaction.
* @param db *sql.DB, query string, args ...any
* @return *sql.Rows, error
**/
func (s *Tx) Query(db *sql.DB, query string, args ...any) (*sql.Rows, error) {
	return s.query(db, query, args...)
}

// =============================================================================
// 9. Series (16)
// =============================================================================

/**
* DefineSeries: Defines and initializes the series table of schema (tag, format, value) and returns its generator.
* @param db *DB, schema string
* @return *Series, error
**/
func DefineSeries(db *DB, schema string) (*Series, error) {
	return defineSeries(db, schema)
}

/**
* Model: The model of the series table, so its owner can publish it like any other model.
* @return *Model
**/
func (s *Series) Model() *Model {
	return s.model
}

/**
* NewSeries: Creates the series tag with value 0 when it does not exist (format "%08d" by default).
* @param tag, format string
* @return error
**/
func (s *Series) NewSeries(tag, format string) error {
	return s.newSeries(tag, format)
}

/**
* SetSeries: Creates or replaces the series tag with the given format and value.
* @param tag, format string, value int
* @return error
**/
func (s *Series) SetSeries(tag string, format string, value int) error {
	return s.setSeries(tag, format, value)
}

/**
* GetSeries: Returns the series tag (tag, format, value).
* @param tag string
* @return et.Item, error
**/
func (s *Series) GetSeries(tag string) (et.Item, error) {
	return s.getSeries(tag)
}

/**
* DeleteSeries: Deletes the series tag.
* @param tag string
* @return error
**/
func (s *Series) DeleteSeries(tag string) error {
	return s.deleteSeries(tag)
}

/**
* GenSerie: Increments the series tag and returns the new value with its format.
* @param tag string
* @return string, error
**/
func (s *Series) GenSerie(tag string) (string, error) {
	return s.genSerie(nil, tag)
}

/**
* GenSerieTx: GenSerie in tx (inside a trigger, the command's transaction)
* @param tx *Tx, tag string
* @return (string, error)
**/
func (s *Series) GenSerieTx(tx *Tx, tag string) (string, error) {
	return s.genSerie(tx, tag)
}

/**
* GenValue: Increments the series tag and returns the new value.
* @param tag string
* @return int, error
**/
func (s *Series) GenValue(tag string) (int, error) {
	return s.genValue(nil, tag)
}

/**
* GenValueTx: GenValue in tx (inside a trigger, the command's transaction)
* @param tx *Tx, tag string
* @return (int, error)
**/
func (s *Series) GenValueTx(tx *Tx, tag string) (int, error) {
	return s.genValue(tx, tag)
}

/**
* SyncSeries: Raises the series tag to the highest code of model with the prefix of format, so the codes that already
* exist are not repeated (call it at start-up).
* @param tag, format string, model *Model
* @return error
**/
func (s *Series) SyncSeries(tag, format string, model *Model) error {
	return s.syncSeries(tag, format, model)
}

/**
* CodeOnInsert: Registers a BeforeInsert on model that sets its code from the series tag when it comes empty.
* @param model *Model, tag string
**/
func (s *Series) CodeOnInsert(model *Model, tag string) {
	s.codeOnInsert(model, tag)
}

/**
* DefineCode: NewSeries, SyncSeries and CodeOnInsert in one call: every code of model comes from the series tag (without
* model, only NewSeries).
* @param tag, format string, model *Model
* @return error
**/
func (s *Series) DefineCode(tag, format string, model *Model) error {
	return s.defineCode(tag, format, model)
}

/**
* UseSeries: Sets the series of the process behind NewSerie, GenSerie and GenSerieTx.
* @param s *Series
**/
func UseSeries(s *Series) {
	useSeries(s)
}

/**
* NewSerie: Creates the series tag with its format in the series of the process.
* @param tag, format string
* @return error
**/
func NewSerie(tag, format string) error {
	s, err := currentSeries()
	if err != nil {
		return err
	}
	if tag, err = tagOf(tag); err != nil {
		return err
	}
	return s.newSeries(tag, format)
}

/**
* GenSerie: The next code of tag in the series of the process.
* @param tag string
* @return string, error
**/
func GenSerie(tag string) (string, error) {
	return GenSerieTx(nil, tag)
}

/**
* GenSerieTx: The next code of tag in the series of the process, in tx when given.
* @param tx *Tx, tag string
* @return string, error
**/
func GenSerieTx(tx *Tx, tag string) (string, error) {
	s, err := currentSeries()
	if err != nil {
		return "", err
	}
	if tag, err = tagOf(tag); err != nil {
		return "", err
	}
	return s.genSerie(tx, tag)
}

// =============================================================================
// 10. Auditoría (3)
// =============================================================================

/**
* OnAuditLog: Sets the function called with every audit log entry of the DB.
* @param fn func(userId string, action string) error
**/
func (s *DB) OnAuditLog(fn func(userId string, action string) error) {
	s.setOnAuditLog(fn)
}

/**
* AddAuditLog: Appends an entry {created_at, user_id, action} to auditLog (created when nil).
* @param auditLog []et.Json, userId string, action string
* @return []et.Json
**/
func AddAuditLog(auditLog []et.Json, userId string, action string) []et.Json {
	return addAuditLog(auditLog, userId, action)
}

/**
* AddAuditLog: Adds an audit log to the model.
* @param userId string, action string
**/
func (s *Model) AddAuditLog(userId string, action string) {
	s.addAuditLog(userId, action)
}

// =============================================================================
// 11. Utilidades (30)
// =============================================================================

/**
* Str: Returns the string representation of the TypeColumn.
* @return string
**/
func (s TypeColumn) Str() string {
	return s.str()
}

/**
* DescribeRows: Reads the rows of a driver's catalog query (two columns: name and type) as described columns;
* the drivers use it to implement Describer.
* @param rows *sql.Rows, err error
* @return []DescribedColumn, error
**/
func DescribeRows(rows *sql.Rows, err error) ([]DescribedColumn, error) {
	return describeRows(rows, err)
}

/**
* SearchFields: The fields a search condition looks in: the ones of a search of the model, with the origin of field,
* or field itself (search nil); the drivers use it to render the operator search.
* @param getField func(string) (*Field, bool), field string
* @return []*Field, *TextSearch, bool
**/
func SearchFields(getField func(string) (*Field, bool), field string) ([]*Field, *TextSearch, bool) {
	return searchFields(getField, field)
}

/**
* SearchLike: The LIKE form of a search text over exprs, for the engines without text search; like renders
* "expr LIKE pattern" in the dialect of the driver, quoting the pattern.
* @param exprs []string, text string, like func(expr, pattern string) string
* @return string
**/
func SearchLike(exprs []string, text string, like func(expr, pattern string) string) string {
	return searchLike(exprs, text, like)
}

/**
* SearchByLike: Whether the driver of the model's DB renders searches with LIKE (LikeSearch: josefina).
* @param model *Model
* @return bool
**/
func SearchByLike(model *Model) bool {
	return searchByLike(model)
}

/**
* SearchLang: The lang of a search without lang: DB_SEARCH_LANG, or spanish.
* @return string
**/
func SearchLang() string {
	return searchDefaultLang()
}

/**
* SearchConfig: The text search configuration of a lang (es → spanish, en → english, pt-BR → portuguese, spanish →
* spanish; empty: SearchLang; unknown: simple); always a known one, safe in SQL.
* @param lang string
* @return string
**/
func SearchConfig(lang string) string {
	return searchConfig(lang)
}

/**
* SearchIndexConfigs: The configurations a search is indexed in: its lang and its langs, without repeating.
* @param search *TextSearch
* @return []string
**/
func SearchIndexConfigs(search *TextSearch) []string {
	return search.indexConfigs()
}

/**
* SearchOf: The text and the lang of a search condition (et.SearchValue): {"search": "text"} or {"search": {"text",
* "lang"}}; false when its value is neither.
* @param cond *et.Condition
* @return string, string, bool (text, lang, ok)
**/
func SearchOf(cond *et.Condition) (string, string, bool) {
	return et.SearchValue(cond.Value.Value)
}

/**
* StatusList: The valid record statuses, as values for an IN condition.
* @return []interface{}
**/
func StatusList() []interface{} {
	return statusList()
}

/**
* ToJson: Returns the column metadata as an et.Json map.
* @return et.Json
**/
func (s *Column) ToJson() et.Json {
	return s.toJson()
}

/**
* SQLParse: Replaces $N positional placeholders in sql with their quoted argument values.
* @param sql string
* @param args ...any
* @return string
**/
func SQLParse(sql string, args ...any) string {
	return sqlParse(sql, args...)
}

/**
* Quoted: Returns val formatted as a SQL literal (quoted string, bare number, NULL, etc.).
* @param val any
* @return any
**/
func Quoted(val any) any {
	return quoted(val)
}

/**
* InZone: The time in the zone of et (TIMEZONE), the one in which a column without zone keeps its dates.
* @param t time.Time
* @return time.Time
**/
func InZone(t time.Time) time.Time {
	return inZone(t)
}

/**
* ParseTime: A text as a time in the zone of et; without a zone, the text is already in it.
* @param layouts []string, value string
* @return time.Time, bool
**/
func ParseTime(layouts []string, value string) (time.Time, bool) {
	return parseTime(layouts, value)
}

/**
* NumberLiteral: A numeric value as SQL text (Go numbers, or json.Number/text that parse as a finite number).
* @param val any
* @return string, bool (false when val is not a number)
**/
func NumberLiteral(val any) (string, bool) {
	return numberLiteral(val)
}

/**
* IsFieldRef: Whether s is a plain field reference (name, alias.name or *).
* @param s string
* @return bool
**/
func IsFieldRef(s string) bool {
	return isFieldRef(s)
}

/**
* IsAttribPath: Whether s is a plain attribute name or path (a, a->b), safe to write as is.
* @param s string
* @return bool
**/
func IsAttribPath(s string) bool {
	return isAttribPath(s)
}

/**
* EscapeSQLString: Escapes single quotes in s by doubling them (standard SQL
* string-literal escaping), so a value can be safely embedded between the
* surrounding '...' produced by Quoted.
* @param s string
* @return string
**/
func EscapeSQLString(s string) string {
	return escapeSQLString(s)
}

/**
* JsonString: Serializes val as compact JSON without HTML escaping, so characters
* such as <, > and & are stored as-is instead of \u003c, \u003e and \u0026.
* The result still needs EscapeSQLString before being embedded in a SQL literal.
* @param val any
* @return string, error
**/
func JsonString(val any) (string, error) {
	return jsonString(val)
}

/**
* RowsToItems: Scans all rows from a *sql.Rows result set into an et.Items collection.
* @param rows *sql.Rows
* @return et.Items
**/
func RowsToItems(rows *sql.Rows) et.Items {
	return rowsToItems(rows)
}

/**
* ArgWithAs: Returns an array with the argument and its alias.
* @param arg string
* @return []string, bool
**/
func ArgWithAs(arg string) ([]string, bool) {
	return argWithAs(arg)
}

/**
* ArgWhitAs: Deprecated: use ArgWithAs.
**/
func ArgWhitAs(arg string) ([]string, bool) {
	return argWithAs(arg)
}

/**
* ArgWithSchema: Returns an array with the argument and its schema.
* @param arg string
* @return []string, bool
**/
func ArgWithSchema(arg string) ([]string, bool) {
	return argWithSchema(arg)
}

/**
* ArgWhitSchema: Deprecated: use ArgWithSchema.
**/
func ArgWhitSchema(arg string) ([]string, bool) {
	return argWithSchema(arg)
}

/**
* ToJson: Returns the model metadata as an et.Json map.
* @return et.Json
**/
func (s *Model) ToJson() et.Json {
	return s.toJson()
}

/**
* Debug: Enables debug logging and returns the model for chaining.
* @return *Model
**/
func (s *Model) Debug() *Model {
	return s.debug()
}

/**
* Db: Returns the DB the model belongs to.
* @return *DB
**/
func (s *Model) Db() *DB {
	return s.getDb()
}

/**
* SetDb: Sets the primary DB connection for the model.
* @param db *DB
**/
func (s *Model) SetDb(db *DB) {
	s.setDb(db)
}

/**
* SqlDB: Returns the underlying *sql.DB connection pool.
* @return *sql.DB
**/
func (s *Model) SqlDB() *sql.DB {
	return s.sqlDB()
}

/**
* GetModel: Returns the model for the given schema and name.
* @param schema string
* @param name string
* @return *Model, error
**/
func (s *Model) GetModel(schema, name string) (*Model, error) {
	return s.getModel(schema, name)
}

/**
* ToJson: Returns the schema metadata as an et.Json map.
* @return et.Json
**/
func (s *Schema) ToJson() et.Json {
	return s.toJson()
}

/**
* GetModel: Returns the model for the given name.
* @param name string
* @return *Model, error
**/
func (s *Schema) GetModel(name string) (*Model, error) {
	return s.getModel(name)
}

/**
* LoadModel: Rebuilds a model of the schema from its ToJson (without Init).
* @param def et.Json
* @return *Model, error
**/
func (s *Schema) LoadModel(def et.Json) (*Model, error) {
	return s.loadModel(def)
}

/**
* LoadModel: Rebuilds a model of the schema from its ToJson (without Init), creating the schema if needed.
* @param schema string, def et.Json
* @return *Model, error
**/
func (s *DB) LoadModel(schema string, def et.Json) (*Model, error) {
	return s.loadModel(schema, def)
}
