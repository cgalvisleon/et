package jsql

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jwf"
)

type DefIndex struct {
	Name   string `json:"name"`
	Sorted bool   `json:"sorted"`
	Method string `json:"method,omitempty"` // trgm: a pg_trgm index in Postgres (like '%x%'); the others, their usual index
}

type DefTo struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

type DefForeignKeys struct {
	To              DefTo             `json:"to"`
	Keys            map[string]string `json:"keys"`
	OnDeleteCascade bool              `json:"on_delete_cascade"`
	OnUpdateCascade bool              `json:"on_update_cascade"`
}

type DefDetail struct {
	Name        string            `json:"name"`
	Keys        map[string]string `json:"keys"`
	Rows        int               `json:"rows"`
	Select      []string          `json:"select"`
	Columns     []Column          `json:"columns"`
	PrimaryKeys []DefIndex        `json:"primary_keys"`
	Indexes     []DefIndex        `json:"indexes"`
	Rollups     []DefRollup       `json:"rollups"`
	IdxField    string            `json:"idx_field"`
}

type DefMaster struct {
	Name   string            `json:"name"`
	To     DefTo             `json:"to"`
	Keys   map[string]string `json:"keys"`
	ToKeys map[string]string `json:"to_keys"`
	Select []string          `json:"select"`
	Rows   int               `json:"rows"`
}

type DefRollup struct {
	Name      string            `json:"name"`
	To        DefTo             `json:"to"`
	Keys      map[string]string `json:"keys"`
	Select    []string          `json:"select"`
	Operation RollupOperation   `json:"operation"`
	Where     []et.Json         `json:"where"`
	OrderBy   []DefIndex        `json:"order_by"`
}

type Define struct {
	Schema      string           `json:"schema"`
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Version     int              `json:"version"`
	SourceField string           `json:"source_field"`
	IdxField    string           `json:"idx_field"`
	PrimaryKeys []DefIndex       `json:"primary_keys"`
	ForeignKeys []DefForeignKeys `json:"foreign_keys"`
	Indexes     []DefIndex       `json:"indexes"`
	Unique      []DefIndex       `json:"unique"`
	Required    []DefIndex       `json:"required"`
	Columns     []Column         `json:"columns"`
	Hiddens     []string         `json:"hiddens"`
	OmitUpdates []string         `json:"omit_updates"`
	Details     []DefDetail      `json:"details"`
	Masters     []DefMaster      `json:"masters"`
	Rollups     []DefRollup      `json:"rollups"`
	Searches    []DefSearch      `json:"searches"`
	// The search of the model (spec §6.1): the search full_text over these fields, in FullTextLang (ISO code or
	// engine name; empty: DB_SEARCH_LANG or spanish) and indexed in FullTextLang plus FullTextLangs
	FullText      []string `json:"full_text"`
	FullTextLang  string   `json:"full_text_lang"`
	FullTextLangs []string `json:"full_text_langs"`
	UserId        string   `json:"user_id"`
}

/**
* UnmarshalJSON: A Define from its json; its masters go under "masters", like details and rollups, and "master" (the
* key before) is still read when "masters" is missing
* @param data []byte
* @return error
**/
func (s *Define) UnmarshalJSON(data []byte) error {
	type plain Define
	value := struct {
		*plain
		Master []DefMaster `json:"master"`
	}{plain: (*plain)(s)}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if len(s.Masters) == 0 {
		s.Masters = value.Master
	}
	return nil
}

/**
* indexColumn: Returns the index of the column with the given name.
* @param name string
* @return int
**/
func (s *Model) indexColumn(name string) int {
	result := slices.IndexFunc(s.Columns, func(col *Column) bool { return col.Name == name })
	return result
}

/**
* defineOmitUpdate: Adds columns or attributes that update commands must not change (e.g. created_at,
* created_by). They are kept as they were even when the data or a before-update trigger changes them.
* @param names ...string
* @return *Model
**/
func (s *Model) defineOmitUpdate(names ...string) *Model {
	for _, name := range names {
		if name != "" && !slices.Contains(s.OmitUpdates, name) {
			s.OmitUpdates = append(s.OmitUpdates, name)
		}
	}
	return s
}

