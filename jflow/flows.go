package jflow

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jwf"
	"github.com/cgalvisleon/et/reg"
	"github.com/cgalvisleon/et/timezone"
)

// InstancesTableKey: la clave del config de un flujo con la tabla de sus ejecuciones (rows, status, statusOptions y
// columnsConfig de una datatable)
const InstancesTableKey = "instances_table"

/**
* flowsCrud: Los métodos comunes sobre los flujos
* @return entity
**/
func (s *Store) flowsCrud() entity {
	return entity{
		model:       func() *jsql.Model { return s.flows },
		notFound:    &MSG_FLOW_NOT_FOUND,
		notEditable: &MSG_FLOW_NOT_EDITABLE,
		deleted:     &MSG_FLOW_DELETED_SUCCESSFULLY,
		view:        s.hooks.View,
		module:      true,
	}
}

/**
* configOf: El config de un registro: un objeto o su texto JSON; vacío, {}
* @param value any
* @return et.Json, error
**/
func configOf(value any) (et.Json, error) {
	switch v := value.(type) {
	case nil:
		return et.Json{}, nil
	case string:
		if strings.TrimSpace(v) == "" {
			return et.Json{}, nil
		}
		result := et.Json{}
		if err := json.Unmarshal([]byte(v), &result); err != nil {
			return nil, errors.New(MSG_INVALID_CONFIG)
		}
		return result, nil
	}

	if result, ok := jsonOf(value); ok {
		return result, nil
	}

	return nil, errors.New(MSG_INVALID_CONFIG)
}

/**
* flowConfig: El config de un flujo revisado: pasos, conexiones, tabla de ejecuciones, constantes, recursos y disparadores
* @param value any
* @return et.Json, error
**/
func flowConfig(value any) (et.Json, error) {
	config, err := configOf(value)
	if err != nil {
		return nil, err
	}

	steps := et.Json{}
	if raw, has := config["steps"]; has && raw != nil {
		list, ok := jsonOf(raw)
		if !ok {
			return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, "steps")
		}
		for node, step := range list {
			if _, ok := jsonOf(step); !ok {
				return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, "steps."+node)
			}
		}
		steps = list
	}

	if raw, has := config["connections"]; has && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, "connections")
		}
		for i, item := range list {
			connection, ok := jsonOf(item)
			if !ok {
				return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, fmt.Sprintf("connections[%d]", i))
			}
			for _, end := range []string{"source", "target"} {
				ref := connection.Json(end)
				port := ref.Str("port")
				if _, exists := steps[ref.Str("steper_id")]; !exists || (port != "input" && port != "output" && port != "error") {
					return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, fmt.Sprintf("connections[%d].%s", i, end))
				}
			}
		}
	}

	for _, key := range []string{InstancesTableKey, "constants", "variables"} {
		if raw, has := config[key]; has && raw != nil {
			if _, ok := jsonOf(raw); !ok {
				return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, key)
			}
		}
	}

	if raw, has := config["resources"]; has && raw != nil {
		if _, ok := raw.([]any); !ok {
			return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, "resources")
		}
	}

	// models y published son claves de antes: ya no se guardan
	delete(config, "models")
	delete(config, "published")

	if raw, has := config["triggers"]; has && raw != nil {
		_, isObject := jsonOf(raw)
		_, isList := raw.([]any)
		if !isObject && !isList {
			return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, "triggers")
		}
	}

	if raw, has := config["transaction"]; has && raw != nil {
		transaction, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf(MSG_INVALID_FLOW_CONFIG, "transaction")
		}
		if transaction {
			if err := checkTransaction(steps); err != nil {
				return nil, err
			}
		}
	}

	return config, nil
}

/**
* WithScripts: Los pasos con definition y on_publish como []jwf.Script (un nodo viejo los guardaba como texto)
* @param steps et.Json
* @return et.Json
**/
func WithScripts(steps et.Json) et.Json {
	for id, raw := range steps {
		step, ok := jsonOf(raw)
		if !ok {
			continue
		}

		for _, key := range []string{"definition", "on_publish"} {
			code, isText := step[key].(string)
			if !isText {
				continue
			}

			scripts := []et.Json{}
			if strings.TrimSpace(code) != "" {
				scripts = append(scripts, et.Json{"code": code, "language": jwf.LANGUAGE_JAVASCRIPT, "name": "", "description": "", "version": 1})
			}
			step[key] = scripts
		}
		steps[id] = step
	}

	return steps
}

