package report

import (
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/reg"
	"github.com/robfig/cron/v3"
)

// El contrato de un reporte (versión 1) en su config: sources, params, template, layout, exports, access y schedules.
// Las fuentes json y rest son del motor; las demás (sql, jsql, view…) las registra el consumidor con RegisterSource,
// porque dependen de sus bases. Los formatos son pdf, xlsx, docx, json, csv y html

// DefinitionVersion: la versión del contrato que entiende este paquete
const DefinitionVersion = 1

// Los tipos de fuente propios del motor
const (
	SourceJson = "json" // {data}: los datos tal cual (un arreglo o un objeto)
	SourceRest = "rest" // {url, method, headers, body, path}: una API llamada desde el servidor con el JWT de quien ejecuta
)

// Source: un tipo de fuente que registra el anfitrión: su revisión al guardar y sus filas al correr
type Source struct {
	Check func(source et.Json) error
	Rows  func(source et.Json, runner Runner, vars et.Json) ([]et.Json, error)
}

// registered: los tipos de fuente del anfitrión
var (
	registered   = map[string]Source{}
	registeredMu sync.RWMutex
)

// paramTypes: los tipos de un parámetro
var paramTypes = []string{"text", "number", "boolean", "date", "datetime", "json"}

// restMethods: los métodos de una fuente rest
var restMethods = []string{"GET", "POST"}

// Límites de las filas de una fuente: por defecto y máximo
const (
	DefaultRows = 1000
	MaxRows     = 10000
)

// pageSizes y pageOrientations: el tamaño y la orientación de la página de un template
var pageSizes = []string{"A4", "Letter", "Legal", "A3", "A5"}
var pageOrientations = []string{"portrait", "landscape"}

// pageMargins: los márgenes de la página, en mm (10 por defecto)
var pageMargins = []string{"top", "right", "bottom", "left"}

// DefaultFormat: el formato de números, moneda y fechas de los helpers de la plantilla, si el template no dice otro
var DefaultFormat = et.Json{"decimal": ",", "thousands": ".", "currency": "$", "date": "YYYY-MM-DD"}

// Los modos de una plantilla: del diseñador visual o escrita a mano
const (
	templateModeDesign = "design"
	templateModeCode   = "code"
)

var templateModes = []string{templateModeDesign, templateModeCode}

// csvSeparators: los separadores que acepta el csv
var csvSeparators = []string{",", ";", "|", "\t"}

// reservedSources: nombres que no puede tener una fuente (son claves de la raíz de la plantilla)
var reservedSources = []string{"params", "report", "now"}

// identifier: el nombre de una fuente o un parámetro (se usa como clave de los datos y en {{nombre}})
var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

/**
* RegisterSource: Registra un tipo de fuente del anfitrión
* @param kind string, source Source
**/
func RegisterSource(kind string, source Source) {
	registeredMu.Lock()
	defer registeredMu.Unlock()
	registered[strings.ToLower(kind)] = source
}

/**
* sourceOfKind: El tipo de fuente registrado por el anfitrión
* @param kind string
* @return Source, bool
**/
func sourceOfKind(kind string) (Source, bool) {
	registeredMu.RLock()
	defer registeredMu.RUnlock()
	result, ok := registered[strings.ToLower(kind)]
	return result, ok
}

/**
* SourceKinds: Los tipos de fuente que acepta el contrato
* @return []string
**/
func SourceKinds() []string {
	result := []string{SourceJson, SourceRest}
	registeredMu.RLock()
	for kind := range registered {
		result = append(result, kind)
	}
	registeredMu.RUnlock()
	sort.Strings(result)
	return result
}

/**
* configOf: Un objeto de config (nil, vacío)
* @param value any
* @return et.Json, error
**/
func configOf(value any) (et.Json, error) {
	switch v := value.(type) {
	case nil:
		return et.Json{}, nil
	case et.Json:
		return v, nil
	case map[string]any:
		return et.Json(v), nil
	}

	return nil, errors.New(MSG_MUST_BE_OBJECT)
}

