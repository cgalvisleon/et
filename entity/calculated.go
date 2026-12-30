package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/logs"
)

// Los atributos calculados: se leen con el registro y no se guardan ni se escriben. Un rollup agrega los registros de otro
// modelo que apuntan a este; una tag toma su valor de un consumo REST y solo se calcula al pedir un registro (Get); un
// template arma un texto con otros campos del registro ("Nombre: {{nombre}}"), como una columna TEMPLATE de jsql. Uno que
// falla queda nulo y se dice en _errors: la lectura no falla

// Los tipos de un calculado y la clave donde van los que fallaron
const (
	CalcRollup   = "rollup"
	CalcTag      = "tag"
	CalcTemplate = "template"

	fieldErrors   = "_errors"
	maxCalculated = 20
)

// Aggregates: las operaciones de un rollup
var Aggregates = []string{"count", "sum", "avg", "min", "max"}

/**
* calculated: Un atributo calculado de la entidad
**/
type calculated struct {
	name, kind       string
	model, field     string // rollup: el otro modelo y su campo que apunta a key
	key, agg, column string
	where            []*et.Condition
	tag              jsql.TagConfig
	template         string
}

/**
* calculatedOf: Un calculado de una definición ya validada
* @param row et.Json
* @return calculated, error
**/
func calculatedOf(row et.Json) (calculated, error) {
	result := calculated{
		name: row.Str("name"), kind: row.Str("type"), model: row.Str("model"), field: row.Str("field"),
		key: row.Str("key"), agg: row.Str("agg"), column: row.Str("of"), template: row.Str("template"),
	}
	if result.key == "" {
		result.key = fieldId
	}
	if result.agg == "count" {
		result.column = result.field
	}
	if result.kind == CalcTag {
		return result, tagOf(row["tag"], &result.tag)
	}
	where, _ := objects(row["where"])
	var err error
	result.where, err = et.ToConditions(where)

	return result, err
}

/**
* tagOf: La configuración de una tag escrita como objeto
* @param value any, config *jsql.TagConfig
* @return error
**/
func tagOf(value any, config *jsql.TagConfig) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, config); err != nil {
		return err
	}
	config.Test = nil

	return nil
}

/**
* tagModel: Un modelo en memoria con los campos que una tag puede usar, para que jsql la revise y la consuma
* @param fields []string
* @return *jsql.Model
**/
func tagModel(fields []string) *jsql.Model {
	result := &jsql.Model{Name: "entity", IsStrict: true}
	for _, name := range fields {
		result.Columns = append(result.Columns, &jsql.Column{Name: name, TypeColumn: jsql.COLUMN, TypeData: et.ANY})
	}

	return result
}

/**
* RelatedModels: Los modelos (esquema.nombre) que leen los rollups de una definición, para dárselos a Validate en
* Model.Related
* @param definition et.Json
* @return []string
**/
func RelatedModels(definition et.Json) []string {
	result := []string{}
	rows, _ := objects(definition["calculated"])
	for _, row := range rows {
		if name := row.Str("model"); row.Str("type") == CalcRollup && name != "" && !slices.Contains(result, name) {
			result = append(result, name)
		}
	}

	return result
}

/**
* calculated: Revisa los calculados {name, label?, type rollup|tag|template, model, field, key?, agg, of?, where? | tag | template}
* @param value any
* @return []string: sus nombres
**/
func (v *validator) calculated(value any) []string {
	result := []string{}
	list := v.named("calculated", value)
	if len(list) > maxCalculated {
		v.fail(MSG_CALC_TOO_MANY, maxCalculated)
	}
	for _, item := range list {
		name := item.Str("name")
		if v.fields[name] || slices.Contains(reserved, name) {
			v.fail(MSG_CALC_NAME, name)
			continue
		}
		result = append(result, name)
		switch kind := item.Str("type"); kind {
		case CalcRollup:
			v.rollup(name, item)
		case CalcTag:
			config := jsql.TagConfig{}
			if tag, ok := object(item["tag"]); !ok || len(tag) == 0 {
				v.fail(MSG_MUST_BE_OBJECT, name+".tag")
			} else if err := tagOf(tag, &config); err != nil {
				v.fail("%s: %s", name, err.Error())
			} else if _, err := tagModel(v.open()).DefineTag(name, config); err != nil {
				v.fail("%s", err.Error())
			}
		case CalcTemplate:
			// Sin los ocultos: su texto los mostraría
			if template := item.Str("template"); strings.TrimSpace(template) == "" {
				v.fail(MSG_CALC_TEMPLATE, name)
			} else if _, err := tagModel(v.open()).DefineTemplate(name, template); err != nil {
				v.fail("%s", err.Error())
			}
		default:
			v.fail(MSG_CALC_TYPE, name, kind)
		}
	}

	return result
}

