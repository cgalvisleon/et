package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

// Runner: quién ejecuta un reporte; Auth es el encabezado Authorization tal cual (se reenvía a las fuentes rest), Hosts
// los hosts que el consumidor permite además de REPORT_REST_HOSTS (los del tenant) y Headers los encabezados que suma a
// cada fuente rest (App-Id…)
type Runner struct {
	TenantId  string
	UserId    string
	AppId     string
	ModuleId  string
	RoleId    string
	ProfileId string
	Auth      string
	Hosts     []string
	Headers   map[string]string
}

// restTimeout: el tiempo máximo de una fuente rest
const restTimeout = 30 * time.Second

// MaxRestBody: el tamaño máximo de la respuesta de una fuente rest (10 MB)
const MaxRestBody = 10 << 20

/**
* Data: Las filas de cada fuente de una definición validada: {params, data, errors, truncated}
* @param definition et.Json, runner Runner, input et.Json
* @return et.Item, error
**/
func Data(definition et.Json, runner Runner, input et.Json) (et.Item, error) {
	params, err := ParamsOf(definition.ArrayJson("params"), input)
	if err != nil {
		return et.Item{}, err
	}

	// Lo que los {{…}} pueden usar: los parámetros y quién ejecuta
	vars := et.Json{}
	for key, value := range params {
		vars[key] = value
	}
	vars[jsql.TENANT_ID] = runner.TenantId
	vars["user_id"] = runner.UserId
	vars["app_id"] = runner.AppId
	vars["module_id"] = runner.ModuleId

	data := et.Json{}
	failed := et.Json{}
	truncated := []string{}
	for _, source := range definition.ArrayJson("sources") {
		name := source.Str("name")
		rows, err := sourceRows(source, runner, vars)
		if err != nil {
			failed[name] = err.Error()
			continue
		}

		limit := source.ValInt(DefaultRows, "rows")
		if len(rows) > limit {
			rows = rows[:limit]
			truncated = append(truncated, name)
		}
		data[name] = rows
	}

	result := et.Json{"params": params, "data": data, "errors": failed, "truncated": truncated}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* ParamsOf: Los valores de los parámetros: lo que llega convertido a su tipo o su default; un requerido sin valor, error
* @param defs []et.Json, input et.Json
* @return et.Json, error
**/
func ParamsOf(defs []et.Json, input et.Json) (et.Json, error) {
	result := et.Json{}
	for _, def := range defs {
		name := def.Str("name")
		value, ok := input[name]
		if !ok || value == nil || value == "" {
			value, ok = def["default"]
		}

		if !ok || value == nil || value == "" {
			if def.Bool("required") {
				return nil, fmt.Errorf(MSG_PARAM_REQUIRED, name)
			}
			result[name] = nil
			continue
		}

		normal, err := paramValue(def.Str("type"), value)
		if err != nil {
			return nil, fmt.Errorf(MSG_INVALID_PARAM, name, err.Error())
		}
		result[name] = normal
	}

	return result, nil
}

/**
* paramValue: Un valor convertido al tipo de su parámetro
* @param kind string, value any
* @return any, error
**/
func paramValue(kind string, value any) (any, error) {
	text := strings.TrimSpace(fmt.Sprintf("%v", value))
	switch kind {
	case "number":
		switch v := value.(type) {
		case float64, int, int64, float32, int32:
			return v, nil
		}
		number, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("%s", MSG_NOT_A_NUMBER)
		}
		return number, nil
	case "boolean":
		if b, ok := value.(bool); ok {
			return b, nil
		}
		b, err := strconv.ParseBool(text)
		if err != nil {
			return nil, fmt.Errorf("%s", MSG_NOT_A_BOOLEAN)
		}
		return b, nil
	case "date":
		if _, err := time.Parse("2006-01-02", text); err != nil {
			return nil, fmt.Errorf("%s", MSG_NOT_A_DATE)
		}
		return text, nil
	case "datetime":
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
			if _, err := time.Parse(layout, text); err == nil {
				return text, nil
			}
		}
		return nil, fmt.Errorf("%s", MSG_NOT_A_DATE)
	case "json":
		return value, nil
	default:
		return text, nil
	}
}

