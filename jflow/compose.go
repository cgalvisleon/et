package jflow

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jwf"
	"github.com/google/uuid"
)

// Armado de un flujo o de un paso desde su forma compacta (las herramientas compose_flow y compose_step de los agentes
// de IA): funciones puras, sin base ni red, que no guardan. Cada nodo es una copia del paso del catálogo, como
// nodeFromStep de FlowBuilder (webapp/src/common/builders/flowBuild/store/flowConfig.ts)

// AppRows: los recursos de una app por tipo de recurso de flujo (database, sender, template, bucket, constant, agent):
// sus filas con id, name y, las bases, kind (database:app en la base de los modelos de la app)
type AppRows map[string][]et.Json

// Las medidas del lienzo de las posiciones automáticas: una columna por profundidad desde los disparadores
const (
	columnWidth  = 300
	rowHeight    = 150
	canvasMargin = 60
)

// maxOutputs: las salidas de un switch:condition (las del lienzo de FlowBuilder)
const maxOutputs = 10

// defaultTimeAwait: la espera de un flujo nuevo en FlowBuilder (time.Duration en nanosegundos)
const defaultTimeAwait = 60_000_000_000

// Los tags cuyas salidas no salen del catálogo
const (
	ifTag     = "if:condition"
	switchTag = "switch:condition"
)

// nodeIdChars: lo que no cabe en un id de nodo (nodeIdFor)
var nodeIdChars = regexp.MustCompile(`[^A-Za-z0-9_]+`)

/**
* Names: Los nombres de los recursos por tipo (lo que revisa ValidateFlow); nil sin app
* @return Resources
**/
func (s AppRows) Names() Resources {
	if s == nil {
		return nil
	}

	result := Resources{}
	for kind, rows := range s {
		result[kind] = []string{}
		for _, row := range rows {
			result[kind] = append(result[kind], row.Str("name"))
			// Un flujo se nombra por su id o por su tag (el name de su fila)
			if kind == ResourceFlow {
				result[kind] = append(result[kind], row.Str("id"))
			}
		}
	}
	return result
}

/**
* NewestStep: El paso del catálogo de un tag en su versión más nueva (o, si ningún tag coincide, el de ese id); vacío si
* no está
* @param catalog []et.Json, tag string
* @return et.Json
**/
func NewestStep(catalog []et.Json, tag string) et.Json {
	result := et.Json{}
	for _, row := range catalog {
		if row.Str("tag") != tag {
			continue
		}
		if len(result) == 0 || compareVersion(row.Str("version"), result.Str("version")) > 0 {
			result = row
		}
	}
	if len(result) > 0 {
		return result
	}

	for _, row := range catalog {
		if row.Str("id") == tag {
			return row
		}
	}
	return result
}

/**
* nodeOutputs: Las salidas de un nodo: if:condition siempre 2; switch:condition las dadas o, sin ellas, las que cubren
* sus casos y su default; el resto, las del catálogo (al menos una)
* @param step, data, params et.Json
* @return int
**/
func nodeOutputs(step, data, params et.Json) int {
	tag := step.Str("tag")
	switch tag {
	case ifTag:
		return 2
	case switchTag:
		outputs := data.Int("outputs")
		if outputs == 0 {
			outputs = switchOutputs(params) + 1
		}
		return min(max(outputs, 1), maxOutputs)
	}

	outputs := step.Json("config").ValInt(1, "outputs")
	return min(max(outputs, 1), maxOutputs)
}