/**
* defineColumn: Appends a new column definition to the model.
* @param name string, tpColumn TypeColumn, tpData et.TypeData, default any
* @return *Column
**/
func (s *Model) defineColumn(name string, tpColumn TypeColumn, tpData et.TypeData, defaultValue any) *Column {
	// Copy on write: a query reading the columns never sees the slice change under it.
	s.muDef.Lock()
	defer s.muDef.Unlock()
	idx := s.indexColumn(name)
	if idx != -1 {
		return s.Columns[idx]
	}

	result := &Column{
		Name:       name,
		TypeColumn: tpColumn,
		TypeData:   tpData,
		Default:    defaultValue,
		model:      s,
	}

	pos := len(s.Columns)
	if s.IdxField != "" {
		if idx := s.indexColumn(s.IdxField); idx != -1 {
			pos = idx
		}
	}
	s.Columns = slices.Insert(slices.Clone(s.Columns), pos, result)
	return result
}

/**
* withEntry: Returns a copy of m with key set to value (copy on write: the drivers read the maps without locks).
* @param m map[string]V, key string, value V
* @return map[string]V
**/
func withEntry[V any](m map[string]V, key string, value V) map[string]V {
	result := make(map[string]V, len(m)+1)
	maps.Copy(result, m)
	result[key] = value
	return result
}

/**
* defineSource: Defines the source column for the model.
* @return *Column
**/
func (s *Model) defineSource() *Column {
	s.SourceField = SOURCE
	return s.defineColumn(SOURCE, COLUMN, et.JSON, et.Json{})
}

/**
* defineIdxField: Defines the idx field column for the model.
* @return *Index
**/
func (s *Model) defineIdxField() *Index {
	s.IdxField = IDX
	result := s.DefineIndex(IDX, et.KEY, "")
	s.Hiddens = append(s.Hiddens, IDX)
	s.BeforeInsert(func(tx *Tx, old, new et.Json) error {
		new[s.IdxField] = s.getIdx()
		return nil
	})

	return result
}

/**
* defineIndex: Defines a new index column for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Index
**/
func (s *Model) defineIndex(name string, tp et.TypeData, defaultValue any) *Index {
	s.defineColumn(name, COLUMN, tp, defaultValue)
	idx := slices.IndexFunc(s.Indexes, func(idx *Index) bool { return idx.Name == name })
	if idx != -1 {
		return s.Indexes[idx]
	}
	index := &Index{
		Name:   name,
		Sorted: true,
	}
	s.Indexes = append(s.Indexes, index)
	return index
}

/**
* definePrimaryKey: Defines a new primary key column for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Index
**/
func (s *Model) definePrimaryKey(name string, tp et.TypeData, defaultValue any) *Index {
	s.defineColumn(name, COLUMN, tp, defaultValue)
	idx := slices.IndexFunc(s.PrimaryKeys, func(idx *Index) bool { return idx.Name == name })
	if idx != -1 {
		return s.PrimaryKeys[idx]
	}
	index := &Index{
		Name:   name,
		Sorted: true,
	}
	s.PrimaryKeys = append(s.PrimaryKeys, index)
	return index
}

/**
* defineForeignKeys: Defines a new foreign key column for the model.
* @param to *Model, keys map[string]string, onDeleteCascade bool, onUpdateCascade bool
* @return *Detail
**/
func (s *Model) defineForeignKeys(to *Model, keys map[string]string, onDeleteCascade, onUpdateCascade bool) *Detail {
	idx := slices.IndexFunc(s.ForeignKeys, func(idx *Detail) bool { return idx.To.Name == to.Name })
	if idx != -1 {
		return s.ForeignKeys[idx]
	}
	detail := newDetail(to, keys, []string{}, onDeleteCascade, onUpdateCascade)
	s.ForeignKeys = append(s.ForeignKeys, detail)
	return detail
}