/**
* open: Los campos que no son ocultos del modelo, en orden
* @return []string
**/
func (v *validator) open() []string {
	result := []string{}
	for name := range v.fields {
		if !slices.Contains(v.model.Hiddens, name) {
			result = append(result, name)
		}
	}
	slices.Sort(result)

	return result
}

/**
* rollup: Revisa un rollup; los campos del otro modelo solo si viene en Model.Related
* @param name string, item et.Json
**/
func (v *validator) rollup(name string, item et.Json) {
	agg, model := item.Str("agg"), item.Str("model")
	if !slices.Contains(Aggregates, agg) {
		v.fail(MSG_CALC_AGG, name, agg, strings.Join(Aggregates, ", "))
	}
	if schema, table, ok := strings.Cut(model, "."); !ok || schema == "" || table == "" {
		v.fail(MSG_CALC_MODEL, name, model)
	}
	if key := item.Str("key"); key != "" && key != fieldId {
		v.field(name, key)
		if slices.Contains(v.model.Hiddens, key) {
			v.fail(MSG_FIELD_HIDDEN, name, key)
		}
	}

	related, known := v.model.Related[model]
	used := []string{item.Str("field")}
	if agg != "count" {
		used = append(used, item.Str("of"))
	}
	check := &validator{Report: v.Report, fields: map[string]bool{}}
	where, ok := objects(item["where"])
	if !ok {
		v.fail(MSG_WHERE_INVALID, name)
	}
	for _, cond := range where {
		if parsed, err := et.ToConditions([]et.Json{cond}); err == nil && len(parsed) == 1 {
			field := parsed[0].Field.String()
			used, check.fields[field] = append(used, field), true
			// Otro campo como valor podría ser uno oculto
			if _, isField := parsed[0].Value.Value.(et.Field); isField {
				v.fail(MSG_CALC_WHERE_FIELD, name)
			}
		}
		check.where(name, cond)
	}
	for _, field := range used {
		_, exists := related.Columns[field]
		switch {
		case !fieldRe.MatchString(field):
			v.fail(MSG_CALC_FIELD, name, field)
		case known && !exists:
			v.fail(MSG_CALC_FIELD_UNKNOWN, name, model, field)
		case known && slices.Contains(related.Hiddens, field):
			v.fail(MSG_FIELD_HIDDEN, name, field)
		}
	}
	if kind := related.Columns[item.Str("of")]; (agg == "sum" || agg == "avg") && kind != "" && kind != "int" && kind != "float" && kind != "any" {
		v.fail(MSG_CALC_NUMBER, name, agg, item.Str("of"), kind)
	}
}

/**
* shown: Los calculados que se devuelven: los de la vista o, sin vista, todos
* @param view []string
**/
func (e *Entity) shown(view []string) {
	if len(view) > 0 {
		e.calculated = slices.DeleteFunc(e.calculated, func(item calculated) bool { return !slices.Contains(view, item.name) })
	}
}

/**
* isCalculated: Si un campo es un calculado de la entidad, o sus errores
* @param name string
* @return bool
**/
func (e *Entity) isCalculated(name string) bool {
	return name == fieldErrors || slices.Contains(e.calcNames, name)
}

/**
* failed: Deja nulo un calculado que falló: el motivo va al log y en _errors un mensaje sin detalles
* @param view et.Json, name string, err error
**/
func (r *Records) failed(view et.Json, name string, err error) {
	logs.Alertf("entity %s, %s: %s", r.entity.Name, name, err.Error())
	errs, ok := view[fieldErrors].(et.Json)
	if !ok {
		errs = et.Json{}
		view[fieldErrors] = errs
	}
	view[name], errs[name] = nil, MSG_CALC_FAILED
}

/**
* rollups: Pone en unos registros sus rollups, con una consulta por rollup
* @param rows, views []et.Json: las filas y lo que se devuelve de cada una
**/
func (r *Records) rollups(rows, views []et.Json) {
	if len(rows) == 0 {
		return
	}
	for _, item := range r.entity.calculated {
		if item.kind != CalcRollup {
			continue
		}
		values, err := r.aggregate(item, rows)
		for i, row := range rows {
			if err != nil {
				r.failed(views[i], item.name, err)
				continue
			}
			value, ok := values[fmt.Sprint(row[item.key])]
			if !ok && (item.agg == "count" || item.agg == "sum") {
				value = 0
			}
			views[i][item.name] = value
		}
	}
}

