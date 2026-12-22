package jflow

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/dop251/goja"
)

// Revisión de un flujo o de un paso del catálogo sin ejecutarlo ni guardarlo (las herramientas validate_flow y
// validate_step de los agentes de IA): reglas puras, sin base ni red. El resultado es {ok, errors, warnings}, cada uno
// {node?, message}; ok es no tener errores

// Resources: los nombres de los recursos que puede usar un flujo, por tipo (database, sender, template, bucket,
// constant, agent)
type Resources map[string][]string

// Los tipos de recurso que revisa validate_flow (config.resources usa los mismos; database:app cuenta como database)
const (
	resourceDatabase = "database"
	resourceSender   = "sender"
	resourceTemplate = "template"
	resourceBucket   = "bucket"
	resourceConstant = "constant"
	resourceAgent    = "agent"
	// ResourceFlow: los flujos que un step:flow puede llamar (ids y tags de los activos con flow:dispacher:trigger que el
	// tenant ejecuta); sin la clave en Resources, no se comprueba
	ResourceFlow = "flow"
)

// Los tags de la llamada a otro flujo
const (
	TagFlowStep          = "flow"
	TagDispatcherTrigger = "flow:dispacher:trigger"
)

// stepKinds: los tipos de paso (el catálogo step_kind)
var stepKinds = []string{KindTrigger, KindAction, KindCondition, KindDelay, KindBucle, KindDatabase, KindData, KindError, KindIaAgent, KindInfra}

// conditionOperators: los operadores de una condición de et (un operador desconocido, et lo toma como eq sin avisar)
var conditionOperators = []string{"eq", "neg", "less", "less_eq", "more", "more_eq", "like", "in", "not_in", "is", "is_not", "null", "not_null", "between", "not_between"}

// componentResources: el tipo de recurso que nombra un atributo según su componente
var componentResources = map[string]string{
	"senders":   resourceSender,
	"templates": resourceTemplate,
	"buckets":   resourceBucket,
}

// Los patrones de la revisión: una variable bien formada (la de bind de et/jsql), cualquier {{…}}, un tag, una versión y
// un id de nodo
var (
	variablePattern = regexp.MustCompile(`^\{\{\s*([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)*)\s*\}\}$`)
	bracesPattern   = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	tagPattern      = regexp.MustCompile(`^[a-z0-9:_-]+$`)
	versionPattern  = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	nodeIdPattern   = regexp.MustCompile(`^[a-z0-9_]+$`)
)

// review: los errores y los avisos de una revisión
type review struct {
	errors   []et.Json
	warnings []et.Json
}

/**
* entryOf: Una entrada de la revisión {node?, message}
* @param node, message string
* @return et.Json
**/
func entryOf(node, message string) et.Json {
	result := et.Json{"message": message}
	if node != "" {
		result["node"] = node
	}
	return result
}

/**
* fail: Suma un error
* @param node, message string
**/
func (s *review) fail(node, message string) {
	s.errors = append(s.errors, entryOf(node, message))
}

/**
* warn: Suma un aviso
* @param node, message string
**/
func (s *review) warn(node, message string) {
	s.warnings = append(s.warnings, entryOf(node, message))
}

/**
* result: {ok, errors, warnings}
* @return et.Json
**/
func (s *review) result() et.Json {
	errors := s.errors
	if errors == nil {
		errors = []et.Json{}
	}
	warnings := s.warnings
	if warnings == nil {
		warnings = []et.Json{}
	}
	return et.Json{"ok": len(errors) == 0, "errors": errors, "warnings": warnings}
}

/**
* ValidateFlow: Revisa un flujo sin ejecutarlo: nodos contra el catálogo, conexiones, disparadores y salidas sin
* conectar
* @param flow et.Json, catalog []et.Json, app Resources
* @return et.Json
**/
func ValidateFlow(flow et.Json, catalog []et.Json, app Resources) et.Json {
	result := &review{}
	config := flow.Json("config")
	if _, has := flow["steps"]; has {
		config = flow
	}

	nodes := et.Json{}
	for id, raw := range config.Json("steps") {
		node, ok := jsonOf(raw)
		if !ok {
			result.fail(id, fmt.Sprintf(MSG_CHECK_NOT_OBJECT, "steps."+id))
			continue
		}
		nodes[id] = node
	}
	if len(nodes) == 0 {
		result.fail("", MSG_CHECK_NO_STEPS)
		return result.result()
	}

	steps := map[string][]et.Json{}
	for _, row := range catalog {
		tag := row.Str("tag")
		steps[tag] = append(steps[tag], row)
	}

	resources := flowResources(config)
	connections := connectionsOf(result, config)
	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		node := nodes.Json(id)
		step := catalogStep(result, id, node, steps)
		checkNode(result, id, node, step, resources, app)
	}

	checkConnections(result, connections, nodes)
	checkTriggers(result, config, nodes, connections)
	checkFlowCalls(result, flow, nodes, app)
	checkOpenOutputs(result, nodes, connections)
	checkReach(result, config, nodes, connections)
	return result.result()
}