/**
* defineUnique: Defines a new unique index for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Index
**/
func (s *Model) defineUnique(name string, tp et.TypeData, defaultValue any) *Index {
	s.defineColumn(name, COLUMN, tp, defaultValue)
	idx := slices.IndexFunc(s.Unique, func(idx *Index) bool { return idx.Name == name })
	if idx != -1 {
		return s.Unique[idx]
	}
	index := &Index{
		Name:   name,
		Sorted: true,
	}
	s.Unique = append(s.Unique, index)
	return index
}

/**
* defineRequired: Defines a new required column for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Index
**/
func (s *Model) defineRequired(name string, tp et.TypeData, defaultValue any) *Index {
	s.defineColumn(name, COLUMN, tp, defaultValue)
	idx := slices.IndexFunc(s.Required, func(idx *Index) bool { return idx.Name == name })
	if idx != -1 {
		return s.Required[idx]
	}
	index := &Index{
		Name:   name,
		Sorted: true,
	}
	s.Required = append(s.Required, index)
	return index
}

/**
* defineHidden: Defines a new hidden column for the model.
* @param name ...string
**/
func (s *Model) defineHidden(name ...string) {
	s.Hiddens = append(s.Hiddens, name...)
}

/**
* defineRealColumn: Defines a new column for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Column
**/
func (s *Model) defineRealColumn(name string, tp et.TypeData, defaultValue any) *Column {
	return s.defineColumn(name, COLUMN, tp, defaultValue)
}

/**
* defineAttrib: Defines a new attribute for the model.
* @param name string, tp et.TypeData, defaultValue any
* @return *Column
**/
func (s *Model) defineAttrib(name string, tp et.TypeData, defaultValue any) *Column {
	return s.defineColumn(name, ATTRIB, tp, defaultValue)
}

/**
* defineRollup: Defines a new rollup for the model.
* Selects are required except for RollupCount (counts rows) and RollupObject (whole row).
* An empty operation defaults to RollupObject. where filters the To model (joined to the keys with AND,
* also when it has OR: see rollupConditions); a {field: "..."} value is read from the resulting row.
* @param name string, to *Model, keys map[string]string, selects []string, operation RollupOperation, where []*et.Condition
* @return (*Rollups, error)
**/
func (s *Model) defineRollup(name string, to *Model, keys map[string]string, selects []string, operation RollupOperation, where []*et.Condition) (*Rollups, error) {
	s.muDef.Lock()
	result, ok := s.Rollups[name]
	s.muDef.Unlock()
	if ok {
		return result, nil
	}

	if to == nil {
		return nil, errors.New(MSG_TO_MODEL_REQUIRED)
	}

	if len(keys) == 0 {
		return nil, errors.New(MSG_KEYS_REQUIRED)
	}

	if operation == "" {
		operation = RollupObject
	}

	if !operation.IsValid() {
		return nil, fmt.Errorf(MSG_INVALID_ROLLUP_OPERATION, operation)
	}

	if len(selects) == 0 && operation != RollupCount && operation != RollupObject {
		return nil, errors.New(MSG_SELECTS_REQUIRED)
	}

	s.defineColumn(name, ROLLUP, et.ANY, nil)
	result = newRollup(to, keys, selects, operation, rollupWhere(where))
	s.muDef.Lock()
	s.Rollups = withEntry(s.Rollups, name, result)
	s.muDef.Unlock()
	return result, nil
}

/**
* defineDetail: Defines a new detail for the model.
* @param name string, keys map[string]string, rows int
* @return (*Model, error)
**/
func (s *Model) defineDetail(name string, keys map[string]string, rows int, selects ...string) (*Model, error) {
	s.muDef.Lock()
	result, ok := s.Details[name]
	s.muDef.Unlock()
	if ok {
		return result.To.Model, nil
	}

	if len(keys) == 0 {
		return nil, errors.New(MSG_KEYS_REQUIRED)
	}

	detailName := fmt.Sprintf("%s_%s", s.Name, name)
	to := s.db.NewModel(s.Schema, detailName, 1, s.ID)
	for k, fk := range keys {
		s.defineColumn(k, COLUMN, et.KEY, "")
		to.defineColumn(fk, COLUMN, et.KEY, "")
		to.DefineForeignKeys(s, map[string]string{fk: k}, true, false)
		to.DefineHidden(fk)
	}
	s.defineColumn(name, DETAIL, et.ANY, nil)
	detail := newDetail(to, keys, selects, true, true)
	detail.Rows = rows
	s.muDef.Lock()
	s.Details = withEntry(s.Details, name, detail)
	s.muDef.Unlock()
	return to, nil
}

