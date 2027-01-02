package jflow

import (
	"errors"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jwf"
)

// Las series de los codes: flujos FLW-, pasos STP-, scripts SCR- y ejecuciones (las da el Host)
const (
	SerieFlow     = "flow"
	SerieStep     = "step"
	SerieScript   = "script"
	SerieInstance = "instance"
)

// PublicTenantId: el tenant cuyos flujos, pasos y ejecuciones ven todos (y que puede cambiar los de todos)
const PublicTenantId = "tenant:default"

// Store: los flujos de un proyecto: sus modelos (flows, steps, scripts, instances) en un esquema, el Host que pone lo
// propio del proyecto y lo que corre en memoria (los disparadores)
type Store struct {
	db        *jsql.DB
	schema    string
	host      Host
	hooks     Hooks
	flows     *jsql.Model
	steps     *jsql.Model
	scripts   *jsql.Model
	instances *jsql.Model
	triggers  *triggers
	txs       chan struct{}
}

/**
* Define: Define los modelos de los flujos en el esquema de la base, con el Host del proyecto y sus columnas propias en flows
* @param db *jsql.DB, schema string, host Host, flowColumns ...jsql.Column
* @return *Store, error
**/
func Define(db *jsql.DB, schema string, host Host, flowColumns ...jsql.Column) (*Store, error) {
	if db == nil || host == nil {
		return nil, errors.New(MSG_STORE_NOT_DEFINED)
	}

	s := &Store{db: db, schema: schema, host: host}
	defines := []struct {
		target *(*jsql.Model)
		def    jsql.Define
	}{
		{&s.flows, flowsDefinition(schema, flowColumns...)},
		{&s.steps, stepsDefinition(schema)},
		{&s.scripts, scriptsDefinition(schema)},
		{&s.instances, instancesDefinition(schema)},
	}
	for _, item := range defines {
		model, err := db.Define(item.def)
		if err != nil {
			return nil, err
		}
		if err := model.Init(); err != nil {
			return nil, err
		}
		*item.target = model
	}

	s.txs = make(chan struct{}, maxTransactions(db))
	s.triggers = newTriggers(s)
	return s, nil
}

/**
* SetHooks: Lo que el proyecto agrega a guardar un flujo
* @param hooks Hooks
* @return *Store
**/
func (s *Store) SetHooks(hooks Hooks) *Store {
	s.hooks = hooks
	return s
}

/**
* Models: Los modelos de los flujos
* @return []*jsql.Model
**/
func (s *Store) Models() []*jsql.Model {
	return []*jsql.Model{s.flows, s.steps, s.scripts, s.instances}
}

/**
* FlowsModel: El modelo de los flujos
* @return *jsql.Model
**/
func (s *Store) FlowsModel() *jsql.Model {
	return s.flows
}

/**
* StepsModel: El modelo del catálogo de pasos
* @return *jsql.Model
**/
func (s *Store) StepsModel() *jsql.Model {
	return s.steps
}