/**
* nameOf: El nombre de un flujo o un paso: el enviado o, vacío, su título o su tag
* @param data et.Json
* @return string
**/
func nameOf(data et.Json) string {
	return cmp.Or(data.TrimString("name"), data.TrimString("title"), data.TrimString("tag"))
}

/**
* flowTaken: Si otro flujo ya tiene el tag y la versión
* @param new, old et.Json, id string
* @return error
**/
func (s *Store) flowTaken(new, old et.Json, id string) error {
	query := s.flows.
		Where(jsql.Eq("tag", keyOf(new, old, "tag"))).
		And(jsql.Eq("version", keyOf(new, old, "version")))
	if id != "" {
		query = query.And(jsql.Neg(jsql.ID, id))
	}

	exists, err := query.Exists()
	if err != nil {
		return err
	}

	if exists {
		return errors.New(MSG_FLOW_TAKEN)
	}

	return nil
}

/**
* keyOf: Un campo llave después de actualizar: el que viene o, si no viene, el guardado
* @param new, old et.Json, field string
* @return string
**/
func keyOf(new, old et.Json, field string) string {
	if _, has := new[field]; has {
		return new.Str(field)
	}

	return old.Str(field)
}

/**
* guard: Solo el tenant dueño (o el público) cambia una fila de otro tenant
* @param scope Scope, row et.Json
* @return error
**/
func guard(scope Scope, row et.Json) error {
	tenantId := row.Str(jsql.TENANT_ID)
	if tenantId == "" || tenantId == PublicTenantId || scope.TenantId == PublicTenantId {
		return nil
	}

	if tenantId != scope.TenantId {
		return errors.New(MSG_NOT_OWNER)
	}

	return nil
}

/**
* owned: Las condiciones de una consulta con las del tenant y las públicas delante
* @param query Query, tenantId string
* @return Query
**/
func owned(query Query, tenantId string) Query {
	return query.first(et.Json{"where": et.Json{jsql.TENANT_ID: et.Json{"in": []any{tenantId, PublicTenantId}}}})
}

/**
* changed: Avisa que un flujo cambió: rehace sus disparadores y llama a Hooks.Changed
* @param row et.Json
**/
func (s *Store) changed(row et.Json) {
	id := row.Str(jsql.ID)
	s.triggers.syncFlow(id)
	if s.hooks.Changed != nil {
		s.hooks.Changed(row)
	}
}

/**
* moduleOf: Limpia el module_id si viene y lo revisa con Hooks.Module (un flujo, un paso o un script)
* @param data et.Json
* @return error
**/
func (s *Store) moduleOf(data et.Json) error {
	if _, ok := data[MODULE_ID]; !ok {
		return nil
	}

	data[MODULE_ID] = data.TrimString(MODULE_ID)
	if s.hooks.Module == nil {
		return nil
	}

	return s.hooks.Module(data.Str(MODULE_ID))
}

/**
* NewFlow: Crea un flujo del tenant y el módulo de quien pide (un tenant_id o module_id del cuerpo mandan si el Host lo deja)
* @param scope Scope, data et.Json
* @return et.Item, error
**/
func (s *Store) NewFlow(scope Scope, data et.Json) (et.Item, error) {
	tenantId := cmp.Or(data.TrimString(jsql.TENANT_ID), scope.TenantId)
	if tenantId == "" {
		return et.Item{}, errors.New(MSG_TENANT_ID_REQUIRED)
	}

	data[jsql.TENANT_ID] = tenantId
	data[MODULE_ID] = cmp.Or(scope.ModuleId, data.TrimString(MODULE_ID))
	delete(data, jsql.CODE)
	if err := s.moduleOf(data); err != nil {
		return et.Item{}, err
	}

	name := nameOf(data)
	if name == "" {
		return et.Item{}, errors.New(MSG_NAME_REQUIRED)
	}
	data["name"] = name
	data["version"] = data.TrimString("version")

	config, err := flowConfig(data["config"])
	if err != nil {
		return et.Item{}, err
	}
	if s.hooks.Resources != nil {
		if err := s.hooks.Resources(config, et.Json{}); err != nil {
			return et.Item{}, err
		}
	}
	data["config"] = config

	now := timezone.Now()
	data[jsql.ID] = reg.GetUUID(data.TrimString(jsql.ID))
	result, err := s.flows.
		Insert(data).
		BeforeInsert(func(tx *jsql.Tx, old, new et.Json) error {
			if err := s.flowTaken(new, et.Json{}, ""); err != nil {
				return err
			}

			code, err := s.host.Code(SerieFlow)
			if err != nil {
				return err
			}
			new[jsql.CODE] = code
			new["tag"] = cmp.Or(new.LowerString("tag"), strings.ToLower(code))
			new[jsql.CREATED_AT] = now
			new[jsql.UPDATED_AT] = now
			new[jsql.STATUS] = jsql.ACTIVE
			if s.hooks.BeforeInsert != nil {
				return s.hooks.BeforeInsert(tx, new)
			}
			return nil
		}).
		One()
	if err != nil {
		return et.Item{}, err
	}

	s.changed(result.Result)
	result = s.flowsCrud().viewOf(result)
	return s.detailOf(result)
}

