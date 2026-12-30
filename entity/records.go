package entity

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/reg"
	"github.com/cgalvisleon/et/timezone"
)

// Los registros de una entidad en su tabla: crear, cambiar, borrar y consultar con sus reglas, el histórico en la misma
// transacción y el aviso de cada cambio al confirmarla

// Los campos que asigna el motor y las acciones de un cambio
const (
	fieldId      = jsql.ID
	fieldCreated = jsql.CREATED_AT
	fieldUpdated = jsql.UPDATED_AT

	ActionCreate = "create"
	ActionUpdate = "update"
	ActionDelete = "delete"
	ActionDo     = "do" // en el histórico, do:<comportamiento>
)

// Los límites de una consulta
const (
	defaultLimit  = 30
	maxLimit      = 200
	maxConditions = 500
)

/**
* Actor: Quién hace un cambio, con qué rol (solo lo miran los comportamientos) y por qué; System, sin un usuario detrás
* (un proceso programado o un evento): los comportamientos no revisan el rol
**/
type Actor struct {
	UserId string
	RoleId string
	Reason string
	System bool
}

/**
* Change: Un cambio ya guardado
**/
type Change struct {
	Entity, Version, Schema, Table string
	Action, Behavior, Id, UserId   string
	Fields                         []string
}

/**
* Options: Dónde va el histórico (una tabla de DefineHistory en la misma base; nil: sin histórico), a quién se avisa, de
* dónde salen las tablas de los rollups y los {{auth.x}} de las tags
**/
type Options struct {
	History  *jsql.Model
	OnChange func(change Change)
	Table    func(model string) (*jsql.Model, error)
	Auth     et.Json
}

/**
* Records: Los registros de una entidad en su tabla
**/
type Records struct {
	entity *Entity
	table  *jsql.Model
	opts   Options
}

/**
* DefineHistory: Define la tabla del histórico de los registros
* @param db *jsql.DB, schema, name string
* @return *jsql.Model, error
**/
func DefineHistory(db *jsql.DB, schema, name string) (*jsql.Model, error) {
	column := func(name string, kind et.TypeData, value any) jsql.Column {
		return jsql.Column{Name: name, TypeColumn: jsql.COLUMN, TypeData: kind, Default: value}
	}
	model, err := db.Define(jsql.Define{
		Schema:  schema,
		Name:    name,
		Version: 1,
		Columns: []jsql.Column{
			column(jsql.CREATED_AT, et.DATETIME, ""), column(jsql.ID, et.KEY, ""),
			column("model", et.TEXT, ""), column("record_id", et.KEY, ""),
			column("entity", et.TEXT, ""), column("version", et.TEXT, ""),
			column("action", et.TEXT, ""), column("user_id", et.KEY, ""), column("reason", et.MEMO, ""),
			column("changes", et.JSON, et.Json{}),
		},
		PrimaryKeys: []jsql.DefIndex{{Name: jsql.ID, Sorted: true}},
		Indexes:     []jsql.DefIndex{{Name: "record_id", Sorted: true}, {Name: "model", Sorted: true}},
		IdxField:    jsql.IDX,
	})
	if err != nil {
		return nil, err
	}
	if err := model.Init(); err != nil {
		return nil, err
	}

	return model, nil
}

/**
* Open: Los registros de la entidad en su tabla; falla si a la tabla le falta un campo que la entidad usa
* @param table *jsql.Model, opts Options
* @return *Records, error
**/
func (e *Entity) Open(table *jsql.Model, opts Options) (*Records, error) {
	if table == nil || table.Db() == nil {
		return nil, errors.New(MSG_TABLE_REQUIRED)
	}
	full := table.Schema + "." + table.Name
	if _, ok := table.GetColumn(fieldId); !ok {
		return nil, fmt.Errorf(MSG_TABLE_WITHOUT_ID, full)
	}
	fields := []string{e.kindField, e.stateField}
	for _, item := range e.attributes {
		fields = append(fields, item.name)
	}
	for _, name := range fields {
		if name == "" {
			continue
		}
		if _, ok := table.GetColumn(name); !ok && table.SourceField == "" {
			return nil, fmt.Errorf(MSG_TABLE_WITHOUT_FIELD, full, name)
		}
	}
	if e.history && opts.History != nil && opts.History.Db() != table.Db() {
		return nil, errors.New(MSG_HISTORY_OTHER_DB)
	}

	return &Records{entity: e, table: table, opts: opts}, nil
}