/**
* defineMaster: Defines a new master for the model.
* @param name string, to *Model, keys, toKeys map[string]string, selects []string
* @return (*Master, error)
**/
func (s *Model) defineMaster(name string, to *Model, keys, toKeys map[string]string, selects []string, rows ...int) (*Model, error) {
	s.muDef.Lock()
	result, ok := s.Masters[name]
	s.muDef.Unlock()
	if ok {
		return result.To.Model, nil
	}

	if len(keys) == 0 {
		return nil, errors.New(MSG_KEYS_REQUIRED)
	}

	detailName := fmt.Sprintf("%s_%s", s.Name, to.Name)
	bridge := s.db.NewModel(s.Schema, detailName, 1, s.ID)
	bridge.DefineIdxField()
	for k, fk := range keys {
		bridge.DefinePrimaryKey(fk, et.KEY, "")
		bridge.DefineForeignKeys(s, map[string]string{fk: k}, true, false)
	}
	for k, fk := range toKeys {
		bridge.DefinePrimaryKey(fk, et.KEY, "")
		bridge.DefineForeignKeys(to, map[string]string{fk: k}, true, false)
	}
	s.defineColumn(name, MASTER, et.ANY, nil)
	master := newMaster(s, to, bridge, keys, toKeys, selects)
	if len(rows) > 0 {
		master.Rows = rows[0]
	}
	s.muDef.Lock()
	s.Masters = withEntry(s.Masters, name, master)
	s.muDef.Unlock()
	if to != s {
		to.muDef.Lock()
		defer to.muDef.Unlock()
	} else {
		s.muDef.Lock()
		defer s.muDef.Unlock()
	}
	to.Masters = withEntry(to.Masters, s.Name, master)
	return bridge, nil
}

/**
* defineCalcFunc: Defines a new calculation for the model.
* @param name string, calc CalcFunction
* @return *Model
**/
func (s *Model) defineCalcFunc(name string, calc CalcFunction) *Model {
	s.defineColumn(name, CALCFUNC, et.ANY, nil)
	s.muDef.Lock()
	s.calcs = withEntry(s.calcs, name, calc)
	s.muDef.Unlock()
	return s
}

/**
* defineCalc: Defines a CALC column computed per row by a JavaScript script (jwf).
* @param name, script string
* @return *Model
**/
func (s *Model) defineCalc(name, script string) *Model {
	s.defineColumn(name, CALC, et.ANY, nil)
	s.muDef.Lock()
	s.calcScripts = withEntry(s.calcScripts, name, script)
	s.muDef.Unlock()
	return s
}

/**
* defineTemplate: Defines a TEMPLATE column: a text built from other fields of the row ({{field|format}}), not stored
* in the table. Its fields and formats are checked here, so it goes after the fields it uses.
* @param name, template string
* @return *Model, error
**/
func (s *Model) defineTemplate(name, template string) (*Model, error) {
	if err := s.templateOk(name, template); err != nil {
		return s, err
	}

	column := s.defineColumn(name, TEMPLATE, et.TEXT, nil)
	s.muDef.Lock()
	column.Template = template
	s.muDef.Unlock()
	return s, nil
}