/**
* UpdateFlow: Actualiza un flujo (solo lo que viene); el tag no se vacía y va en minúsculas
* @param scope Scope, id string, data et.Json
* @return et.Item, error
**/
func (s *Store) UpdateFlow(scope Scope, id string, data et.Json) (et.Item, error) {
	current, err := s.flowsCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	if err := guard(scope, current.Result); err != nil {
		return et.Item{}, err
	}

	if data["tag"] != nil {
		tag := data.LowerString("tag")
		if tag == "" {
			return et.Item{}, errors.New(MSG_TAG_REQUIRED)
		}
		data["tag"] = tag
	}

	if data["version"] != nil {
		data["version"] = data.TrimString("version")
	}

	if data["name"] != nil {
		name := data.TrimString("name")
		if name == "" {
			return et.Item{}, errors.New(MSG_NAME_REQUIRED)
		}
		data["name"] = name
	}

	if err := s.moduleOf(data); err != nil {
		return et.Item{}, err
	}

	if data["config"] != nil {
		config, err := flowConfig(data["config"])
		if err != nil {
			return et.Item{}, err
		}
		if s.hooks.Resources != nil {
			if err := s.hooks.Resources(config, current.Result.Json("config")); err != nil {
				return et.Item{}, err
			}
		}
		data["config"] = config
	}

	result, err := s.flowsCrud().update(id, data, func(new et.Json) error {
		return s.flowTaken(new, et.Json{}, id)
	})
	if err != nil {
		return et.Item{}, err
	}

	s.changed(result.Result)
	return s.detailOf(result)
}

/**
* StatusFlow: Cambia el estado de un flujo (active o archived)
* @param scope Scope, id, status string
* @return et.Item, error
**/
func (s *Store) StatusFlow(scope Scope, id, status string) (et.Item, error) {
	current, err := s.flowsCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	if err := guard(scope, current.Result); err != nil {
		return et.Item{}, err
	}

	result, err := s.flowsCrud().status(id, status)
	if err != nil {
		return et.Item{}, err
	}

	s.changed(result.Result)
	return result, nil
}

/**
* GetFlow: Un flujo
* @param id string
* @return et.Item, error
**/
func (s *Store) GetFlow(id string) (et.Item, error) {
	result, err := s.flowsCrud().get(id)
	if err != nil {
		return et.Item{}, err
	}

	return s.detailOf(result)
}

/**
* detailOf: Un flujo con lo que le suma el proyecto (Hooks.Detail)
* @param item et.Item
* @return et.Item, error
**/
func (s *Store) detailOf(item et.Item) (et.Item, error) {
	if s.hooks.Detail == nil || !item.Ok {
		return item, nil
	}

	row, err := s.hooks.Detail(item.Result)
	if err != nil {
		return et.Item{}, err
	}
	item.Result = row
	return item, nil
}

/**
* FlowRow: La fila de un flujo tal cual, con sus secretos
* @param id string
* @return et.Item, error
**/
func (s *Store) FlowRow(id string) (et.Item, error) {
	return s.flowsCrud().row(id)
}

/**
* GetFlowByTag: El flujo activo con ese tag
* @param tag string
* @return et.Item, error
**/
func (s *Store) GetFlowByTag(tag string) (et.Item, error) {
	result, err := s.flows.
		Where(jsql.Eq("tag", strings.ToLower(strings.TrimSpace(tag)))).
		And(jsql.Eq(jsql.STATUS, jsql.ACTIVE)).
		One()
	if err != nil {
		return et.Item{}, err
	}

	if !result.Ok {
		return et.Item{}, errors.New(MSG_FLOW_NOT_FOUND)
	}

	return s.flowsCrud().viewOf(result), nil
}