/**
* Create: Crea un registro
* @param data et.Json, actor Actor
* @return et.Item, error (*InvalidError si no cumple las reglas)
**/
func (r *Records) Create(data et.Json, actor Actor) (et.Item, error) {
	record, changes, err := r.entity.Check(nil, data)
	if err != nil {
		return et.Item{}, err
	}
	id := strings.TrimSpace(data.Str(fieldId))
	if raw, ok := data[fieldId]; ok && raw != nil {
		if _, isText := raw.(string); !isText {
			return et.Item{}, errors.New(MSG_RECORD_ID)
		}
	}
	id = reg.GetUUID(id)

	err = r.write("", func(tx *jsql.Tx) error {
		if err := r.unique(tx, id, record, changes); err != nil {
			return err
		}
		// En toda la tabla: el id puede ser de otra entidad
		exists, err := r.table.Where(jsql.Eq(fieldId, id)).ExistsTx(tx)
		if err != nil {
			return err
		}
		if exists {
			return errors.New(MSG_RECORD_EXISTS)
		}
		row := changes.Clone()
		row[fieldId] = id
		now := timezone.Now()
		for _, name := range []string{fieldCreated, fieldUpdated} {
			if _, ok := r.table.GetColumn(name); ok {
				row[name] = now
			}
		}
		if _, ok := r.table.GetColumn(jsql.STATUS); ok && row[jsql.STATUS] == nil {
			row[jsql.STATUS] = jsql.ACTIVE
		}
		if _, err := r.table.Insert(row).ExecTx(tx); err != nil {
			return err
		}
		return r.log(tx, ActionCreate, id, nil, changes, actor)
	})
	if err != nil {
		return et.Item{}, err
	}
	r.notify(ActionCreate, "", id, changes, actor)

	return r.read(id, false)
}

/**
* Update: Cambia un registro; solo cuenta lo que sea distinto de lo guardado
* @param id string, data et.Json, actor Actor
* @return et.Item, error (*InvalidError si no cumple las reglas)
**/
func (r *Records) Update(id string, data et.Json, actor Actor) (et.Item, error) {
	changes := et.Json{}
	err := r.write(id, func(tx *jsql.Tx) error {
		current, err := r.row(tx, id)
		if err != nil {
			return err
		}
		record, fields, err := r.entity.Check(current, data)
		if err != nil || len(fields) == 0 {
			return err
		}
		if err := r.unique(tx, id, record, fields); err != nil {
			return err
		}
		changes = fields
		row := fields.Clone()
		if _, ok := r.table.GetColumn(fieldUpdated); ok {
			row[fieldUpdated] = timezone.Now()
		}
		if _, err := r.table.Update(row).Where(jsql.Eq(fieldId, id)).ExecTx(tx); err != nil {
			return err
		}
		return r.log(tx, ActionUpdate, id, current, fields, actor)
	})
	if err != nil {
		return et.Item{}, err
	}
	if len(changes) > 0 {
		r.notify(ActionUpdate, "", id, changes, actor)
	}

	return r.read(id, false)
}

/**
* Do: Hace un comportamiento sobre un registro: cambia su estado y sus campos con las reglas de la entidad. El flujo que
* corre después es de quien lo llama (Entity.Flow)
* @param id, name string, params et.Json, actor Actor
* @return et.Item: el registro como quedó (puede haber pasado a otra entidad), error (*InvalidError si no se puede)
**/
func (r *Records) Do(id, name string, params et.Json, actor Actor) (et.Item, error) {
	return r.do(id, name, params, actor, nil)
}