/**
* defineBeforeInsert: Defines a JavaScript before insert hook for the model; a hook with the same name is replaced.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) defineBeforeInsert(name, code string, version int) *Model {
	idx := slices.IndexFunc(s.BeforeInserts, func(r *jwf.Script) bool { return r.Name == name })
	if idx != -1 {
		s.BeforeInserts[idx] = &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		}
	} else {
		s.BeforeInserts = append(s.BeforeInserts, &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		})
	}
	return s
}

/**
* defineBeforeUpdate: Defines a JavaScript before update hook for the model; a hook with the same name is replaced.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) defineBeforeUpdate(name, code string, version int) *Model {
	idx := slices.IndexFunc(s.BeforeUpdates, func(r *jwf.Script) bool { return r.Name == name })
	if idx != -1 {
		s.BeforeUpdates[idx] = &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		}
	} else {
		s.BeforeUpdates = append(s.BeforeUpdates, &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		})
	}
	return s
}

/**
* defineBeforeDelete: Defines a JavaScript before delete hook for the model; a hook with the same name is replaced.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) defineBeforeDelete(name, code string, version int) *Model {
	idx := slices.IndexFunc(s.BeforeDeletes, func(r *jwf.Script) bool { return r.Name == name })
	if idx != -1 {
		s.BeforeDeletes[idx] = &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		}
	} else {
		s.BeforeDeletes = append(s.BeforeDeletes, &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		})
	}
	return s
}

/**
* defineAfterInsert: Defines a JavaScript after insert hook for the model; a hook with the same name is replaced.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) defineAfterInsert(name, code string, version int) *Model {
	idx := slices.IndexFunc(s.AfterInserts, func(r *jwf.Script) bool { return r.Name == name })
	if idx != -1 {
		s.AfterInserts[idx] = &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		}
	} else {
		s.AfterInserts = append(s.AfterInserts, &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		})
	}
	return s
}

/**
* defineAfterUpdate: Defines a JavaScript after update hook for the model; a hook with the same name is replaced.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) defineAfterUpdate(name, code string, version int) *Model {
	idx := slices.IndexFunc(s.AfterUpdates, func(r *jwf.Script) bool { return r.Name == name })
	if idx != -1 {
		s.AfterUpdates[idx] = &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		}
	} else {
		s.AfterUpdates = append(s.AfterUpdates, &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		})
	}
	return s
}

/**
* defineAfterDelete: Defines a JavaScript after delete hook for the model; a hook with the same name is replaced.
* @param name, code string, version int
* @return *Model
**/
func (s *Model) defineAfterDelete(name, code string, version int) *Model {
	idx := slices.IndexFunc(s.AfterDeletes, func(r *jwf.Script) bool { return r.Name == name })
	if idx != -1 {
		s.AfterDeletes[idx] = &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		}
	} else {
		s.AfterDeletes = append(s.AfterDeletes, &jwf.Script{
			Language: jwf.LANGUAGE_JAVASCRIPT,
			Name:     name,
			Code:     code,
			Version:  version,
		})
	}
	return s
}

/**
* defineModel: Defines the standard columns for the model.
* @return *Model
**/
func (s *Model) defineModel() *Model {
	s.DefineColumn(CREATED_AT, et.DATETIME, nil)
	s.DefineColumn(UPDATED_AT, et.DATETIME, nil)
	s.DefineIndex(STATUS, et.TEXT, ACTIVE)
	s.DefinePrimaryKey(ID, et.KEY, "")
	s.DefineSource()
	s.DefineIdxField()
	return s
}

/**
* defineModel: Defines a new model for the database.
* @param schema string, name string, version int
* @return *Model, error
**/
func (s *DB) defineModel(schema, name string, version int, userId string) (*Model, error) {
	result := s.NewModel(schema, name, version, userId)
	result.DefineModel()
	return result, nil
}

/**
* defineTenantModel: Defines a new tenant model for the database.
* @param schema string, name string, version int
* @return *Model, error
**/
func (s *DB) defineTenantModel(schema, name string, version int, userId string) (*Model, error) {
	result := s.NewModel(schema, name, version, userId)
	result.DefineModel()
	result.DefineIndex(TENANT_ID, et.KEY, "")
	result.DefineSource()
	return result, nil
}

/**
* defineProjectModel: Defines a new project model for the database.
* @param schema string, name string, version int
* @return *Model, error
**/
func (s *DB) defineProjectModel(schema, name string, version int, userId string) (*Model, error) {
	result := s.NewModel(schema, name, version, userId)
	result.DefineModel()
	result.DefineIndex(PROJECT_ID, et.KEY, "")
	result.DefineSource()
	return result, nil
}

// Default column name