/**
* Definition: El config de un reporte validado y normalizado al contrato v1
* @param value any
* @return et.Json, error
**/
func Definition(value any) (et.Json, error) {
	source, err := configOf(value)
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "config", MSG_MUST_BE_OBJECT)
	}
	config := source.Clone()

	version := config.ValInt(DefinitionVersion, "version")
	if version != DefinitionVersion {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "version", fmt.Sprintf("%d", version))
	}
	config["version"] = version

	sources, err := listOf(config, "sources")
	if err != nil {
		return nil, err
	}
	names := []string{}
	for i, source := range sources {
		where := fmt.Sprintf("sources[%d]", i)
		normal, err := sourceOf(where, source, names)
		if err != nil {
			return nil, err
		}
		sources[i] = normal
		names = append(names, normal.Str("name"))
	}
	config["sources"] = sources

	params, err := listOf(config, "params")
	if err != nil {
		return nil, err
	}
	used := []string{}
	for i, param := range params {
		where := fmt.Sprintf("params[%d]", i)
		normal, err := paramOf(where, param, used)
		if err != nil {
			return nil, err
		}
		params[i] = normal
		used = append(used, normal.Str("name"))
	}
	config["params"] = params

	template, err := templateOf(config["template"])
	if err != nil {
		return nil, err
	}
	config["template"] = template

	layout, err := configOf(config["layout"])
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "layout", MSG_MUST_BE_OBJECT)
	}
	config["layout"] = layout

	exports, err := exportsOf(config["exports"], names)
	if err != nil {
		return nil, err
	}
	config["exports"] = exports

	access, err := configOf(config["access"])
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "access", MSG_MUST_BE_OBJECT)
	}
	access["roles"] = access.ArrayStr("roles")
	config["access"] = access

	schedules, err := listOf(config, "schedules")
	if err != nil {
		return nil, err
	}
	for i, schedule := range schedules {
		where := fmt.Sprintf("schedules[%d]", i)
		normal, err := scheduleOf(where, schedule, exports.ArrayStr("formats"))
		if err != nil {
			return nil, err
		}
		schedules[i] = normal
	}
	config["schedules"] = schedules

	// El modo de la plantilla: design (el html sale del layout del diseñador) o code; sin él, design si hay bandas
	mode := template.Str("mode")
	if mode == "" {
		mode = templateModeCode
		if len(layout.Array("bands")) > 0 {
			mode = templateModeDesign
		}
	}
	if !slices.Contains(templateModes, mode) {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "template.mode", MSG_INVALID_TEMPLATE_MODE)
	}
	template["mode"] = mode

	return config, nil
}

/**
* listOf: Una lista de objetos del config; sin ella, vacía
* @param config et.Json, key string
* @return []et.Json, error
**/
func listOf(config et.Json, key string) ([]et.Json, error) {
	value, ok := config[key]
	if !ok || value == nil {
		return []et.Json{}, nil
	}

	var items []any
	switch v := value.(type) {
	case []any:
		items = v
	case []et.Json:
		for _, item := range v {
			items = append(items, item)
		}
	case []map[string]any:
		for _, item := range v {
			items = append(items, item)
		}
	default:
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, key, MSG_MUST_BE_LIST)
	}

	result := make([]et.Json, 0, len(items))
	for i, item := range items {
		object, err := configOf(item)
		if err != nil || len(object) == 0 {
			where := fmt.Sprintf("%s[%d]", key, i)
			return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where, MSG_MUST_BE_OBJECT)
		}
		result = append(result, object.Clone())
	}

	return result, nil
}

/**
* nameOf: El nombre de una fuente o un parámetro: un identificador que no se repite
* @param where string, item et.Json, used []string
* @return string, error
**/
func nameOf(where string, item et.Json, used []string) (string, error) {
	name := item.TrimString("name")
	if !identifier.MatchString(name) {
		return "", fmt.Errorf(MSG_INVALID_DEFINITION, where+".name", MSG_INVALID_NAME)
	}

	if slices.Contains(used, name) {
		return "", fmt.Errorf(MSG_INVALID_DEFINITION, where+".name", MSG_NAME_REPEATED)
	}

	return name, nil
}

