package jflow

import (
	"errors"
	"slices"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/timezone"
)

// Los límites de una página de consulta
const (
	DefaultLimit = 30
	MaxLimit     = 1000
)

// entity: los métodos que comparten flujos, pasos, scripts y ejecuciones; los mensajes van por puntero porque se traducen
// en init()
type entity struct {
	model       func() *jsql.Model
	notFound    *string
	notEditable *string
	deleted     *string
	view        func(row et.Json) et.Json
	statuses    []string
	module      bool // si el module_id se cambia al actualizar (los flujos, los pasos y los scripts)
}

/**
* textOf: El texto de un mensaje
* @param message *string
* @return string
**/
func textOf(message *string) string {
	if message == nil {
		return ""
	}

	return *message
}

/**
* viewOf: La fila como se responde
* @param item et.Item
* @return et.Item
**/
func (e entity) viewOf(item et.Item) et.Item {
	if e.view != nil && item.Ok {
		item.Result = e.view(item.Result)
	}

	return item
}

/**
* exists: Si existe la fila
* @param id string
* @return bool, error
**/
func (e entity) exists(id string) (bool, error) {
	return e.model().
		Where(jsql.Eq(jsql.ID, id)).
		Exists()
}

/**
* row: La fila tal como está guardada, o el mensaje de no encontrado
* @param id string
* @return et.Item, error
**/
func (e entity) row(id string) (et.Item, error) {
	result, err := e.model().
		Where(jsql.Eq(jsql.ID, id)).
		One()
	if err != nil {
		return et.Item{}, err
	}

	if !result.Ok {
		return et.Item{}, errors.New(textOf(e.notFound))
	}

	return result, nil
}

/**
* get: La fila como se responde
* @param id string
* @return et.Item, error
**/
func (e entity) get(id string) (et.Item, error) {
	result, err := e.row(id)
	if err != nil {
		return et.Item{}, err
	}

	return e.viewOf(result), nil
}

/**
* status: Cambia el estado (active, archived o uno de statuses)
* @param id, status string
* @return et.Item, error
**/
func (e entity) status(id, status string) (et.Item, error) {
	status = strings.TrimSpace(status)
	if status != jsql.ACTIVE && status != jsql.ARCHIVED && !slices.Contains(e.statuses, status) {
		return et.Item{}, errors.New(MSG_INVALID_STATUS)
	}

	current, err := e.row(id)
	if err != nil {
		return et.Item{}, err
	}

	if current.Result.Str(jsql.STATUS) == status {
		return e.viewOf(current), nil
	}

	now := timezone.Now()
	result, err := e.model().
		Update(et.Json{jsql.STATUS: status}).
		Where(jsql.Eq(jsql.ID, id)).
		BeforeUpdate(func(tx *jsql.Tx, old, new et.Json) error {
			new[jsql.UPDATED_AT] = now
			return nil
		}).
		One()
	if err != nil {
		return et.Item{}, err
	}

	return e.viewOf(result), nil
}

/**
* update: Actualiza una fila activa o pendiente; taken valida que la fila nueva no choque con otra
* @param id string, data et.Json, taken func(new et.Json) error
* @return et.Item, error
**/
func (e entity) update(id string, data et.Json, taken func(new et.Json) error) (et.Item, error) {
	current, err := e.row(id)
	if err != nil {
		return et.Item{}, err
	}

	status := current.Result.Str(jsql.STATUS)
	if status != jsql.ACTIVE && status != "pending" {
		return et.Item{}, errors.New(textOf(e.notEditable))
	}

	for _, key := range []string{jsql.ID, jsql.CREATED_AT, jsql.UPDATED_AT, jsql.STATUS, jsql.SOURCE, jsql.IDX, jsql.CODE, jsql.TENANT_ID, APP_ID} {
		delete(data, key)
	}
	if !e.module {
		delete(data, MODULE_ID)
	}
	if len(data) == 0 {
		return e.viewOf(current), nil
	}

	now := timezone.Now()
	result, err := e.model().
		Update(data).
		Where(jsql.Eq(jsql.ID, id)).
		BeforeUpdate(func(tx *jsql.Tx, old, new et.Json) error {
			if taken != nil {
				if err := taken(new); err != nil {
					return err
				}
			}

			new[jsql.UPDATED_AT] = now
			return nil
		}).
		One()
	if err != nil {
		return et.Item{}, err
	}

	return e.viewOf(result), nil
}