/**
* connectionsOf: Las conexiones del config (las que no son objetos son un error)
* @param result *review, config et.Json
* @return []et.Json
**/
func connectionsOf(result *review, config et.Json) []et.Json {
	raw, has := config["connections"]
	if !has || raw == nil {
		return []et.Json{}
	}

	list, ok := raw.([]any)
	if !ok {
		result.fail("", fmt.Sprintf(MSG_CHECK_NOT_LIST, "connections"))
		return []et.Json{}
	}

	connections := []et.Json{}
	for i, item := range list {
		connection, ok := jsonOf(item)
		if !ok {
			result.fail("", fmt.Sprintf(MSG_CHECK_NOT_OBJECT, fmt.Sprintf("connections[%d]", i)))
			connection = et.Json{}
		}
		connections = append(connections, connection)
	}
	return connections
}

/**
* flowResources: Los nombres de config.resources por tipo
* @param config et.Json
* @return Resources
**/
func flowResources(config et.Json) Resources {
	result := Resources{}
	list, _ := config["resources"].([]any)
	for _, item := range list {
		resource, ok := jsonOf(item)
		if !ok {
			continue
		}

		kind := resource.Str("type")
		if kind == ResourceAppDatabase {
			kind = resourceDatabase
		}
		result[kind] = append(result[kind], resource.Str("name"))
	}
	return result
}

/**
* catalogStep: El paso del catálogo de un nodo (el de su versión o, si no está, el más nuevo de su tag); revisa tag,
* versión, id y kind. Vacío si el tag no está en el catálogo
* @param result *review, id string, node et.Json, steps map[string][]et.Json
* @return et.Json
**/
func catalogStep(result *review, id string, node et.Json, steps map[string][]et.Json) et.Json {
	if !nodeIdPattern.MatchString(id) {
		result.warn(id, MSG_CHECK_NODE_ID)
	}

	tag := node.Str("tag")
	if tag == "" {
		result.fail(id, MSG_CHECK_NO_TAG)
		return et.Json{}
	}

	versions := steps[tag]
	if len(versions) == 0 {
		result.fail(id, fmt.Sprintf(MSG_CHECK_STEP_UNKNOWN, tag))
		return et.Json{}
	}

	version := node.Str("version")
	step := versions[0]
	names := []string{}
	for _, row := range versions {
		names = append(names, row.Str("version"))
		if row.Str("version") == version {
			step = row
		}
	}
	if step.Str("version") != version {
		for _, row := range versions {
			if compareVersion(row.Str("version"), step.Str("version")) > 0 {
				step = row
			}
		}
		result.warn(id, fmt.Sprintf(MSG_CHECK_STEP_VERSION, version, tag, strings.Join(names, ", ")))
	}

	stepId := step.Str("id")
	if node.Str("id") != stepId {
		result.warn(id, fmt.Sprintf(MSG_CHECK_STEP_ID, stepId))
	}

	kind := step.Str("kind")
	if node.Str("kind") != kind {
		result.fail(id, fmt.Sprintf(MSG_CHECK_STEP_KIND, node.Str("kind"), kind))
	}

	return step
}

/**
* checkNode: Las reglas de un nodo: outputs, params, variables, condiciones, recursos, bases y scripts
* @param result *review, id string, node, step et.Json, resources, app Resources
**/
func checkNode(result *review, id string, node, step et.Json, resources, app Resources) {
	attributes := step.Json("config").ArrayJson("attributes")
	if len(step) == 0 {
		attributes = node.Json("config").ArrayJson("attributes")
	}

	params := node.Json("params")
	checkOutputs(result, id, node, step)
	checkParams(result, id, node, attributes)
	constants := checkVariables(result, id, node, params)
	for _, attribute := range attributes {
		name := attribute.Str("name")
		switch attribute.Str("component") {
		case "wheres":
			checkWheres(result, id, "params."+name, params[name])
		case "cases":
			checkCases(result, id, name, params[name])
		}
	}
	checkDatabase(result, id, node.Str("tag"), params)
	checkResources(result, id, params, attributes, constants, resources, app)
	checkScripts(result, id, node.Json("config")["definition"], node["definition"])
}