const (
	RESULT     string = "result"
	SOURCE     string = "_source"
	ID         string = "id"
	IDX        string = "_idx"
	STATUS     string = "status"
	VERSION    string = "version"
	TENANT_ID  string = "tenant_id"
	PROJECT_ID string = "project_id"
	CREATED_AT string = "created_at"
	UPDATED_AT string = "updated_at"
	CODE       string = "code"
	KIND       string = "kind"
)

/**
* TypeColumn: Classifies how a column is stored (real column, JSONB attribute, relation, etc.).
**/
type TypeColumn string

/**
* str: Returns the string representation of the TypeColumn.
* @return string
**/
func (s TypeColumn) str() string {
	return string(s)
}

const (
	COLUMN   TypeColumn = "column"
	ATTRIB   TypeColumn = "atrib"
	DETAIL   TypeColumn = "detail"
	MASTER   TypeColumn = "master"
	ROLLUP   TypeColumn = "rollup"
	CALCFUNC TypeColumn = "calc_func"
	CALC     TypeColumn = "calc"
	TEMPLATE TypeColumn = "template"
	TAG      TypeColumn = "tag"    // a value taken from a REST consumption built with the row (Column.Tag), not stored
	SEARCH   TypeColumn = "search" // a search of the model (Model.Searches): only in a search condition or the order by
)

const (
	OF_SYSTEM  string = "of_system"
	ACTIVE     string = "active"
	ARCHIVED   string = "archived"
	CANCELED   string = "canceled"
	FOR_DELETE string = "for_delete"
	// Workflow status
	IN_PROCESS string = "in_process"
	PENDING    string = "pending"
	APPROVED   string = "approved"
	REJECTED   string = "rejected"
	FAILED     string = "failed"
)

var Status = map[string]bool{
	ACTIVE:     true,
	ARCHIVED:   true,
	CANCELED:   true,
	OF_SYSTEM:  true,
	FOR_DELETE: true,
	PENDING:    true,
	APPROVED:   true,
	REJECTED:   true,
}

var IsEditableStatus = []string{ACTIVE, PENDING}
var IsExcludedStatus = []string{ACTIVE, OF_SYSTEM}

/**
* statusList: The valid record statuses, as values for an IN condition.
* @return []interface{}
**/
func statusList() []interface{} {
	return []interface{}{ACTIVE, ARCHIVED, CANCELED, OF_SYSTEM, FOR_DELETE, PENDING, APPROVED, REJECTED}
}

/**
* ToArrayAny: Converts a slice of strings to a slice of interfaces.
* @param statuses []string
* @return []interface{}
**/
func ToArrayAny(statuses []string) []interface{} {
	result := []interface{}{}
	for _, status := range statuses {
		result = append(result, status)
	}
	return result
}

/**
* Column: Describes a single field in a Model, including its storage type, data type, and default.
**/
type Column struct {
	Name       string      `json:"name"`
	TypeColumn TypeColumn  `json:"type_column"`
	TypeData   et.TypeData `json:"type_data"`
	Default    any         `json:"default"`
	Template   string      `json:"template,omitempty"` // TEMPLATE: the text with {{field|format}} it builds
	Tag        *TagConfig  `json:"tag,omitempty"`      // TAG: the REST consumption its value comes from, with its last test
	Validate   et.Json     `json:"validate,omitempty"` // COLUMN, ATTRIB: the rules of validator.ByJson its data must meet (DefineValidate)
	model      *Model      `json:"-"`
}

/**
* Index: Represents a named index or primary-key field; Sorted selects BTREE over HASH.
**/
type Index struct {
	Name   string `json:"name"`
	Sorted bool   `json:"sorted"`
	Method string `json:"method,omitempty"` // trgm: a pg_trgm index in Postgres (built by the driver's Indexer)
}

/**
* toJson: Returns the column metadata as an et.Json map.
* @return et.Json
**/
func (s *Column) toJson() et.Json {
	result := et.Json{
		"name":        s.Name,
		"type_column": s.TypeColumn,
		"type_data":   s.TypeData,
		"default":     s.Default,
	}
	if s.Template != "" {
		result["template"] = s.Template
	}
	if s.Tag != nil {
		result["tag"] = s.Tag
	}
	if len(s.Validate) > 0 {
		result["validate"] = s.Validate
	}
	return result
}