/**
* do: Do con una revisión más, ya dentro de la transacción y del bloqueo del registro
* @param id, name string, params et.Json, actor Actor, guard func(tx *jsql.Tx) error
* @return et.Item, error
**/
func (r *Records) do(id, name string, params et.Json, actor Actor, guard func(tx *jsql.Tx) error) (et.Item, error) {
	action, err := r.entity.behavior(name)
	if err != nil {
		return et.Item{}, err
	}
	if len(action.roles) > 0 && !actor.System && !slices.Contains(action.roles, actor.RoleId) {
		return et.Item{}, errors.New(MSG_BEHAVIOR_FORBIDDEN)
	}
	if actor.Reason == "" {
		actor.Reason, _ = params["reason"].(string)
	}

	changes, view, row := et.Json{}, et.Json{}, et.Json{}
	err = r.write(id, func(tx *jsql.Tx) error {
		current, err := r.row(tx, id)
		if err != nil {
			return err
		}
		if guard != nil {
			if err := guard(tx); err != nil {
				return err
			}
		}
		record, fields, err := r.entity.CheckDo(current, name, params)
		if err != nil {
			return err
		}
		if err := r.unique(tx, id, record, fields); err != nil {
			return err
		}
		changes = fields
		if len(fields) > 0 {
			row := fields.Clone()
			if _, ok := r.table.GetColumn(fieldUpdated); ok {
				row[fieldUpdated] = timezone.Now()
			}
			if _, err := r.table.Update(row).Where(jsql.Eq(fieldId, id)).ExecTx(tx); err != nil {
				return err
			}
		}
		// Se lee sin el discriminador: el registro pudo pasar a otra entidad
		saved, err := r.table.Where(jsql.Eq(fieldId, id)).OneTx(tx)
		if err != nil {
			return err
		}
		row, view = saved.Result, r.entity.View(saved.Result)
		return r.log(tx, ActionDo+":"+name, id, current, fields, actor)
	})
	if err != nil {
		return et.Item{}, err
	}
	r.notify(ActionDo, name, id, changes, actor)
	r.rollups([]et.Json{row}, []et.Json{view})
	r.texts([]et.Json{row}, []et.Json{view})

	return et.Item{Ok: true, Result: view}, nil
}

/**
* Delete: Borra un registro; su histórico queda
* @param id string, actor Actor
* @return et.Item: el registro borrado, error
**/
func (r *Records) Delete(id string, actor Actor) (et.Item, error) {
	var current et.Json
	err := r.write(id, func(tx *jsql.Tx) error {
		row, err := r.row(tx, id)
		if err != nil {
			return err
		}
		current = row
		if _, err := r.table.Delete().Where(jsql.Eq(fieldId, id)).ExecTx(tx); err != nil {
			return err
		}
		return r.log(tx, ActionDelete, id, row, nil, actor)
	})
	if err != nil {
		return et.Item{}, err
	}
	r.notify(ActionDelete, "", id, nil, actor)

	return et.Item{Ok: true, Result: r.entity.View(current)}, nil
}

/**
* Get: Un registro, con los campos que se devuelven y todos sus calculados
* @param id string
* @return et.Item, error
**/
func (r *Records) Get(id string) (et.Item, error) {
	return r.read(id, true)
}

/**
* read: Un registro con sus rollups y, si se pide, sus tags: al guardar no se consumen
* @param id string, tags bool
* @return et.Item, error
**/
func (r *Records) read(id string, tags bool) (et.Item, error) {
	row, err := r.row(nil, id)
	if err != nil {
		return et.Item{}, err
	}
	view := r.entity.View(row)
	r.rollups([]et.Json{row}, []et.Json{view})
	r.texts([]et.Json{row}, []et.Json{view})
	if tags {
		r.tags(row, view)
	}

	return et.Item{Ok: true, Result: view}, nil
}

/**
* Current: Un registro con todos sus campos, para aplicarle las reglas (Entity.Check); no es para devolverlo
* @param id string
* @return et.Json, error
**/
func (r *Records) Current(id string) (et.Json, error) {
	return r.row(nil, id)
}