/**
* outputsOf: Las salidas de un nodo (sin outputs, 1: jwf sigue por la 0)
* @param node et.Json
* @return int
**/
func outputsOf(node et.Json) int {
	return max(node.Int("outputs"), 1)
}

/**
* switchOutputs: La mayor salida que nombran los casos y el default de un switch:condition
* @param params et.Json
* @return int
**/
func switchOutputs(params et.Json) int {
	result := 0
	if _, has := params["default"]; has && params["default"] != "" {
		result = params.Int("default")
	}
	for _, item := range params.ArrayJson("condition") {
		result = max(result, item.Int("output"))
	}
	return result
}

/**
* checkOutputs: Las salidas de un nodo coherentes con su paso: if:condition y las demás condiciones, las del catálogo o
* 2; switch:condition, las que nombran sus casos y su default; el resto, las del catálogo o 1 (un bucle elige con goTo)
* @param result *review, id string, node, step et.Json
**/
func checkOutputs(result *review, id string, node, step et.Json) {
	outputs := node.Int("outputs")
	expected := step.Json("config").Int("outputs")
	tag := node.Str("tag")
	switch {
	case tag == "switch:condition":
		need := switchOutputs(node.Json("params"))
		if outputs <= need {
			result.fail(id, fmt.Sprintf(MSG_CHECK_SWITCH_OUTPUTS, outputs, need))
		}
	case node.Str("kind") == KindCondition:
		if expected == 0 {
			expected = 2
		}
		if outputs != expected {
			result.fail(id, fmt.Sprintf(MSG_CHECK_OUTPUTS, expected, tag))
		}
	case node.Str("kind") != KindBucle && outputs > 1:
		if outputs != max(expected, 1) {
			result.warn(id, fmt.Sprintf(MSG_CHECK_OUTPUTS_EXTRA, outputs, max(expected, 1)))
		}
	}
}

/**
* isEmpty: Si un valor de params está vacío (nulo, texto en blanco, objeto o lista vacíos)
* @param value any
* @return bool
**/
func isEmpty(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case []any:
		return len(v) == 0
	case []et.Json:
		return len(v) == 0
	}

	if object, ok := jsonOf(value); ok {
		return len(object) == 0
	}
	return false
}

/**
* isRequired: Si un atributo es obligatorio en un nodo: el que trae required, el sender, la plantilla, el bucket y el
* agente, las condiciones de una condición y el mensaje de un error
* @param kind string, attribute et.Json
* @return bool
**/
func isRequired(kind string, attribute et.Json) bool {
	component := attribute.Str("component")
	switch {
	case attribute.Bool("required"):
		return true
	case componentResources[component] != "", component == "agent":
		return true
	case kind == KindCondition && (component == "wheres" || component == "cases"):
		return true
	case kind == KindError && attribute.Str("name") == "message":
		return true
	}
	return false
}

/**
* checkParams: Los params que no son atributos del paso (aviso) y los obligatorios vacíos (error)
* @param result *review, id string, node et.Json, attributes []et.Json
**/
func checkParams(result *review, id string, node et.Json, attributes []et.Json) {
	if len(attributes) == 0 {
		return
	}

	params := node.Json("params")
	names := map[string]bool{}
	for _, attribute := range attributes {
		name := attribute.Str("name")
		names[name] = true
		value := params[name]
		if attribute.Str("component") == "agent" {
			value = params.Json(name)["agent"]
		}
		if isRequired(node.Str("kind"), attribute) && isEmpty(value) {
			result.fail(id, fmt.Sprintf(MSG_CHECK_PARAM_REQUIRED, name))
		}
	}

	for _, key := range slices.Sorted(maps.Keys(params)) {
		if !names[key] {
			result.warn(id, fmt.Sprintf(MSG_CHECK_PARAM_UNKNOWN, key))
		}
	}
}