/**
* ComposeNode: Un nodo de flujo desde un paso del catálogo, como nodeFromStep de FlowBuilder: params del paso con los de
* data encima
* @param step, data et.Json
* @return et.Json
**/
func ComposeNode(step, data et.Json) et.Json {
	step = step.DeepClone()
	stepConfig := step.Json("config")
	kind := step.Str("kind")
	params := stepConfig.Json("params")
	given, _ := jsonOf(data["params"])
	maps.Copy(params, given)

	inputs := 1
	if kind == KindTrigger {
		inputs = 0
	}
	inputs = stepConfig.ValInt(inputs, "inputs")
	title := cmp.Or(data.TrimString("title"), step.Str("name"), step.Str("tag"))
	description := cmp.Or(data.TrimString("description"), step.Str("description"))
	stop := stepConfig.Bool("stop")
	stop = data.ValBool(stop, "stop")
	outputs := nodeOutputs(step, data, params)

	config := et.Json{"position": et.Json{"x": 0, "y": 0}}
	if icon := stepConfig.Str("icon"); icon != "" {
		config["icon"] = icon
	}
	for _, key := range []string{"attributes", "multilanguage"} {
		if value, has := stepConfig[key]; has && value != nil {
			config[key] = value
		}
	}

	return et.Json{
		"id":          step.Str("id"),
		"tag":         step.Str("tag"),
		"kind":        cmp.Or(kind, KindAction),
		"version":     step.Str("version"),
		"title":       title,
		"description": description,
		"definition":  scriptList(stepConfig["definition"]),
		"on_publish":  scriptList(stepConfig["on_publish"]),
		"params":      params,
		"inputs":      inputs,
		"outputs":     outputs,
		"stop":        stop,
		"config":      config,
	}
}

/**
* scriptList: Los scripts de una definition como lista (scriptsOf), sin los vacíos de antes
* @param value any
* @return []any
**/
func scriptList(value any) []any {
	result := []any{}
	for _, script := range scriptsOf(value) {
		result = append(result, script)
	}
	return result
}

/**
* nodeIdFor: Un id de nodo libre desde el tag del paso (manual_trigger, manual_trigger_2…), como nodeIdFor de
* FlowBuilder
* @param tag string, used et.Json
* @return string
**/
func nodeIdFor(tag string, used et.Json) string {
	base := nodeIdChars.ReplaceAllString(tag, "_")
	base = cmp.Or(strings.Trim(base, "_"), "step")
	id := base
	for n := 2; used[id] != nil; n++ {
		id = fmt.Sprintf("%s_%d", base, n)
	}
	return id
}

/**
* composeNodes: Los nodos de la forma compacta, cada uno copia de su paso del catálogo, y sus ids en orden; un tag
* desconocido queda como nodo vacío
* @param result *review, list []et.Json, catalog []et.Json
* @return et.Json, []string
**/
func composeNodes(result *review, list []et.Json, catalog []et.Json) (et.Json, []string) {
	nodes := et.Json{}
	order := []string{}
	for _, data := range list {
		tag := data.LowerString("tag")
		id := data.TrimString("id")
		if id == "" {
			id = nodeIdFor(tag, nodes)
		}
		if nodes[id] != nil {
			result.fail(id, fmt.Sprintf(MSG_COMPOSE_NODE_TWICE, id))
			continue
		}

		step := NewestStep(catalog, tag)
		if len(step) == 0 {
			step = et.Json{"tag": tag}
		}
		nodes[id] = ComposeNode(step, data)
		order = append(order, id)
	}
	return nodes, order
}

/**
* linkOf: Un enlace de la forma compacta, [desde, hasta, salida?] (la salida un número o "error") o {from, to, output,
* port}: el origen, el destino, el puerto (output o error) y el índice de la salida; ok si se lee
* @param value any
* @return string, string, string, int, bool
**/
func linkOf(value any) (string, string, string, int, bool) {
	if object, ok := jsonOf(value); ok {
		port := object.ValStr("output", "port")
		if object.Str("output") == "error" {
			port = "error"
		}
		return object.TrimString("from"), object.TrimString("to"), port, object.Int("output"), true
	}

	list, ok := value.([]any)
	if !ok || len(list) < 2 || len(list) > 3 {
		return "", "", "", 0, false
	}

	link := et.Json{"from": list[0], "to": list[1]}
	if len(list) == 3 {
		link["output"] = list[2]
	}
	return linkOf(link)
}

/**
* composeConnections: Las conexiones de los enlaces, con id estable: uuid5 (espacio URL) de tag/desde/salida/hasta, el
* mismo de los flujos de flow.base.json (con error en vez del índice en una conexión de error)
* @param result *review, tag string, links []any, nodes et.Json
* @return []any
**/
func composeConnections(result *review, tag string, links []any, nodes et.Json) []any {
	connections := []any{}
	for i, value := range links {
		from, to, port, index, ok := linkOf(value)
		if !ok {
			result.fail("", fmt.Sprintf(MSG_COMPOSE_LINK, i))
			continue
		}

		missing := false
		for _, id := range []string{from, to} {
			if nodes[id] == nil {
				result.fail("", fmt.Sprintf(MSG_COMPOSE_LINK_NODE, i, id))
				missing = true
			}
		}
		if missing {
			continue
		}

		output := fmt.Sprintf("%d", index)
		if port == "error" {
			index = 0
			output = port
		}
		name := strings.Join([]string{tag, from, output, to}, "/")
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(name)).String()
		connections = append(connections, et.Json{
			"id":     id,
			"kind":   port,
			"source": et.Json{"steper_id": from, "port": port, "index": index},
			"target": et.Json{"steper_id": to, "port": "input", "index": 0},
		})
	}
	return connections
}