/**
* aggregate: El agregado de un rollup por cada valor de su llave en las filas
* @param item calculated, rows []et.Json
* @return map[string]any, error
**/
func (r *Records) aggregate(item calculated, rows []et.Json) (map[string]any, error) {
	if r.opts.Table == nil {
		return nil, errors.New(MSG_CALC_NO_TABLE)
	}
	table, err := r.opts.Table(item.model)
	if err != nil {
		return nil, err
	}
	used := []string{item.field, item.column}
	for _, cond := range item.where {
		used = append(used, cond.Field.String())
	}
	for _, name := range used {
		if slices.Contains(table.Hiddens, name) {
			return nil, fmt.Errorf(MSG_FIELD_HIDDEN, item.name, name)
		}
	}

	keys, seen := []any{}, map[string]bool{}
	for _, row := range rows {
		if key := row[item.key]; !blank(key) && !seen[fmt.Sprint(key)] {
			seen[fmt.Sprint(key)] = true
			keys = append(keys, key)
		}
	}
	result := map[string]any{}
	if len(keys) == 0 {
		return result, nil
	}

	// Cada grupo de un or lleva las llaves: un or no puede traer registros de otras
	groups := [][]*et.Condition{}
	for _, group := range orGroups(item.where) {
		groups = append(groups, append([]*et.Condition{jsql.In(item.field, keys)}, group...))
	}
	query := jsql.NewQuery(table)
	addGroups(query, groups)
	items, err := query.Select(item.field, item.agg+"("+item.column+"):calculated").GroupBy(item.field).All()
	if err != nil {
		return nil, err
	}
	for _, row := range items.Result {
		result[fmt.Sprint(row[item.field])] = row["calculated"]
	}

	return result, nil
}

/**
* texts: Pone en unos registros el texto de sus templates
* @param rows, views []et.Json: las filas y lo que se devuelve de cada una
**/
func (r *Records) texts(rows, views []et.Json) {
	for _, item := range r.entity.calculated {
		if item.kind != CalcTemplate {
			continue
		}
		for i, row := range rows {
			text, err := jsql.RenderTemplate(item.template, row)
			if err != nil {
				r.failed(views[i], item.name, err)
				continue
			}
			views[i][item.name] = text
		}
	}
}

/**
* tags: Pone en un registro el valor de sus tags, consumidas a la vez
* @param row, view et.Json
**/
func (r *Records) tags(row, view et.Json) {
	values, fields := et.Json{}, []string{}
	for name, value := range row {
		if !slices.Contains(r.entity.model.Hiddens, name) && !slices.Contains(r.table.Hiddens, name) {
			values[name] = value
		}
	}
	for name := range r.entity.model.Columns {
		fields = append(fields, name)
	}
	for _, item := range r.entity.attributes {
		fields = append(fields, item.name)
	}

	var wait sync.WaitGroup
	var lock sync.Mutex
	for _, item := range r.entity.calculated {
		if item.kind != CalcTag {
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			result, err := tagModel(fields).TestTagConfig(item.tag, values, r.opts.Auth)
			if err == nil && !result.Bool("ok") {
				err = errors.New(result.Str("error"))
			}
			lock.Lock()
			defer lock.Unlock()
			if err != nil {
				r.failed(view, item.name, err)
				view[item.name] = item.tag.Default
				return
			}
			view[item.name] = result["value"]
		}()
	}
	wait.Wait()
}

/**
* orGroups: Unas condiciones como grupos unidos por or
* @param conditions []*et.Condition
* @return [][]*et.Condition: al menos uno, vacío si no hay condiciones
**/
func orGroups(conditions []*et.Condition) [][]*et.Condition {
	result := [][]*et.Condition{{}}
	for i, item := range conditions {
		if i > 0 && item.Connector == et.OR {
			result = append(result, []*et.Condition{})
		}
		result[len(result)-1] = append(result[len(result)-1], item)
	}

	return result
}

/**
* addGroups: Agrega a una consulta unos grupos de condiciones unidos por or; las de cada grupo, por and
* @param query *jsql.Query, groups [][]*et.Condition
**/
func addGroups(query *jsql.Query, groups [][]*et.Condition) {
	for i, group := range groups {
		for j, item := range group {
			next := *item
			switch {
			case i == 0 && j == 0:
				next.Connector = et.NaC
			case j == 0:
				next.Connector = et.OR
			default:
				next.Connector = et.AND
			}
			query.AddCondition(&next)
		}
	}
}