/**
* textsOf: Los textos de un valor de params con su ruta (recorre objetos y listas)
* @param path string, value any, texts map[string]string
**/
func textsOf(path string, value any, texts map[string]string) {
	switch v := value.(type) {
	case string:
		texts[path] = v
	case []any:
		for i, item := range v {
			textsOf(fmt.Sprintf("%s[%d]", path, i), item, texts)
		}
	default:
		object, ok := jsonOf(value)
		if !ok {
			return
		}
		for key, item := range object {
			textsOf(path+"."+key, item, texts)
		}
	}
}

/**
* checkVariables: Las variables {{…}} de los params: bien formadas y cerradas, {{run.x}} solo en data:set o http:request
* 1.0.1 o posterior; devuelve las constantes que usan ({{constants.nombre}})
* @param result *review, id string, node, params et.Json
* @return []string
**/
func checkVariables(result *review, id string, node, params et.Json) []string {
	texts := map[string]string{}
	for key, value := range params {
		textsOf(key, value, texts)
	}

	tag := node.Str("tag")
	runOk := (tag == "data:set" || tag == "http:request") && compareVersion(node.Str("version"), "1.0.1") >= 0 || tag == "rpc:call" ||
		tag == TagFlowStep && compareVersion(node.Str("version"), "1.1.0") >= 0
	constants := []string{}
	for _, path := range slices.Sorted(maps.Keys(texts)) {
		text := texts[path]
		if strings.Count(text, "{{") != strings.Count(text, "}}") {
			result.fail(id, fmt.Sprintf(MSG_CHECK_VARIABLE_OPEN, path))
		}

		for _, match := range bracesPattern.FindAllString(text, -1) {
			found := variablePattern.FindStringSubmatch(match)
			if found == nil {
				result.fail(id, fmt.Sprintf(MSG_CHECK_VARIABLE, match))
				continue
			}

			name := found[1]
			if strings.HasPrefix(name, "run.") && !runOk {
				result.fail(id, fmt.Sprintf(MSG_CHECK_RUN_VARIABLE, name))
			}
			if constant, ok := strings.CutPrefix(name, "constants."); ok && !slices.Contains(constants, constant) {
				constants = append(constants, constant)
			}
		}
	}
	return constants
}

/**
* checkWheres: Una lista de condiciones de et ([{campo: {operador: valor}}, {and|or: {…}}]): su forma, sus operadores y
* las rutas con punto (evaluateObject lee una ruta con ->)
* @param result *review, id, path string, value any
**/
func checkWheres(result *review, id, path string, value any) {
	if isEmpty(value) {
		return
	}

	list, ok := value.([]any)
	if !ok {
		list = []any{value}
	}

	for i, item := range list {
		condition, ok := jsonOf(item)
		where := fmt.Sprintf("%s[%d]", path, i)
		if !ok || len(condition) == 0 {
			result.fail(id, fmt.Sprintf(MSG_CHECK_CONDITION, where))
			continue
		}

		for _, key := range slices.Sorted(maps.Keys(condition)) {
			fields := et.Json{key: condition[key]}
			switch strings.ToLower(key) {
			case "where", "and", "or":
				inner, ok := jsonOf(condition[key])
				if !ok {
					result.fail(id, fmt.Sprintf(MSG_CHECK_CONDITION, where))
					continue
				}
				fields = inner
			}
			for _, field := range slices.Sorted(maps.Keys(fields)) {
				checkField(result, id, where, field, fields[field])
			}
		}
	}
}

/**
* checkField: Un campo de una condición: sus operadores existen y su ruta usa -> (no punto, salvo en una función)
* @param result *review, id, where, field string, value any
**/
func checkField(result *review, id, where, field string, value any) {
	operators, ok := jsonOf(value)
	if !ok || len(operators) == 0 {
		result.fail(id, fmt.Sprintf(MSG_CHECK_CONDITION, where))
		return
	}

	for _, operator := range slices.Sorted(maps.Keys(operators)) {
		if !slices.Contains(conditionOperators, strings.ToLower(operator)) {
			result.fail(id, fmt.Sprintf(MSG_CHECK_OPERATOR, operator, field))
		}
	}

	if strings.Contains(field, ".") && !strings.Contains(field, "(") {
		arrow := strings.ReplaceAll(field, ".", "->")
		result.warn(id, fmt.Sprintf(MSG_CHECK_CONDITION_DOT, field, arrow))
	}
}