/**
* sourceOf: Una fuente validada según su tipo, con su límite de filas
* @param where string, source et.Json, used []string
* @return et.Json, error
**/
func sourceOf(where string, source et.Json, used []string) (et.Json, error) {
	name, err := nameOf(where, source, used)
	if err != nil {
		return nil, err
	}
	if slices.Contains(reservedSources, name) {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".name", MSG_NAME_RESERVED)
	}
	source["name"] = name

	kind := source.LowerString("kind")
	kinds := SourceKinds()
	if !slices.Contains(kinds, kind) {
		message := fmt.Sprintf(MSG_INVALID_SOURCE_KIND, strings.Join(kinds, ", "))
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".kind", message)
	}
	source["kind"] = kind

	rows := source.ValInt(DefaultRows, "rows")
	if rows <= 0 || rows > MaxRows {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".rows", fmt.Sprintf(MSG_INVALID_ROWS, MaxRows))
	}
	source["rows"] = rows

	switch kind {
	case SourceJson:
		switch source["data"].(type) {
		case []any, []et.Json, map[string]any, et.Json:
		default:
			return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".data", MSG_MUST_BE_DATA)
		}
	case SourceRest:
		if err := restSourceOk(where, source); err != nil {
			return nil, err
		}
	default:
		if host, _ := sourceOfKind(kind); host.Check != nil {
			if err := host.Check(source); err != nil {
				return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where, err.Error())
			}
		}
	}

	return source, nil
}

/**
* restSourceOk: Revisa una fuente rest: url http(s), método y encabezados sin Authorization
* @param where string, source et.Json
* @return error
**/
func restSourceOk(where string, source et.Json) error {
	raw := source.TrimString("url")
	if !strings.Contains(raw, "{{") {
		if _, err := restUrl(raw); err != nil {
			return fmt.Errorf(MSG_INVALID_DEFINITION, where+".url", err.Error())
		}
	} else if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return fmt.Errorf(MSG_INVALID_DEFINITION, where+".url", MSG_INVALID_URL)
	}
	source["url"] = raw

	method := strings.ToUpper(source.ValStr("GET", "method"))
	if !slices.Contains(restMethods, method) {
		return fmt.Errorf(MSG_INVALID_DEFINITION, where+".method", MSG_INVALID_METHOD)
	}
	source["method"] = method

	if _, ok := source["headers"]; ok {
		headers, err := configOf(source["headers"])
		if err != nil {
			return fmt.Errorf(MSG_INVALID_DEFINITION, where+".headers", MSG_MUST_BE_OBJECT)
		}
		for key := range headers {
			if strings.EqualFold(key, "authorization") {
				return fmt.Errorf(MSG_INVALID_DEFINITION, where+".headers", MSG_NO_AUTH_HEADER)
			}
		}
		source["headers"] = headers
	}

	return nil
}

/**
* restUrl: Una URL http o https con host
* @param raw string
* @return *url.URL, error
**/
func restUrl(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return nil, errors.New(MSG_INVALID_URL)
	}

	return parsed, nil
}

/**
* paramOf: Un parámetro validado: name, type (text por defecto), label, required y default
* @param where string, param et.Json, used []string
* @return et.Json, error
**/
func paramOf(where string, param et.Json, used []string) (et.Json, error) {
	name, err := nameOf(where, param, used)
	if err != nil {
		return nil, err
	}
	param["name"] = name

	kind := param.ValStr("text", "type")
	if !slices.Contains(paramTypes, kind) {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".type", MSG_INVALID_PARAM_TYPE)
	}
	param["type"] = kind
	param["required"] = param.Bool("required")

	if value, ok := param["default"]; ok && value != nil && value != "" {
		normal, err := paramValue(kind, value)
		if err != nil {
			return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".default", err.Error())
		}
		param["default"] = normal
	}

	return param, nil
}