/**
* composeTriggers: Los disparadores {tag, start_id}: los nodos dados en triggers o, sin ellos, cada nodo de kind trigger
* en el orden de nodes
* @param data, nodes et.Json, order []string
* @return []any
**/
func composeTriggers(data, nodes et.Json, order []string) []any {
	ids := data.ArrayStr("triggers")
	if len(ids) == 0 {
		for _, id := range order {
			if nodes.Json(id).Str("kind") == KindTrigger {
				ids = append(ids, id)
			}
		}
	}

	triggers := []any{}
	for _, id := range ids {
		tag := nodes.Json(id).Str("tag")
		triggers = append(triggers, et.Json{"tag": tag, "start_id": id})
	}
	return triggers
}

/**
* placeNodes: Las posiciones del lienzo: una columna por profundidad desde los disparadores (por salidas y errores) y,
* en cada columna, una fila por nodo en el orden en que se alcanza; lo que no se alcanza va en la última columna
* @param nodes et.Json, order []string, triggers, connections []any
**/
func placeNodes(nodes et.Json, order []string, triggers, connections []any) {
	depth := map[string]int{}
	pending := []string{}
	for _, item := range triggers {
		trigger, _ := jsonOf(item)
		id := trigger.Str("start_id")
		if _, seen := depth[id]; !seen && nodes[id] != nil {
			depth[id] = 0
			pending = append(pending, id)
		}
	}

	reached := []string{}
	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		reached = append(reached, id)
		for _, item := range connections {
			connection, _ := jsonOf(item)
			target := connection.Json("target").Str("steper_id")
			_, seen := depth[target]
			if connection.Json("source").Str("steper_id") != id || seen {
				continue
			}
			depth[target] = depth[id] + 1
			pending = append(pending, target)
		}
	}

	last := 0
	for _, value := range depth {
		last = max(last, value+1)
	}
	for _, id := range order {
		if _, seen := depth[id]; !seen {
			depth[id] = last
			reached = append(reached, id)
		}
	}

	rows := map[int]int{}
	for _, id := range reached {
		column := depth[id]
		x := canvasMargin + column*columnWidth
		y := canvasMargin + rows[column]*rowHeight
		rows[column]++
		nodes.Json(id).Json("config")["position"] = et.Json{"x": x, "y": y}
	}
}

/**
* composeResources: Los recursos {type, name} resueltos por nombre contra la app, con la forma de FlowBuilder {type, id,
* <type>_id, name}; la base de los modelos de la app queda como database:app (con app_id)
* @param result *review, list []et.Json, app AppRows
* @return []any
**/
func composeResources(result *review, list []et.Json, app AppRows) []any {
	resources := []any{}
	for _, data := range list {
		kind := data.LowerString("type")
		name := data.TrimString("name")
		if app == nil {
			result.fail("", fmt.Sprintf(MSG_COMPOSE_NO_APP, kind, name))
			continue
		}

		rows := app[kind]
		if kind == ResourceAppDatabase {
			rows = app[resourceDatabase]
		}
		found := et.Json{}
		for _, row := range rows {
			if row.Str("name") == name {
				found = row
				break
			}
		}
		if len(found) == 0 {
			result.fail("", fmt.Sprintf(MSG_COMPOSE_RESOURCE, kind, name))
			continue
		}

		key := kind + "_id"
		if strings.HasPrefix(kind, resourceDatabase) {
			kind = resourceDatabase
			key = "database_id"
			if found.Str("kind") == ResourceAppDatabase {
				kind = ResourceAppDatabase
				key = APP_ID
			}
		}
		id := found.Str("id")
		resources = append(resources, et.Json{"type": kind, "id": id, key: id, "name": found.Str("name")})
	}
	return resources
}

