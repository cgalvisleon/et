package jflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jwf"
	"github.com/cgalvisleon/et/timezone"
)

// instanceStatuses: los estados de una ejecución (los de jwf)
var instanceStatuses = []string{
	string(jwf.CREATED),
	string(jwf.PENDING),
	string(jwf.RUNNING),
	string(jwf.ROLLBACK),
	string(jwf.DONE),
	string(jwf.FAILED),
	string(jwf.CANCEL),
	string(jwf.COMPLETED),
	string(jwf.ARCHIVED),
}

/**
* instancesCrud: Los métodos comunes sobre las ejecuciones
* @return entity
**/
func (s *Store) instancesCrud() entity {
	return entity{
		model:    func() *jsql.Model { return s.instances },
		notFound: &MSG_INSTANCE_NOT_FOUND,
		deleted:  &MSG_INSTANCE_DELETED_SUCCESSFULLY,
		statuses: instanceStatuses,
	}
}

/**
* plainJson: Los datos de jwf como JSON plano para jsql
* @param data et.Json
* @return et.Json, error
**/
func plainJson(data et.Json) (et.Json, error) {
	bt, err := json.Marshal(data)
	if err != nil {
		return et.Json{}, err
	}

	result := et.Json{}
	err = json.Unmarshal(bt, &result)
	return result, err
}

/**
* upsertInstance: Guarda una ejecución de un flujo
* @param tenantId, moduleId, instanceId, userId string, data et.Json
* @return et.Item, error
**/
func (s *Store) upsertInstance(tenantId, moduleId, instanceId, userId string, data et.Json) (et.Item, error) {
	flowId := data.TrimString("flow_id")
	if flowId == "" {
		return et.Item{}, errors.New(MSG_FLOW_REQUIRED)
	}

	data, err := plainJson(data)
	if err != nil {
		return et.Item{}, err
	}

	status := data.TrimString(jsql.STATUS)
	if status == "" {
		status = string(jwf.CREATED)
	}
	if !slices.Contains(instanceStatuses, status) {
		return et.Item{}, fmt.Errorf(MSG_INVALID_INSTANCE_STATUS, status)
	}

	for _, key := range []string{jsql.CREATED_AT, jsql.UPDATED_AT, jsql.SOURCE, jsql.IDX} {
		delete(data, key)
	}
	data[jsql.ID] = instanceId
	data[jsql.TENANT_ID] = tenantId
	data[MODULE_ID] = moduleId
	data["flow_id"] = flowId
	data["user_id"] = userId
	now := timezone.Now()
	return s.instances.
		Upsert(data).
		BeforeInsert(func(tx *jsql.Tx, old, new et.Json) error {
			if data.TrimString(jsql.CODE) == "" {
				code, err := s.host.Code(SerieInstance)
				if err != nil {
					return err
				}
				new[jsql.CODE] = code
			}
			new[jsql.STATUS] = status
			new[jsql.CREATED_AT] = now
			new[jsql.UPDATED_AT] = now
			if new.Str("started_at") == "" {
				new["started_at"] = now
			}
			return nil
		}).
		BeforeUpdate(func(tx *jsql.Tx, old, new et.Json) error {
			delete(new, jsql.TENANT_ID)
			delete(new, MODULE_ID)
			new[jsql.UPDATED_AT] = now
			return nil
		}).
		Where(jsql.Eq(jsql.ID, instanceId)).
		One()
}

/**
* instanceOf: Una ejecución que el tenant puede ver: la suya o, desde el tenant público, cualquiera
* @param scope Scope, id string
* @return et.Item, error
**/
func (s *Store) instanceOf(scope Scope, id string) (et.Item, error) {
	current, err := s.instancesCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	owner := current.Result.Str(jsql.TENANT_ID)
	if owner != scope.TenantId && scope.TenantId != PublicTenantId {
		return et.Item{}, errors.New(MSG_INSTANCE_NOT_FOUND)
	}

	return current, nil
}

/**
* GetInstance: Una ejecución del tenant
* @param scope Scope, id string
* @return et.Item, error
**/
func (s *Store) GetInstance(scope Scope, id string) (et.Item, error) {
	return s.instanceOf(scope, id)
}

/**
* StatusInstance: Cambia el estado de una ejecución del tenant
* @param scope Scope, id, status string
* @return et.Item, error
**/
func (s *Store) StatusInstance(scope Scope, id, status string) (et.Item, error) {
	if _, err := s.instanceOf(scope, id); err != nil {
		return et.Item{}, err
	}

	return s.instancesCrud().status(id, status)
}

/**
* RunInstance: Vuelve a correr una ejecución desde su disparador, con el ctx dado o el suyo
* @param scope Scope, id string, ctx, tags et.Json
* @return et.Json, error
**/
func (s *Store) RunInstance(scope Scope, id string, ctx, tags et.Json) (et.Json, error) {
	current, err := s.instanceOf(scope, id)
	if err != nil {
		return et.Json{}, err
	}

	row := current.Result
	if len(ctx) == 0 {
		ctx = row.Json("ctx")
	}

	return s.RunFlow(scope, row.Str("flow_id"), row.Json("trigger").Str("start_id"), id, ctx, tags)
}

/**
* QueryInstances: Una página de las ejecuciones de un flujo en el tenant; sin selects ni wheres, los de la tabla de
* ejecuciones del flujo (instances_table)
* @param scope Scope, flowId string, body et.Json
* @return et.List, error
**/
func (s *Store) QueryInstances(scope Scope, flowId string, body et.Json) (et.List, error) {
	current, err := s.flowsCrud().row(flowId)
	if err != nil {
		return et.List{}, err
	}

	table := current.Result.Json("config").Json(InstancesTableKey)
	query := QueryOf(body)
	if len(query.Selects) == 0 {
		query.Selects = tableSelects(table)
	}
	if _, has := body["limit"]; !has && table.Int("rows") > 0 {
		query.Limit = min(table.Int("rows"), MaxLimit)
	}
	if status := table.Json("status").Json("id"); len(status) > 0 {
		if _, has := body["wheres"]; !has {
			query.Wheres = append(query.Wheres, et.Json{"and": et.Json{jsql.STATUS: status}})
		}
	}

	query.Wheres = append([]et.Json{
		{"where": et.Json{"flow_id": et.Json{"eq": flowId}}},
		{"and": et.Json{jsql.TENANT_ID: et.Json{"eq": scope.TenantId}}},
	}, query.Wheres...)
	return s.instancesCrud().query(query)
}

/**
* tableSelects: Las columnas de la tabla de ejecuciones, con id y status
* @param table et.Json
* @return []string
**/
func tableSelects(table et.Json) []string {
	columns := table.ArrayJson("columnsConfig")
	if len(columns) == 0 {
		return []string{}
	}

	selects := []string{jsql.ID, jsql.STATUS}
	for _, column := range columns {
		id := column.Str("id")
		if id != "" && !slices.Contains(selects, id) {
			selects = append(selects, id)
		}
	}

	return selects
}