// columns: las columnas comunes de los modelos: fechas, estado, id, tenant, módulo y code
var columns = []jsql.Column{
	{Name: jsql.CREATED_AT, TypeColumn: jsql.COLUMN, TypeData: et.DATETIME, Default: ""},
	{Name: jsql.UPDATED_AT, TypeColumn: jsql.COLUMN, TypeData: et.DATETIME, Default: ""},
	{Name: jsql.STATUS, TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: jsql.ACTIVE},
	{Name: jsql.ID, TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
	{Name: jsql.TENANT_ID, TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
	{Name: MODULE_ID, TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
	{Name: jsql.CODE, TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
}

/**
* with: Las columnas comunes más las propias
* @param own ...jsql.Column
* @return []jsql.Column
**/
func with(own ...jsql.Column) []jsql.Column {
	return append(append([]jsql.Column{}, columns...), own...)
}

/**
* indexes: Los índices ordenados de esas columnas
* @param names ...string
* @return []jsql.DefIndex
**/
func indexes(names ...string) []jsql.DefIndex {
	result := []jsql.DefIndex{}
	for _, name := range names {
		result = append(result, jsql.DefIndex{Name: name, Sorted: true})
	}
	return result
}

/**
* text: Una columna de texto
* @param name string
* @return jsql.Column
**/
func text(name string) jsql.Column {
	return jsql.Column{Name: name, TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""}
}

/**
* flowsDefinition: El modelo de los flujos (la misma definición de workflows.flows de core-studio) y las columnas del proyecto
* @param schema string, own ...jsql.Column
* @return jsql.Define
**/
func flowsDefinition(schema string, own ...jsql.Column) jsql.Define {
	// Las del proyecto no van fijas: jsql no agrega columnas a una tabla que ya existe
	names := []string{jsql.TENANT_ID, MODULE_ID, jsql.CODE, "tag", "name", "version", "public", "is_default"}
	for _, column := range own {
		names = append(names, column.Name)
	}
	columns := with(
		text("tag"), text("name"), text("description"), text("version"),
		jsql.Column{Name: "public", TypeColumn: jsql.COLUMN, TypeData: et.BOOL, Default: false},
		jsql.Column{Name: "is_default", TypeColumn: jsql.COLUMN, TypeData: et.BOOL, Default: false},
		jsql.Column{Name: "config", TypeColumn: jsql.COLUMN, TypeData: et.JSON, Default: et.Json{}},
	)

	return jsql.Define{
		Schema:      schema,
		Name:        "flows",
		Version:     1,
		Columns:     append(columns, own...),
		PrimaryKeys: indexes(jsql.ID),
		Indexes:     indexes(names...),
		OmitUpdates: []string{jsql.ID, jsql.CREATED_AT, jsql.IDX, jsql.CODE},
		IdxField:    jsql.IDX,
		SourceField: jsql.SOURCE,
	}
}

/**
* stepsDefinition: El modelo del catálogo de pasos (la misma definición de workflows.steps de core-studio)
* @param schema string
* @return jsql.Define
**/
func stepsDefinition(schema string) jsql.Define {
	return jsql.Define{
		Schema:  schema,
		Name:    "steps",
		Version: 1,
		Columns: with(
			text(jsql.KIND), text("tag"), text("version"), text("name"), text("description"),
			jsql.Column{Name: "is_default", TypeColumn: jsql.COLUMN, TypeData: et.BOOL, Default: false},
			jsql.Column{Name: "config", TypeColumn: jsql.COLUMN, TypeData: et.JSON, Default: et.Json{}},
		),
		PrimaryKeys: indexes(jsql.ID),
		Indexes:     indexes(jsql.TENANT_ID, MODULE_ID, jsql.CODE, jsql.KIND, "tag", "version", "name", "is_default"),
		OmitUpdates: []string{jsql.ID, jsql.TENANT_ID, jsql.CREATED_AT, jsql.IDX, jsql.CODE},
		IdxField:    jsql.IDX,
		SourceField: jsql.SOURCE,
	}
}

/**
* scriptsDefinition: La biblioteca de scripts (la de workflows.scripts de core-studio: sin tenant ni app)
* @param schema string
* @return jsql.Define
**/
func scriptsDefinition(schema string) jsql.Define {
	return jsql.Define{
		Schema:  schema,
		Name:    "scripts",
		Version: 1,
		Columns: []jsql.Column{
			{Name: jsql.CREATED_AT, TypeColumn: jsql.COLUMN, TypeData: et.DATETIME, Default: ""},
			{Name: jsql.UPDATED_AT, TypeColumn: jsql.COLUMN, TypeData: et.DATETIME, Default: ""},
			{Name: jsql.STATUS, TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: jsql.ACTIVE},
			{Name: jsql.ID, TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
			{Name: jsql.CODE, TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""},
			text("name"), text("description"),
			{Name: "language", TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: jwf.LANGUAGE_JAVASCRIPT},
			{Name: "version", TypeColumn: jsql.COLUMN, TypeData: et.INT, Default: 1},
			{Name: "config", TypeColumn: jsql.COLUMN, TypeData: et.JSON, Default: et.Json{}},
		},
		PrimaryKeys: indexes(jsql.ID),
		Indexes:     indexes("name", "version"),
		OmitUpdates: []string{jsql.ID, "name", jsql.CREATED_AT, jsql.IDX},
		IdxField:    jsql.IDX,
		SourceField: jsql.SOURCE,
	}
}

/**
* instancesDefinition: Las ejecuciones de los flujos (la de instances del engine de core-studio)
* @param schema string
* @return jsql.Define
**/
func instancesDefinition(schema string) jsql.Define {
	json := func(name string) jsql.Column {
		return jsql.Column{Name: name, TypeColumn: jsql.COLUMN, TypeData: et.JSON, Default: et.Json{}}
	}
	key := func(name string) jsql.Column {
		return jsql.Column{Name: name, TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""}
	}
	date := func(name string) jsql.Column {
		return jsql.Column{Name: name, TypeColumn: jsql.COLUMN, TypeData: et.DATETIME, Default: ""}
	}
	return jsql.Define{
		Schema:  schema,
		Name:    "instances",
		Version: 1,
		Columns: with(
			key("flow_id"), key("flow_version"), date("started_at"), date("done_at"),
			jsql.Column{Name: "duration", TypeColumn: jsql.COLUMN, TypeData: et.INT, Default: 0},
			json("current"), json("trigger"), json("ctx"), json("params"), json("steps"), json("tags"),
			key("step_id"),
			jsql.Column{Name: "is_done", TypeColumn: jsql.COLUMN, TypeData: et.BOOL, Default: false},
			jsql.Column{Name: "is_end", TypeColumn: jsql.COLUMN, TypeData: et.BOOL, Default: false},
			text("error"), key("user_id"),
		),
		PrimaryKeys: indexes(jsql.ID),
		Indexes:     indexes(jsql.TENANT_ID, MODULE_ID, jsql.CODE, "flow_id", "flow_version", "started_at", jsql.UPDATED_AT, "done_at", "duration", "step_id", "user_id"),
		OmitUpdates: []string{jsql.ID, jsql.TENANT_ID, MODULE_ID, jsql.CREATED_AT, jsql.IDX, jsql.CODE, "flow_id", "user_id"},
		IdxField:    jsql.IDX,
		SourceField: jsql.SOURCE,
	}
}