/**
* QueryFlows: Una página de los flujos del tenant y los públicos
* @param scope Scope, query Query
* @return et.List, error
**/
func (s *Store) QueryFlows(scope Scope, query Query) (et.List, error) {
	query, err := s.queryOf(query)
	if err != nil {
		return et.List{}, err
	}

	return s.flowsCrud().query(owned(query, scope.TenantId))
}

/**
* queryOf: Una consulta de flujos preparada por el proyecto (Hooks.Query)
* @param query Query
* @return Query, error
**/
func (s *Store) queryOf(query Query) (Query, error) {
	if s.hooks.Query == nil {
		return query, nil
	}

	return s.hooks.Query(query)
}

/**
* DefaultFlows: Los flujos por defecto que ve el tenant: los suyos y los públicos
* @param scope Scope, query Query
* @return et.List, error
**/
func (s *Store) DefaultFlows(scope Scope, query Query) (et.List, error) {
	query, err := s.queryOf(query)
	if err != nil {
		return et.List{}, err
	}

	query = owned(query, scope.TenantId)
	query.Wheres = append(query.Wheres, et.Json{"and": et.Json{"is_default": et.Json{"eq": true}}})
	return s.flowsCrud().query(query)
}

/**
* DeleteFlow: Borra un flujo
* @param scope Scope, id string
* @return et.Item, error
**/
func (s *Store) DeleteFlow(scope Scope, id string) (et.Item, error) {
	current, err := s.flowsCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	if err := guard(scope, current.Result); err != nil {
		return et.Item{}, err
	}

	result, err := s.flowsCrud().remove(id)
	if err != nil {
		return et.Item{}, err
	}

	s.changed(current.Result)
	return result, nil
}

/**
* ImportFlow: Crea el flujo con ese id si no existe, o lo actualiza si existe
* @param scope Scope, id string, data et.Json
* @return et.Item, error
**/
func (s *Store) ImportFlow(scope Scope, id string, data et.Json) (et.Item, error) {
	exists, err := s.flowsCrud().exists(id)
	if err != nil {
		return et.Item{}, err
	}

	if exists {
		return s.UpdateFlow(scope, id, data)
	}

	data[jsql.ID] = id
	return s.NewFlow(scope, data)
}

/**
* PublishFlow: Publica (true) o retira (false) un flujo: uno público lo ejecutan todos los tenants
* @param scope Scope, id string, public bool
* @return et.Item, error
**/
func (s *Store) PublishFlow(scope Scope, id string, public bool) (et.Item, error) {
	current, err := s.flowsCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	if err := guard(scope, current.Result); err != nil {
		return et.Item{}, err
	}

	return s.flowsCrud().update(id, et.Json{"public": public}, nil)
}

/**
* FlowsDefinition: La definición del modelo de flujos
* @return et.Item
**/
func (s *Store) FlowsDefinition() et.Item {
	return et.Item{Ok: true, Result: s.flows.ToJson()}
}

/**
* SeedFlows: Inserta los flujos que faltan (por id); los que ya existen no se tocan
* @param rows []et.Json
* @return error
**/
func (s *Store) SeedFlows(rows []et.Json) error {
	return s.seed(s.flows, SerieFlow, rows)
}

/**
* seed: Inserta las filas que faltan de un modelo, con su code de la serie si no lo traen
* @param model *jsql.Model, serie string, rows []et.Json
* @return error
**/
func (s *Store) seed(model *jsql.Model, serie string, rows []et.Json) error {
	for _, row := range rows {
		id := row.Str(jsql.ID)
		exists, err := model.
			Where(jsql.Eq(jsql.ID, id)).
			Exists()
		if err != nil {
			return err
		}
		if id == "" || exists {
			continue
		}

		data := row.Clone()
		now := timezone.Now()
		_, err = model.
			Insert(data).
			BeforeInsert(func(tx *jsql.Tx, old, new et.Json) error {
				if new.Str(jsql.CODE) == "" {
					code, err := s.host.Code(serie)
					if err != nil {
						return err
					}
					new[jsql.CODE] = code
				}
				new[jsql.CREATED_AT] = now
				new[jsql.UPDATED_AT] = now
				return nil
			}).
			Exec()
		if err != nil {
			return err
		}
	}

	return nil
}