/**
* checkCases: Los casos de un switch ([{wheres, output}]): cada uno con su output y condiciones válidas
* @param result *review, id, name string, value any
**/
func checkCases(result *review, id, name string, value any) {
	if isEmpty(value) {
		return
	}

	list, ok := value.([]any)
	if !ok {
		result.fail(id, fmt.Sprintf(MSG_CHECK_NOT_LIST, "params."+name))
		return
	}

	for i, item := range list {
		entry, ok := jsonOf(item)
		if !ok {
			result.fail(id, fmt.Sprintf(MSG_CHECK_NOT_OBJECT, fmt.Sprintf("params.%s[%d]", name, i)))
			continue
		}
		if _, has := entry["output"]; !has {
			result.fail(id, fmt.Sprintf(MSG_CHECK_CASE_OUTPUT, i))
		}
		path := fmt.Sprintf("params.%s[%d].wheres", name, i)
		checkWheres(result, id, path, entry["wheres"])
	}
}

/**
* checkDatabase: Revisa los pasos de base de datos: jsql lleno, sql sin {{…}}, modelo y data o where según la operación
* @param result *review, id, tag string, params et.Json
**/
func checkDatabase(result *review, id, tag string, params et.Json) {
	action, isDatabase := strings.CutPrefix(tag, "database:")
	if !isDatabase {
		return
	}

	if action == "connect" {
		sql := params.TrimString("sql")
		if sql == "" {
			result.fail(id, fmt.Sprintf(MSG_CHECK_PARAM_REQUIRED, "sql"))
		}
		if strings.Contains(sql, "{{") {
			result.fail(id, MSG_CHECK_SQL_VARIABLE)
		}
		return
	}

	jsql := params.Json("jsql")
	if len(jsql) == 0 {
		result.fail(id, fmt.Sprintf(MSG_CHECK_PARAM_REQUIRED, "jsql"))
		return
	}

	switch action {
	case "sql":
		sql := jsql.TrimString("sql")
		if sql == "" {
			result.fail(id, fmt.Sprintf(MSG_CHECK_PARAM_REQUIRED, "jsql.sql"))
		}
		if strings.Contains(sql, "{{") {
			result.fail(id, MSG_CHECK_SQL_VARIABLE)
		}
	case "insert", "update", "upsert", "delete":
		if jsql.TrimString("model") == "" {
			result.fail(id, fmt.Sprintf(MSG_CHECK_PARAM_REQUIRED, "jsql.model"))
		}
	}

	switch action {
	case "insert", "update", "upsert":
		if isEmpty(jsql["data"]) {
			result.fail(id, MSG_CHECK_DATA_EMPTY)
		}
	}

	switch action {
	case "update", "delete":
		if isEmpty(jsql["where"]) {
			result.warn(id, MSG_CHECK_WHERE_EMPTY)
		}
	}
}

/**
* checkResource: Un recurso por su nombre: en config.resources está bien; si no, aviso si es de la app (o no hay app
* para comprobarlo) y error si tampoco está en la app
* @param result *review, id, kind, name string, resources, app Resources
**/
func checkResource(result *review, id, kind, name string, resources, app Resources) {
	if name == "" || strings.Contains(name, "{{") || slices.Contains(resources[kind], name) {
		return
	}

	switch {
	case app == nil:
		result.warn(id, fmt.Sprintf(MSG_CHECK_RESOURCE_UNKNOWN, kind, name))
	case slices.Contains(app[kind], name):
		result.warn(id, fmt.Sprintf(MSG_CHECK_RESOURCE_APP, kind, name))
	default:
		result.fail(id, fmt.Sprintf(MSG_CHECK_RESOURCE_MISSING, kind, name))
	}
}

/**
* checkResources: Los recursos que nombran los params: la base de jsql.resource ("" es la base por defecto del tenant),
* el sender, la plantilla y el bucket por su componente, el agente de ia:agent y las constantes {{constants.x}}
* @param result *review, id string, params et.Json, attributes []et.Json, constants []string, resources, app Resources
**/
func checkResources(result *review, id string, params et.Json, attributes []et.Json, constants []string, resources, app Resources) {
	if database, has := params.Json("jsql")["resource"].(string); has {
		checkResource(result, id, resourceDatabase, database, resources, app)
	}

	for _, attribute := range attributes {
		name := attribute.Str("name")
		component := attribute.Str("component")
		if kind := componentResources[component]; kind != "" {
			checkResource(result, id, kind, params.Str(name), resources, app)
		}
		if component == "agent" {
			agent := params.Json(name).Str("agent")
			checkResource(result, id, resourceAgent, agent, resources, app)
		}
	}

	for _, constant := range constants {
		checkResource(result, id, resourceConstant, constant, resources, app)
	}
}