/**
* merged: Los errores y avisos de la revisión con los de otra ({ok, errors, warnings})
* @param validation et.Json
* @return et.Json
**/
func (s *review) merged(validation et.Json) et.Json {
	s.errors = append(s.errors, validation.ArrayJson("errors")...)
	s.warnings = append(s.warnings, validation.ArrayJson("warnings")...)
	return s.result()
}

/**
* ComposeFlow: Un flujo completo, como lo guarda FlowBuilder, desde su forma compacta, con su revisión; no guarda
* @param data et.Json, catalog []et.Json, app AppRows
* @return et.Json
**/
func ComposeFlow(data et.Json, catalog []et.Json, app AppRows) et.Json {
	result := &review{}
	tag := data.LowerString("tag")
	nodes, order := composeNodes(result, data.ArrayJson("nodes"), catalog)
	links, _ := data["links"].([]any)
	connections := composeConnections(result, tag, links, nodes)
	triggers := composeTriggers(data, nodes, order)
	placeNodes(nodes, order, triggers, connections)
	resources := composeResources(result, data.ArrayJson("resources"), app)

	config := et.Json{
		"steps":          nodes,
		"connections":    connections,
		"triggers":       triggers,
		"total_attempts": 0,
		"time_attempts":  0,
		"time_await":     defaultTimeAwait,
		"save_instances": true,
		"variables":      et.Json{},
		"resources":      resources,
	}
	flow := et.Json{
		"tag":         tag,
		"name":        data.TrimString("name"),
		"version":     cmp.Or(data.TrimString("version"), "1.0.0"),
		"description": data.TrimString("description"),
		"config":      config,
	}
	if appId := data.TrimString(APP_ID); appId != "" {
		flow[APP_ID] = appId
	}

	names := app.Names()
	validation := ValidateFlow(flow, catalog, names)
	return et.Json{"flow": flow, "validation": result.merged(validation)}
}

/**
* composeScripts: Los scripts de un paso: code (un texto) es uno con el nombre del paso; definition, una lista de {name,
* code, description?} o un texto. Cada uno con la forma de jwf.Script
* @param data et.Json, name string
* @return []any
**/
func composeScripts(data et.Json, name string) []any {
	definition := data["definition"]
	if code := data.Str("code"); code != "" {
		definition = code
	}

	result := []any{}
	for _, script := range scriptsOf(definition) {
		result = append(result, et.Json{
			"code":        script.Str("code"),
			"language":    jwf.LANGUAGE_JAVASCRIPT,
			"name":        cmp.Or(script.TrimString("name"), name),
			"description": script.Str("description"),
			"version":     1,
		})
	}
	return result
}

/**
* ComposeStep: Un paso del catálogo completo desde su forma compacta, con su revisión; params toma el default de cada
* atributo; no guarda
* @param data et.Json
* @return et.Json
**/
func ComposeStep(data et.Json) et.Json {
	name := data.TrimString("name")
	attributes := []any{}
	params := et.Json{}
	for _, attribute := range data.ArrayJson("attributes") {
		attributeName := attribute.TrimString("name")
		if _, has := attribute["titleKey"]; !has && attributeName != "" {
			attribute["titleKey"] = "params." + attributeName
		}
		attributes = append(attributes, attribute)
		params[attributeName] = attribute["default"]
	}
	given, _ := jsonOf(data["params"])
	maps.Copy(params, given)

	multilanguage, ok := jsonOf(data["multilanguage"])
	if !ok {
		multilanguage = et.Json{"en": et.Json{"params": et.Json{}}, "es": et.Json{"params": et.Json{}}}
	}

	config := et.Json{
		"icon":          data.TrimString("icon"),
		"attributes":    attributes,
		"params":        params,
		"definition":    composeScripts(data, name),
		"multilanguage": multilanguage,
		"on_publish":    []any{},
	}
	for _, key := range []string{"inputs", "outputs"} {
		if _, has := data[key]; has {
			config[key] = data.Int(key)
		}
	}

	tag := data.LowerString("tag")
	step := et.Json{
		"id":          tag,
		"tag":         tag,
		"name":        name,
		"kind":        data.LowerString("kind"),
		"version":     cmp.Or(data.TrimString("version"), "1.0.0"),
		"description": data.TrimString("description"),
		"config":      config,
	}
	return et.Json{"step": step, "validation": ValidateStep(step)}
}