/**
* Query: Una página de registros
* @param query et.Json: {wheres, search, orders [{field, desc}], page, limit}; solo por campos que se devuelven
* @return et.List, error
**/
func (r *Records) Query(query et.Json) (et.List, error) {
	terms, err := r.terms(query)
	if err != nil {
		return et.List{}, err
	}
	orders, ok := objects(query["orders"])
	if !ok {
		return et.List{}, errors.New(MSG_ORDERS_INVALID)
	}
	page := max(query.ValInt(1, "page"), 1)
	limit := query.ValInt(defaultLimit, "limit")
	if limit < 1 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)

	build := func() *jsql.Query {
		result := jsql.NewQuery(r.table)
		addGroups(result, terms)
		return result
	}

	all, err := build().Count()
	if err != nil {
		return et.List{}, err
	}
	reader := build()
	for _, order := range orders {
		field := order.Str("field")
		if !slices.Contains(r.entity.readable, field) {
			return et.List{}, fmt.Errorf(MSG_QUERY_FIELD, field)
		}
		reader.OrderBy(field, !order.Bool("desc"))
	}
	if len(orders) == 0 {
		if _, ok := r.table.GetColumn(fieldCreated); ok {
			reader.OrderBy(fieldCreated, false)
		}
	}
	// El id desempata: sin él, dos páginas pueden repetir una fila
	items, err := reader.OrderBy(fieldId, true).Limit(page, limit)
	if err != nil {
		return et.List{}, err
	}
	views := make([]et.Json, len(items.Result))
	for i, row := range items.Result {
		views[i] = r.entity.View(row)
	}
	r.rollups(items.Result, views)
	r.texts(items.Result, views)
	items.Result = views

	return items.ToList(all, page, limit), nil
}

/**
* terms: Las condiciones de una consulta como grupos unidos por or, cada uno con el discriminador de la entidad: un or de
* quien consulta no puede traer registros de otra. La búsqueda es un grupo por campo
* @param query et.Json
* @return [][]*et.Condition, error
**/
func (r *Records) terms(query et.Json) ([][]*et.Condition, error) {
	wheres, ok := objects(query["wheres"])
	if !ok {
		return nil, fmt.Errorf(MSG_MUST_BE_LIST, "wheres")
	}
	check := &validator{Report: &Report{}, fields: map[string]bool{}}
	for _, where := range wheres {
		// Aquí la forma y el operador; el campo, abajo
		conditions, err := et.ToConditions([]et.Json{where})
		if err != nil {
			return nil, err
		}
		check.fields[conditions[0].Field.String()] = true
		check.where("wheres", where)
	}
	if err := check.Err(); err != nil {
		return nil, err
	}
	conditions, err := et.ToConditions(wheres)
	if err != nil {
		return nil, err
	}

	for _, item := range conditions {
		if name := item.Field.String(); !slices.Contains(r.entity.readable, name) {
			return nil, fmt.Errorf(MSG_QUERY_FIELD, name)
		}
		// El valor puede ser otro campo: también tiene que ser de los que se devuelven
		if ref, ok := item.Value.Value.(et.Field); ok && !slices.Contains(r.entity.readable, ref.Str()) {
			return nil, fmt.Errorf(MSG_QUERY_FIELD, ref.Str())
		}
	}
	groups := orGroups(conditions)

	searches := [][]*et.Condition{{}}
	if text := strings.TrimSpace(query.Str("search")); text != "" {
		if len(r.entity.search) == 0 {
			return nil, errors.New(MSG_SEARCH_EMPTY)
		}
		searches = [][]*et.Condition{}
		for _, name := range r.entity.search {
			searches = append(searches, []*et.Condition{jsql.Like(name, "%"+text+"%")})
		}
	}

	result, total := [][]*et.Condition{}, 0
	for _, group := range groups {
		for _, search := range searches {
			term := []*et.Condition{}
			if r.entity.kindField != "" {
				term = append(term, jsql.Eq(r.entity.kindField, r.entity.kindValue))
			}
			term = append(append(term, group...), search...)
			total += len(term)
			if total > maxConditions {
				return nil, fmt.Errorf(MSG_QUERY_TOO_LONG, maxConditions)
			}
			result = append(result, term)
		}
	}

	return result, nil
}