/**
* scriptsOf: Los scripts de una definition: una lista de jwf.Script ({name, code}) o, de antes, un texto
* @param value any
* @return []et.Json
**/
func scriptsOf(value any) []et.Json {
	if code, ok := value.(string); ok {
		return []et.Json{{"name": "", "code": code}}
	}

	result := []et.Json{}
	list, _ := value.([]any)
	for _, item := range list {
		if script, ok := jsonOf(item); ok {
			result = append(result, script)
		}
	}
	return result
}

/**
* checkScripts: Que cada script compile (goja, sin correrlo), uno por uno y juntos, como los corre jwf
* @param result *review, id string, definitions ...any
* @return []et.Json
**/
func checkScripts(result *review, id string, definitions ...any) []et.Json {
	scripts := []et.Json{}
	for _, definition := range definitions {
		scripts = append(scripts, scriptsOf(definition)...)
	}

	codes := []string{}
	failed := false
	for i, script := range scripts {
		code := script.Str("code")
		if strings.TrimSpace(code) == "" {
			continue
		}

		codes = append(codes, code)
		index := fmt.Sprintf("%d", i)
		name := cmp.Or(script.Str("name"), index)
		if _, err := goja.Compile(name, code, false); err != nil {
			failed = true
			result.fail(id, fmt.Sprintf(MSG_CHECK_SCRIPT, name, err.Error()))
		}
	}

	if !failed && len(codes) > 1 {
		code := strings.Join(codes, "\n")
		if _, err := goja.Compile("definition", code, false); err != nil {
			result.fail(id, fmt.Sprintf(MSG_CHECK_SCRIPT, "definition", err.Error()))
		}
	}
	return scripts
}

/**
* checkConnections: Cada conexión une nodos que existen, de una salida (output o error) a una entrada, con kind igual al
* port de su origen y un índice de salida que el nodo tiene; una salida conectada dos veces es un aviso
* @param result *review, connections []et.Json, nodes et.Json
**/
func checkConnections(result *review, connections []et.Json, nodes et.Json) {
	seen := map[string]bool{}
	for i, connection := range connections {
		source := connection.Json("source")
		target := connection.Json("target")
		sourceId := source.Str("steper_id")
		targetId := target.Str("steper_id")
		ok := true
		for _, end := range []string{"source", "target"} {
			nodeId := connection.Json(end).Str("steper_id")
			if _, exists := nodes[nodeId]; !exists {
				result.fail("", fmt.Sprintf(MSG_CHECK_CONNECTION_NODE, i, end, nodeId))
				ok = false
			}
		}

		port := source.Str("port")
		if port != "output" && port != "error" {
			result.fail(sourceId, fmt.Sprintf(MSG_CHECK_CONNECTION_PORT, i, "source", "output o error"))
			ok = false
		}
		if target.Str("port") != "input" {
			result.fail(targetId, fmt.Sprintf(MSG_CHECK_CONNECTION_PORT, i, "target", "input"))
		}
		if ok && connection.Str("kind") != port {
			result.fail(sourceId, fmt.Sprintf(MSG_CHECK_CONNECTION_KIND, i, port))
		}
		if !ok {
			continue
		}

		index := source.Int("index")
		outputs := outputsOf(nodes.Json(sourceId))
		if port == "error" {
			outputs = 1
		}
		if index < 0 || index >= outputs {
			result.fail(sourceId, fmt.Sprintf(MSG_CHECK_CONNECTION_INDEX, i, index, sourceId, outputs))
		}

		key := fmt.Sprintf("%s:%s:%d", sourceId, port, index)
		if seen[key] && port == "output" {
			result.warn(sourceId, fmt.Sprintf(MSG_CHECK_CONNECTION_TWICE, index))
		}
		seen[key] = true
	}
}

/**
* connected: Si una salida de un nodo tiene conexión
* @param connections []et.Json, nodeId string, index int
* @return bool
**/
func connected(connections []et.Json, nodeId string, index int) bool {
	return slices.ContainsFunc(connections, func(connection et.Json) bool {
		source := connection.Json("source")
		return connection.Str("kind") == "output" && source.Str("steper_id") == nodeId && source.Int("index") == index
	})
}