/**
* sourceRows: Las filas de una fuente según su tipo
* @param source et.Json, runner Runner, vars et.Json
* @return []et.Json, error
**/
func sourceRows(source et.Json, runner Runner, vars et.Json) ([]et.Json, error) {
	switch kind := source.Str("kind"); kind {
	case SourceJson:
		bound := jsql.Bind(et.Json{"data": source["data"]}, vars)
		return rowsOf(bound["data"]), nil
	case SourceRest:
		return restRows(source, runner, vars)
	default:
		host, ok := sourceOfKind(kind)
		if !ok || host.Rows == nil {
			return nil, fmt.Errorf(MSG_SOURCE_NOT_SUPPORTED, kind)
		}
		return host.Rows(source, runner, vars)
	}
}

/**
* allowedHosts: Los hosts a los que puede llamar una fuente rest: los de REPORT_REST_HOSTS (por defecto localhost y
* 127.0.0.1) más los de runner.Hosts
* @param runner Runner
* @return []string
**/
func allowedHosts(runner Runner) []string {
	result := []string{}
	hosts := append(strings.Split(envar.GetStr("REPORT_REST_HOSTS", "localhost,127.0.0.1"), ","), runner.Hosts...)
	for _, host := range hosts {
		if host = strings.ToLower(strings.TrimSpace(host)); host != "" {
			result = append(result, host)
		}
	}

	return result
}

/**
* restRows: Una API llamada desde el servidor, solo a un host permitido, con el JWT de quien ejecuta
* @param source et.Json, runner Runner, vars et.Json
* @return []et.Json, error
**/
func restRows(source et.Json, runner Runner, vars et.Json) ([]et.Json, error) {
	// En la URL cada valor va codificado; en encabezados y cuerpo, tal cual
	escaped := et.Json{}
	for key, value := range vars {
		text := ""
		if value != nil {
			text = fmt.Sprintf("%v", value)
		}
		escaped[key] = url.QueryEscape(text)
	}
	link := jsql.Bind(et.Json{"url": source.Str("url")}, escaped).Str("url")
	bound := jsql.Bind(et.Json{"headers": source.Json("headers"), "body": source["body"]}, vars)
	parsed, err := restUrl(link)
	if err != nil {
		return nil, err
	}

	host := strings.ToLower(parsed.Hostname())
	if !slices.Contains(allowedHosts(runner), host) {
		return nil, fmt.Errorf(MSG_HOST_NOT_ALLOWED, host)
	}

	method := source.ValStr("GET", "method")
	var body io.Reader
	if method == http.MethodPost && bound["body"] != nil {
		raw, err := json.Marshal(bound["body"])
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}

	request, err := http.NewRequest(method, parsed.String(), body)
	if err != nil {
		return nil, err
	}
	for key, value := range bound.Json("headers") {
		request.Header.Set(key, fmt.Sprintf("%v", value))
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range runner.Headers {
		request.Header.Set(key, value)
	}
	if runner.Auth != "" {
		request.Header.Set("Authorization", runner.Auth)
	}

	client := &http.Client{Timeout: restTimeout}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(response.Body, MaxRestBody))
	if err != nil {
		return nil, err
	}

	if response.StatusCode >= 300 {
		return nil, fmt.Errorf(MSG_REST_STATUS, response.StatusCode)
	}

	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("%s", MSG_REST_NOT_JSON)
	}

	path := strings.TrimSpace(source.Str("path"))
	if path == "" {
		return rowsOf(decoded), nil
	}

	wrapped := et.Json{"value": decoded}
	keys := append([]string{"value"}, strings.Split(path, ".")...)
	return rowsOf(wrapped.ValAny(nil, keys...)), nil
}

/**
* rowsOf: Un valor como filas: un arreglo de objetos tal cual (un escalar va como {value}), un objeto como una fila
* @param value any
* @return []et.Json
**/
func rowsOf(value any) []et.Json {
	switch v := value.(type) {
	case nil:
		return []et.Json{}
	case []et.Json:
		return v
	case []any:
		result := make([]et.Json, 0, len(v))
		for _, item := range v {
			switch row := item.(type) {
			case map[string]any:
				result = append(result, et.Json(row))
			case et.Json:
				result = append(result, row)
			default:
				result = append(result, et.Json{"value": row})
			}
		}
		return result
	case map[string]any:
		return []et.Json{et.Json(v)}
	case et.Json:
		return []et.Json{v}
	}

	return []et.Json{{"value": value}}
}