/**
* History: Los cambios de un registro, del más reciente al más antiguo; también los de uno borrado
* @param id string, page, limit int
* @return et.List: {created_at, entity, version, action, user_id, reason, changes {campo: {old, new}}}, error
**/
func (r *Records) History(id string, page, limit int) (et.List, error) {
	page = max(page, 1)
	if limit < 1 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)
	if r.opts.History == nil {
		empty := et.Items{Result: []et.Json{}}
		return empty.ToList(0, page, limit), nil
	}
	if err := r.traceable(id); err != nil {
		return et.List{}, err
	}

	build := func() *jsql.Query {
		return r.opts.History.Where(jsql.Eq("model", r.full())).And(jsql.Eq("record_id", id))
	}
	all, err := build().Count()
	if err != nil {
		return et.List{}, err
	}
	// El id es un UUID v7: ordena por el momento en que se creó
	items, err := build().OrderBy(jsql.ID, false).Limit(page, limit)
	if err != nil {
		return et.List{}, err
	}
	for i, row := range items.Result {
		changes, _ := object(row["changes"])
		items.Result[i] = et.Json{
			jsql.ID: row[jsql.ID], jsql.CREATED_AT: row[jsql.CREATED_AT], "entity": row["entity"], "version": row["version"],
			"action": row["action"], "user_id": row["user_id"], "reason": row["reason"], "changes": r.entity.View(changes),
		}
	}

	return items.ToList(all, page, limit), nil
}

/**
* traceable: Si el histórico de un registro es de esta entidad: el registro lo es o, si ya no está, lo fue al borrarse
* @param id string
* @return error
**/
func (r *Records) traceable(id string) error {
	exists, err := r.table.Where(jsql.Eq(fieldId, id)).Exists()
	if err != nil {
		return err
	}
	if exists {
		_, err := r.row(nil, id)
		return err
	}
	last, err := r.opts.History.
		Where(jsql.Eq("model", r.full())).
		And(jsql.Eq("record_id", id)).
		OrderBy(jsql.ID, false).
		One()
	if err != nil {
		return err
	}
	if !last.Ok || last.Result.Str("entity") != r.entity.Name {
		return errors.New(MSG_RECORD_NOT_FOUND)
	}

	return nil
}

/**
* full: El modelo de la entidad, esquema.nombre
* @return string
**/
func (r *Records) full() string {
	return r.table.Schema + "." + r.table.Name
}