/**
* checkTriggers: config.triggers es una lista; cada disparador apunta a un nodo trigger con su tag y tiene la salida 0
* conectada; un nodo trigger sin disparador no arranca nunca
* @param result *review, config, nodes et.Json, connections []et.Json
**/
func checkTriggers(result *review, config, nodes et.Json, connections []et.Json) {
	raw := config["triggers"]
	list, ok := raw.([]any)
	if raw != nil && !ok {
		result.fail("", fmt.Sprintf(MSG_CHECK_NOT_LIST, "triggers"))
		return
	}
	if len(list) == 0 {
		result.fail("", MSG_CHECK_NO_TRIGGERS)
	}

	started := map[string]bool{}
	for i, item := range list {
		trigger, ok := jsonOf(item)
		if !ok {
			result.fail("", fmt.Sprintf(MSG_CHECK_NOT_OBJECT, fmt.Sprintf("triggers[%d]", i)))
			continue
		}

		startId := trigger.Str("start_id")
		node, exists := jsonOf(nodes[startId])
		if !exists {
			result.fail("", fmt.Sprintf(MSG_CHECK_TRIGGER_NODE, i, startId))
			continue
		}

		started[startId] = true
		if node.Str("kind") != KindTrigger {
			result.fail(startId, fmt.Sprintf(MSG_CHECK_TRIGGER_KIND, i, startId))
		}
		if trigger.Str("tag") != node.Str("tag") {
			result.fail(startId, fmt.Sprintf(MSG_CHECK_TRIGGER_TAG, i, trigger.Str("tag"), node.Str("tag")))
		}
		if !connected(connections, startId, 0) {
			result.warn(startId, MSG_CHECK_TRIGGER_ALONE)
		}
	}

	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		if nodes.Json(id).Str("kind") == KindTrigger && !started[id] {
			result.warn(id, MSG_CHECK_TRIGGER_MISSING)
		}
	}
}

/**
* checkFlowCalls: Revisa los nodos step:flow: llamar al propio flujo es un ciclo y uno que el tenant no puede llamar es
* un error
* @param result *review, flow, nodes et.Json, app Resources
**/
func checkFlowCalls(result *review, flow, nodes et.Json, app Resources) {
	own := []string{}
	for _, key := range []string{"id", "tag"} {
		if value := flow.TrimString(key); value != "" {
			own = append(own, value)
		}
	}
	callable, known := app[ResourceFlow]
	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		node := nodes.Json(id)
		if node.Str("tag") != TagFlowStep {
			continue
		}

		target := node.Json("params").TrimString("flow")
		if target == "" || strings.Contains(target, "{{") {
			continue
		}
		if slices.Contains(own, target) {
			result.fail(id, fmt.Sprintf(MSG_CHECK_FLOW_SELF, target))
			continue
		}
		if known && !slices.Contains(callable, target) {
			result.fail(id, fmt.Sprintf(MSG_CHECK_FLOW_TARGET, target))
		}
	}
}

/**
* HasDispatcher: Si el config de un flujo tiene un nodo flow:dispacher:trigger (en triggers o en steps)
* @param config et.Json
* @return bool
**/
func HasDispatcher(config et.Json) bool {
	list, _ := config["triggers"].([]any)
	for _, item := range list {
		if trigger, ok := jsonOf(item); ok && trigger.Str("tag") == TagDispatcherTrigger {
			return true
		}
	}
	for _, raw := range config.Json("steps") {
		if node, ok := jsonOf(raw); ok && node.Str("tag") == TagDispatcherTrigger {
			return true
		}
	}
	return false
}

/**
* checkOpenOutputs: Las salidas de una condición sin conexión (aviso: si la elige, la ejecución termina); de un
* switch:condition, solo las que nombran sus casos y su default
* @param result *review, nodes et.Json, connections []et.Json
**/
func checkOpenOutputs(result *review, nodes et.Json, connections []et.Json) {
	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		node := nodes.Json(id)
		if node.Str("kind") != KindCondition {
			continue
		}

		outputs := []int{}
		if node.Str("tag") == "switch:condition" {
			params := node.Json("params")
			if _, has := params["default"]; has && params["default"] != "" {
				outputs = append(outputs, params.Int("default"))
			}
			for _, item := range params.ArrayJson("condition") {
				outputs = append(outputs, item.Int("output"))
			}
		} else {
			for index := range outputsOf(node) {
				outputs = append(outputs, index)
			}
		}

		slices.Sort(outputs)
		for _, index := range slices.Compact(outputs) {
			if !connected(connections, id, index) {
				result.warn(id, fmt.Sprintf(MSG_CHECK_OUTPUT_OPEN, index))
			}
		}
	}
}

