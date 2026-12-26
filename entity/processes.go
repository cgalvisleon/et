package entity

import (
	"fmt"
	"slices"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

// Los procesos: lo que un plugin sabe hacer con un registro. La entidad dice cuál, quién lo usa, desde qué estados y con qué
// parámetros; abrirlo es de la interfaz

/**
* process: Un proceso de la entidad
**/
type process struct {
	name, label, plugin string
	from, roles         []string
	params              et.Json
}

/**
* processes: Revisa los procesos {name, label?, plugin, enabled?, roles?, from?, params?}; el {{campo}} de un parámetro es
* un campo del registro
* @param value any
**/
func (v *validator) processes(value any) {
	for _, item := range v.named("processes", value) {
		name := item.Str("name")
		if plugin, ok := item["plugin"].(string); !ok || plugin == "" {
			v.fail(MSG_PROCESS_PLUGIN, name)
		}
		v.flag(name, item, "enabled")
		if _, ok := names(item["roles"]); !ok {
			v.fail(MSG_MUST_BE_NAMES, name+".roles")
		}
		from, ok := names(item["from"])
		if !ok {
			v.fail(MSG_MUST_BE_NAMES, name+".from")
		}
		for _, state := range from {
			if !slices.Contains(v.states, state) {
				v.fail(MSG_STATE_UNKNOWN, name, state)
			}
		}
		params, ok := object(item["params"])
		if !ok {
			v.fail(MSG_MUST_BE_OBJECT, name+".params")
		}
		for _, field := range variablesOf(params) {
			if v.field(name, field); slices.Contains(v.model.Hiddens, field) {
				v.fail(MSG_FIELD_HIDDEN, name, field)
			}
		}
	}
}

/**
* processOf: Un proceso de una definición ya validada
* @param row et.Json
* @return process
**/
func processOf(row et.Json) process {
	result := process{name: row.Str("name"), label: row.Str("label"), plugin: row.Str("plugin")}
	if result.label == "" {
		result.label = result.name
	}
	result.from, _ = names(row["from"])
	result.roles, _ = names(row["roles"])
	result.params, _ = object(row["params"])

	return result
}

/**
* Processes: Los procesos que un rol puede hacer sobre un registro en el estado en que está
* @param id, roleId string
* @return []et.Json: {name, label, plugin, params}, error
**/
func (r *Records) Processes(id, roleId string) ([]et.Json, error) {
	row, err := r.row(nil, id)
	if err != nil {
		return nil, err
	}
	// Solo lo que se devuelve del registro: un parámetro no puede mostrar lo demás
	view, result := r.entity.View(row), []et.Json{}
	for _, name := range r.entity.readable {
		if _, ok := view[name]; !ok {
			view[name] = nil
		}
	}
	for _, item := range r.entity.processes {
		if len(item.roles) > 0 && !slices.Contains(item.roles, roleId) {
			continue
		}
		if len(item.from) > 0 && !slices.Contains(item.from, fmt.Sprint(row[r.entity.stateField])) {
			continue
		}
		result = append(result, et.Json{
			"name": item.name, "label": item.label, "plugin": item.plugin, "params": jsql.Bind(item.params, view),
		})
	}

	return result, nil
}
