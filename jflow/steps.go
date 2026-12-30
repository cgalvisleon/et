package jflow

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/reg"
	"github.com/cgalvisleon/et/timezone"
)

/**
* stepsCrud: Los métodos comunes sobre el catálogo de pasos (un paso puede ser de sistema: visible y no editable)
* @return entity
**/
func (s *Store) stepsCrud() entity {
	return entity{
		model:       func() *jsql.Model { return s.steps },
		notFound:    &MSG_STEP_NOT_FOUND,
		notEditable: &MSG_STEP_NOT_EDITABLE,
		deleted:     &MSG_STEP_DELETED_SUCCESSFULLY,
		statuses:    []string{jsql.OF_SYSTEM},
		module:      true,
	}
}

/**
* stepTaken: Si otro paso ya tiene el kind, el tag y la versión
* @param new, old et.Json, id string
* @return error
**/
func (s *Store) stepTaken(new, old et.Json, id string) error {
	query := s.steps.
		Where(jsql.Eq(jsql.KIND, keyOf(new, old, jsql.KIND))).
		And(jsql.Eq("tag", keyOf(new, old, "tag"))).
		And(jsql.Eq("version", keyOf(new, old, "version")))
	if id != "" {
		query = query.And(jsql.Neg(jsql.ID, id))
	}

	exists, err := query.Exists()
	if err != nil {
		return err
	}

	if exists {
		return errors.New(MSG_STEP_TAKEN)
	}

	return nil
}

/**
* stepKind: El tipo de un paso, que debe ser uno de los de jwf
* @param data et.Json
* @return string, error
**/
func stepKind(data et.Json) (string, error) {
	kind := data.TrimString(jsql.KIND)
	if kind == "" {
		return "", errors.New(MSG_KIND_REQUIRED)
	}

	if !slices.Contains(stepKinds, kind) {
		return "", fmt.Errorf(MSG_CHECK_STEP_KIND, kind)
	}

	return kind, nil
}

/**
* NewStep: Crea un paso del catálogo del tenant y la app de quien pide
* @param scope Scope, data et.Json
* @return et.Item, error
**/
func (s *Store) NewStep(scope Scope, data et.Json) (et.Item, error) {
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

	kind, err := stepKind(data)
	if err != nil {
		return et.Item{}, err
	}

	name := nameOf(data)
	if name == "" {
		return et.Item{}, errors.New(MSG_NAME_REQUIRED)
	}

	config, err := configOf(data["config"])
	if err != nil {
		return et.Item{}, err
	}

	data[jsql.KIND] = kind
	data["name"] = name
	data["version"] = data.TrimString("version")
	data["config"] = config
	data[jsql.ID] = reg.GetUUID(data.TrimString(jsql.ID))
	now := timezone.Now()
	return s.steps.
		Insert(data).
		BeforeInsert(func(tx *jsql.Tx, old, new et.Json) error {
			if err := s.stepTaken(new, et.Json{}, ""); err != nil {
				return err
			}

			code, err := s.host.Code(SerieStep)
			if err != nil {
				return err
			}
			new[jsql.CODE] = code
			new["tag"] = cmp.Or(new.LowerString("tag"), strings.ToLower(code))
			new[jsql.CREATED_AT] = now
			new[jsql.UPDATED_AT] = now
			new[jsql.STATUS] = cmp.Or(new.Str(jsql.STATUS), jsql.ACTIVE)
			return nil
		}).
		One()
}