/**
* row: La fila de un registro de esta entidad, con los ocultos que usan sus reglas
* @param tx *jsql.Tx, id string
* @return et.Json, error
**/
func (r *Records) row(tx *jsql.Tx, id string) (et.Json, error) {
	query := func() *jsql.Query {
		result := r.table.Where(jsql.Eq(fieldId, id))
		if r.entity.kindField != "" {
			result = result.And(jsql.Eq(r.entity.kindField, r.entity.kindValue))
		}
		return result
	}
	item, err := query().OneTx(tx)
	if err != nil {
		return nil, err
	}
	if !item.Ok {
		return nil, errors.New(MSG_RECORD_NOT_FOUND)
	}

	missing := []string{}
	for _, name := range r.table.Hiddens {
		if _, ok := item.Result[name]; !ok && r.entity.uses(name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		hidden, err := query().Select(missing...).OneTx(tx)
		if err != nil {
			return nil, err
		}
		for _, name := range missing {
			item.Result[name] = hidden.Result[name]
		}
	}

	return item.Result, nil
}

/**
* uses: Si las reglas de la entidad leen un campo
* @param name string
* @return bool
**/
func (e *Entity) uses(name string) bool {
	return slices.ContainsFunc(e.attributes, func(item attribute) bool { return item.name == name }) ||
		slices.ContainsFunc(e.conditions, func(item condition) bool {
			return slices.ContainsFunc(item.where, func(cond *et.Condition) bool { return cond.Field.String() == name })
		})
}

/**
* unique: Si los atributos únicos que cambian no los tiene otro registro de la entidad; si el registro pasa a otro valor
* del discriminador, se revisan todos, entre los de ese valor
* @param tx *jsql.Tx, id string, record, changes et.Json
* @return error (*InvalidError)
**/
func (r *Records) unique(tx *jsql.Tx, id string, record, changes et.Json) error {
	failures := []Failure{}
	_, moved := changes[r.entity.kindField]
	for _, item := range r.entity.attributes {
		if _, changed := changes[item.name]; !item.unique || !(changed || moved) || blank(record[item.name]) {
			continue
		}
		query := r.table.Where(jsql.Eq(item.name, record[item.name])).And(jsql.Neg(fieldId, id))
		if r.entity.kindField != "" {
			query = query.And(jsql.Eq(r.entity.kindField, record[r.entity.kindField]))
		}
		taken, err := query.ExistsTx(tx)
		if err != nil {
			return err
		}
		if taken {
			failures = append(failures, Failure{Field: item.name, Rule: RuleUnique, Message: fmt.Sprintf(MSG_RECORD_UNIQUE, item.label)})
		}
	}
	if len(failures) > 0 {
		return &InvalidError{Failures: failures}
	}

	return nil
}

/**
* log: Guarda el histórico de un cambio, si la entidad lo lleva; de un campo oculto no guarda el valor
* @param tx *jsql.Tx, action, id string, old, new et.Json, actor Actor
* @return error
**/
func (r *Records) log(tx *jsql.Tx, action, id string, old, new et.Json, actor Actor) error {
	if !r.entity.history || r.opts.History == nil {
		return nil
	}

	fields := sortedKeys(new)
	if action == ActionDelete {
		fields = sortedKeys(old)
	}
	changes := et.Json{}
	for _, name := range fields {
		switch {
		case name == jsql.SOURCE || name == jsql.IDX:
			continue
		case slices.Contains(r.entity.model.Hiddens, name) || slices.Contains(r.table.Hiddens, name):
			changes[name] = et.Json{"hidden": true}
		default:
			change := et.Json{}
			if old != nil {
				change["old"] = old[name]
			}
			if new != nil {
				change["new"] = new[name]
			}
			changes[name] = change
		}
	}
	_, err := r.opts.History.Insert(et.Json{
		jsql.ID: reg.UUID(), jsql.CREATED_AT: timezone.Now(), "model": r.full(), "record_id": id,
		"entity": r.entity.Name, "version": r.entity.Version, "action": action,
		"user_id": actor.UserId, "reason": actor.Reason, "changes": changes,
	}).ExecTx(tx)

	return err
}

/**
* notify: Avisa de un cambio guardado
* @param action, behavior, id string, changes et.Json, actor Actor
**/
func (r *Records) notify(action, behavior, id string, changes et.Json, actor Actor) {
	if r.opts.OnChange == nil {
		return
	}
	r.opts.OnChange(Change{
		Entity: r.entity.Name, Version: r.entity.Version, Schema: r.table.Schema, Table: r.table.Name,
		Action: action, Behavior: behavior, Id: id, UserId: actor.UserId, Fields: sortedKeys(changes),
	})
}

// locks: un bloqueo por tabla o registro dentro del proceso
var locks sync.Map

/**
* write: Corre una escritura en una transacción, una a la vez por registro o, si la entidad tiene atributos únicos, por
* tabla. En PostgreSQL vale entre réplicas; en los demás motores, solo dentro del proceso
* @param id string, fn func(tx *jsql.Tx) error
* @return error
**/
func (r *Records) write(id string, fn func(tx *jsql.Tx) error) error {
	db := r.table.Db()
	key := r.full()
	if !slices.ContainsFunc(r.entity.attributes, func(item attribute) bool { return item.unique }) {
		if id != "" {
			key += "/" + id
		} else {
			key = ""
		}
	}

	tx := jsql.NewTx()
	// Con un error o un panic la transacción se deshace; tras confirmarla no hace nada
	defer tx.Rollback()
	if key != "" {
		if db.Driver == jsql.DriverPostgres {
			if _, err := db.SqlTx(tx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))::text AS locked", "et/entity:"+key); err != nil {
				return err
			}
		} else {
			mutex, _ := locks.LoadOrStore(db.ID+":"+r.full(), &sync.Mutex{})
			mutex.(*sync.Mutex).Lock()
			defer mutex.(*sync.Mutex).Unlock()
		}
	}
	if err := fn(tx); err != nil {
		return err
	}

	return tx.Commit()
}

/**
* Entity: La entidad de los registros
* @return *Entity
**/
func (r *Records) Entity() *Entity {
	return r.entity
}