/**
* remove: Borra una fila y responde {message}
* @param id string
* @return et.Item, error
**/
func (e entity) remove(id string) (et.Item, error) {
	found, err := e.exists(id)
	if err != nil {
		return et.Item{}, err
	}

	if !found {
		return et.Item{}, errors.New(textOf(e.notFound))
	}

	_, err = e.model().
		Delete().
		Where(jsql.Eq(jsql.ID, id)).
		Exec()
	if err != nil {
		return et.Item{}, err
	}

	return et.Item{Ok: true, Result: et.Json{"message": textOf(e.deleted)}}, nil
}

/**
* query: Una página de filas, cada una como se responde
* @param query Query
* @return et.List, error
**/
func (e entity) query(query Query) (et.List, error) {
	result, err := pageOf(e.model(), query)
	if err != nil {
		return et.List{}, err
	}

	if e.view != nil {
		for i, row := range result.Result {
			result.Result[i] = e.view(row)
		}
	}

	return result, nil
}

// Query: una consulta: columnas, condiciones (con search y orders), página y filas por página
type Query struct {
	Selects []string
	Wheres  []et.Json
	Orders  []et.Json
	Search  string
	Page    int
	Limit   int
}

/**
* QueryOf: Una consulta desde su cuerpo {selects, wheres, search, orders, page, limit}
* @param body et.Json
* @return Query
**/
func QueryOf(body et.Json) Query {
	result := Query{
		Selects: []string{},
		Wheres:  body.ArrayJson("wheres"),
		Orders:  body.ArrayJson("orders"),
		Search:  strings.TrimSpace(body.Str("search")),
		Page:    max(body.ValInt(1, "page"), 1),
		Limit:   body.ValInt(DefaultLimit, "limit"),
	}
	for _, value := range body.ArrayStr("selects") {
		if value != "" {
			result.Selects = append(result.Selects, value)
		}
	}
	if result.Limit < 1 {
		result.Limit = DefaultLimit
	}
	result.Limit = min(result.Limit, MaxLimit)

	return result
}

/**
* first: La consulta con una condición delante de las demás
* @param where et.Json
* @return Query
**/
func (s Query) first(where et.Json) Query {
	s.Wheres = append([]et.Json{where}, s.Wheres...)
	return s
}

/**
* pageOf: Una página de un modelo con las condiciones, la búsqueda y el orden de una consulta
* @param model *jsql.Model, query Query
* @return et.List, error
**/
func pageOf(model *jsql.Model, query Query) (et.List, error) {
	build := func() (*jsql.Query, error) {
		ql := jsql.NewQuery(model, "A")
		if query.Search != "" {
			ql.Search(query.Search, "")
		}
		for i, where := range query.Wheres {
			condition, err := et.ToCondition(where)
			if err != nil {
				return nil, err
			}
			if i > 0 && condition.Connector == et.NaC {
				condition.Connector = et.AND
			}
			ql.AddCondition(condition)
		}
		return ql, nil
	}

	counter, err := build()
	if err != nil {
		return et.List{}, err
	}

	all, err := counter.Count()
	if err != nil {
		return et.List{}, err
	}

	reader, err := build()
	if err != nil {
		return et.List{}, err
	}

	for _, order := range query.Orders {
		field := order.Str("field")
		if _, ok := model.GetColumn(field); ok {
			reader.OrderBy(field, !order.Bool("desc"))
		}
	}

	items, err := reader.
		Select(query.Selects...).
		Limit(query.Page, query.Limit)
	if err != nil {
		return et.List{}, err
	}

	return items.ToList(all, query.Page, query.Limit), nil
}