/**
* UpdateStep: Actualiza un paso (solo lo que viene); kind, tag y nombre no se vacían
* @param scope Scope, id string, data et.Json
* @return et.Item, error
**/
func (s *Store) UpdateStep(scope Scope, id string, data et.Json) (et.Item, error) {
	current, err := s.stepsCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	if err := guard(scope, current.Result); err != nil {
		return et.Item{}, err
	}

	if err := s.moduleOf(data); err != nil {
		return et.Item{}, err
	}

	if data[jsql.KIND] != nil {
		kind, err := stepKind(data)
		if err != nil {
			return et.Item{}, err
		}
		data[jsql.KIND] = kind
	}

	if data["name"] != nil {
		name := data.TrimString("name")
		if name == "" {
			return et.Item{}, errors.New(MSG_NAME_REQUIRED)
		}
		data["name"] = name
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

	if data["config"] != nil {
		config, err := configOf(data["config"])
		if err != nil {
			return et.Item{}, err
		}
		data["config"] = config
	}

	return s.stepsCrud().update(id, data, func(new et.Json) error {
		return s.stepTaken(new, et.Json{}, id)
	})
}

/**
* ImportStep: Crea el paso con ese id si no existe, o lo actualiza si existe
* @param scope Scope, id string, data et.Json
* @return et.Item, error
**/
func (s *Store) ImportStep(scope Scope, id string, data et.Json) (et.Item, error) {
	exists, err := s.stepsCrud().exists(id)
	if err != nil {
		return et.Item{}, err
	}

	if exists {
		return s.UpdateStep(scope, id, data)
	}

	data[jsql.ID] = id
	return s.NewStep(scope, data)
}

/**
* StatusStep: Cambia el estado de un paso (active, archived u of_system)
* @param scope Scope, id, status string
* @return et.Item, error
**/
func (s *Store) StatusStep(scope Scope, id, status string) (et.Item, error) {
	current, err := s.stepsCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	if err := guard(scope, current.Result); err != nil {
		return et.Item{}, err
	}

	return s.stepsCrud().status(id, status)
}

/**
* GetStep: Un paso del catálogo
* @param id string
* @return et.Item, error
**/
func (s *Store) GetStep(id string) (et.Item, error) {
	return s.stepsCrud().get(id)
}

/**
* QuerySteps: Una página de los pasos del tenant y los públicos
* @param scope Scope, query Query
* @return et.List, error
**/
func (s *Store) QuerySteps(scope Scope, query Query) (et.List, error) {
	return s.stepsCrud().query(owned(query, scope.TenantId))
}

/**
* DefaultSteps: Los pasos por defecto que ve el tenant: los suyos y los públicos
* @param scope Scope, query Query
* @return et.List, error
**/
func (s *Store) DefaultSteps(scope Scope, query Query) (et.List, error) {
	query = owned(query, scope.TenantId)
	query.Wheres = append(query.Wheres, et.Json{"and": et.Json{"is_default": et.Json{"eq": true}}})
	return s.stepsCrud().query(query)
}

/**
* DeleteStep: Borra un paso del catálogo
* @param scope Scope, id string
* @return et.Item, error
**/
func (s *Store) DeleteStep(scope Scope, id string) (et.Item, error) {
	current, err := s.stepsCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	if err := guard(scope, current.Result); err != nil {
		return et.Item{}, err
	}

	return s.stepsCrud().remove(id)
}

/**
* StepsDefinition: La definición del modelo de pasos
* @return et.Item
**/
func (s *Store) StepsDefinition() et.Item {
	return et.Item{Ok: true, Result: s.steps.ToJson()}
}

/**
* StepDefinition: Un paso del catálogo (su fila) y su definición de jwf con su identidad y params
* @param stepId string
* @return et.Json, et.Json, error
**/
func (s *Store) StepDefinition(stepId string) (et.Json, et.Json, error) {
	current, err := s.stepsCrud().row(stepId)
	if err != nil {
		return et.Json{}, et.Json{}, err
	}

	row := current.Result
	def := row.Json("config")
	def["StepId"] = stepId
	def["Kind"] = row.Str(jsql.KIND)
	def["Params"] = row.Json("params")
	def = WithScripts(et.Json{stepId: def}).Json(stepId)
	return row, def, nil
}

/**
* SeedSteps: Siembra el catálogo de pasos: crea los que faltan y actualiza uno existente si su versión es mayor
* @param entries []et.Json
* @return error
**/
func (s *Store) SeedSteps(entries []et.Json) error {
	system := Scope{TenantId: PublicTenantId}
	for _, entry := range entries {
		id := entry.TrimString(jsql.ID)
		if id == "" {
			continue
		}

		current, err := s.steps.
			Where(jsql.Eq(jsql.ID, id)).
			One()
		if err != nil {
			return err
		}

		if !current.Ok {
			if _, err := s.NewStep(Scope{TenantId: cmp.Or(entry.TrimString(jsql.TENANT_ID), PublicTenantId), ModuleId: entry.TrimString(MODULE_ID)}, entry.Clone()); err != nil {
				return err
			}
			continue
		}

		version := entry.TrimString("version")
		saved := current.Result.Str("version")
		if compareVersion(version, saved) <= 0 {
			continue
		}

		data := entry.Clone()
		delete(data, jsql.ID)
		delete(data, jsql.STATUS)
		if _, err := s.UpdateStep(system, id, data); err != nil {
			logs.Alertf("seed step %s %s → %s: %v", id, saved, version, err)
		}
	}

	return nil
}

/**
* Catalog: Los pasos activos del catálogo (y los de sistema), para revisar y componer flujos
* @return []et.Json, error
**/
func (s *Store) Catalog() ([]et.Json, error) {
	result, err := s.steps.
		Where(jsql.In(jsql.STATUS, []any{jsql.ACTIVE, jsql.OF_SYSTEM})).
		All()
	if err != nil {
		return nil, err
	}

	return result.Result, nil
}