/**
* templateOf: El template validado: html, css, page {size, orientation, margins} y format, con sus valores por defecto
* @param value any
* @return et.Json, error
**/
func templateOf(value any) (et.Json, error) {
	template, err := configOf(value)
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "template", MSG_MUST_BE_OBJECT)
	}

	for _, key := range []string{"html", "css"} {
		template[key] = template.ValStr("", key)
	}

	page, err := configOf(template["page"])
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "template.page", MSG_MUST_BE_OBJECT)
	}
	size := page.ValStr("A4", "size")
	if !slices.Contains(pageSizes, size) {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "template.page.size", MSG_INVALID_PAGE_SIZE)
	}
	page["size"] = size
	orientation := page.ValStr("portrait", "orientation")
	if !slices.Contains(pageOrientations, orientation) {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "template.page.orientation", MSG_INVALID_ORIENTATION)
	}
	page["orientation"] = orientation

	margins, err := configOf(page["margins"])
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "template.page.margins", MSG_MUST_BE_OBJECT)
	}
	for _, side := range pageMargins {
		margin := margins.ValNum(10, side)
		if margin < 0 {
			return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "template.page.margins."+side, MSG_INVALID_MARGIN)
		}
		margins[side] = margin
	}
	page["margins"] = margins
	template["page"] = page

	format, err := configOf(template["format"])
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "template.format", MSG_MUST_BE_OBJECT)
	}
	for key := range DefaultFormat {
		format[key] = format.ValStr(DefaultFormat.Str(key), key)
	}
	template["format"] = format

	return template, nil
}

/**
* exportsOf: Los formatos a los que se exporta (todos por defecto), el encabezado y pie del PDF y el csv {source,
* separator, bom}
* @param value any, sources []string
* @return et.Json, error
**/
func exportsOf(value any, sources []string) (et.Json, error) {
	exports, err := configOf(value)
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "exports", MSG_MUST_BE_OBJECT)
	}

	formats := slices.Clone(DefaultFormats)
	if _, ok := exports["formats"]; ok {
		formats = exports.ArrayStr("formats")
	}
	for _, format := range formats {
		if !slices.Contains(ExportFormats, format) {
			return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "exports.formats", MSG_INVALID_EXPORT_FORMAT)
		}
	}
	exports["formats"] = formats

	pdf, err := configOf(exports["pdf"])
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "exports.pdf", MSG_MUST_BE_OBJECT)
	}
	for _, key := range []string{"header", "footer"} {
		pdf[key] = pdf.ValStr("", key)
	}
	exports["pdf"] = pdf

	csv, err := configOf(exports["csv"])
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "exports.csv", MSG_MUST_BE_OBJECT)
	}
	source := csv.TrimString("source")
	if source != "" && !slices.Contains(sources, source) {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "exports.csv.source", MSG_INVALID_CSV_SOURCE)
	}
	csv["source"] = source
	separator := csv.ValStr(",", "separator")
	if !slices.Contains(csvSeparators, separator) {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, "exports.csv.separator", MSG_INVALID_CSV_SEPARATOR)
	}
	csv["separator"] = separator
	csv["bom"] = csv.ValBool(true, "bom")
	exports["csv"] = csv

	return exports, nil
}

/**
* scheduleOf: Un envío programado: {id, name, cron (5 campos), format, to, subject, message, params, active}
* @param where string, schedule et.Json, formats []string
* @return et.Json, error
**/
func scheduleOf(where string, schedule et.Json, formats []string) (et.Json, error) {
	spec := schedule.TrimString("cron")
	if _, err := cron.ParseStandard(spec); err != nil || spec == "" {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".cron", MSG_INVALID_CRON)
	}
	schedule["cron"] = spec

	format := schedule.Str("format")
	if !slices.Contains(formats, format) {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".format", fmt.Sprintf(MSG_EXPORT_NOT_ALLOWED, format))
	}

	to := schedule.ArrayStr("to")
	if err := EmailsOk(to); err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".to", err.Error())
	}
	schedule["to"] = to

	if schedule.TrimString("subject") == "" {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".subject", MSG_REQUIRED)
	}

	params, err := configOf(schedule["params"])
	if err != nil {
		return nil, fmt.Errorf(MSG_INVALID_DEFINITION, where+".params", MSG_MUST_BE_OBJECT)
	}
	schedule["params"] = params
	schedule["id"] = reg.GetUUID(schedule.Str("id"))
	schedule["active"] = schedule.ValBool(true, "active")

	return schedule, nil
}

/**
* EmailsOk: Que haya al menos un correo y cada uno sea una dirección válida
* @param emails []string
* @return error
**/
func EmailsOk(emails []string) error {
	if len(emails) == 0 {
		return errors.New(MSG_EMAILS_REQUIRED)
	}

	for _, email := range emails {
		if _, err := mail.ParseAddress(email); err != nil {
			return fmt.Errorf(MSG_INVALID_EMAIL, email)
		}
	}

	return nil
}