/**
* checkReach: Los nodos a los que no llega ningún disparador (por salidas ni por errores)
* @param result *review, config, nodes et.Json, connections []et.Json
**/
func checkReach(result *review, config, nodes et.Json, connections []et.Json) {
	reached := map[string]bool{}
	pending := []string{}
	list, _ := config["triggers"].([]any)
	for _, item := range list {
		trigger, _ := jsonOf(item)
		pending = append(pending, trigger.Str("start_id"))
	}

	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		if reached[id] {
			continue
		}
		reached[id] = true
		for _, connection := range connections {
			if connection.Json("source").Str("steper_id") == id {
				pending = append(pending, connection.Json("target").Str("steper_id"))
			}
		}
	}

	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		if !reached[id] && nodes.Json(id).Str("kind") != KindTrigger {
			result.warn(id, MSG_CHECK_UNREACHABLE)
		}
	}
}

/**
* ValidateStep: Revisa un paso del catálogo sin guardarlo: kind, tag, versión semántica, nombre, atributos (con nombre y
* sin repetir) contra params y que sus scripts compilen; una condición sin goTo es un aviso
* @param step et.Json
* @return et.Json
**/
func ValidateStep(step et.Json) et.Json {
	result := &review{}
	kind := step.Str("kind")
	if !slices.Contains(stepKinds, kind) {
		result.fail("", fmt.Sprintf(MSG_CHECK_KIND, kind))
	}

	tag := step.Str("tag")
	if !tagPattern.MatchString(tag) {
		result.fail("", fmt.Sprintf(MSG_CHECK_TAG, tag))
	}

	version := step.Str("version")
	if !versionPattern.MatchString(version) {
		result.fail("", fmt.Sprintf(MSG_CHECK_VERSION, version))
	}

	if step.TrimString("name") == "" {
		result.fail("", MSG_CHECK_NAME)
	}

	config := step.Json("config")
	if raw, has := config["attributes"]; has && raw != nil {
		if _, ok := raw.([]any); !ok {
			result.fail("", fmt.Sprintf(MSG_CHECK_NOT_LIST, "config.attributes"))
		}
	}
	if raw, has := config["params"]; has && raw != nil {
		if _, ok := jsonOf(raw); !ok {
			result.fail("", fmt.Sprintf(MSG_CHECK_NOT_OBJECT, "config.params"))
		}
	}

	params := config.Json("params")
	names := map[string]bool{}
	for i, attribute := range config.ArrayJson("attributes") {
		name := attribute.Str("name")
		switch {
		case name == "":
			result.fail("", fmt.Sprintf(MSG_CHECK_ATTRIBUTE_NAME, i))
			continue
		case names[name]:
			result.fail("", fmt.Sprintf(MSG_CHECK_ATTRIBUTE_TWICE, name))
		}
		names[name] = true
		if _, has := params[name]; !has {
			result.warn("", fmt.Sprintf(MSG_CHECK_ATTRIBUTE_PARAM, name))
		}
	}
	if len(names) > 0 {
		for _, key := range slices.Sorted(maps.Keys(params)) {
			if !names[key] {
				result.warn("", fmt.Sprintf(MSG_CHECK_PARAM_UNKNOWN, key))
			}
		}
	}

	if raw, has := config["definition"]; has && raw != nil {
		if _, isText := raw.(string); !isText {
			if _, ok := raw.([]any); !ok {
				result.fail("", fmt.Sprintf(MSG_CHECK_NOT_LIST, "config.definition"))
			}
		}
	}

	scripts := checkScripts(result, "", config["definition"], config["on_publish"])
	definition := scriptsOf(config["definition"])
	if len(definition) == 0 && kind != KindTrigger {
		result.warn("", MSG_CHECK_NO_DEFINITION)
	}

	callsGoTo := slices.ContainsFunc(scripts, func(script et.Json) bool {
		return strings.Contains(script.Str("code"), "goTo(")
	})
	if kind == KindCondition && len(definition) > 0 && !callsGoTo {
		result.warn("", MSG_CHECK_CONDITION_GOTO)
	}

	return result.result()
}
