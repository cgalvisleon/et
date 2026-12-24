package report

import (
	"errors"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/robfig/cron/v3"
)

// Lo que los consumidores necesitan alrededor del motor sin depender de su dominio: revisar las fuentes que registran
// (jsql, sql), quién ejecuta un reporte, cuándo toca un envío programado y el envío por correo con el remitente que ponen

// jsqlQueryKeys: las claves de una consulta de et/jsql; cualquier otra (insert, define, drop…) cambia datos o estructura
var jsqlQueryKeys = []string{
	"from", "select", "selects", "hidden", "hiddens", "join", "left join", "left_join", "right join", "right_join",
	"full join", "full_join", "where", "and", "or", "group by", "group_by", "groups", "having", "havings",
	"order by", "order_by", "orders", "limit", "offset", "page",
}

// sqlVariable: un {{nombre}} en una consulta sql
var sqlVariable = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)

// Mail: un correo con el reporte adjunto
type Mail struct {
	To          string
	Subject     string
	Message     string
	Filename    string
	ContentType string
	Content     []byte
}

// Sender: envía un correo; lo pone el consumidor (su proveedor de correo)
type Sender func(mail Mail) error

/**
* JsqlQueryOk: Que un descriptor jsql sea una consulta (con from o select) y solo con claves de consulta
* @param query et.Json
* @return error
**/
func JsqlQueryOk(query et.Json) error {
	hasFrom := false
	for key := range query {
		lower := strings.ToLower(strings.TrimSpace(key))
		if !slices.Contains(jsqlQueryKeys, lower) {
			return fmt.Errorf(MSG_JSQL_READ_ONLY, key)
		}
		if lower == "from" || lower == "select" || lower == "selects" {
			hasFrom = true
		}
	}
	if !hasFrom {
		return errors.New(MSG_JSQL_FROM_REQUIRED)
	}

	return nil
}

/**
* BindSql: Una consulta sql con cada {{nombre}} reemplazado por su valor escapado (jsql.SQLParse con $N)
* @param query string, vars et.Json
* @return string
**/
func BindSql(query string, vars et.Json) string {
	args := []any{}
	positional := sqlVariable.ReplaceAllStringFunc(query, func(match string) string {
		name := sqlVariable.FindStringSubmatch(match)[1]
		args = append(args, vars[name])
		return fmt.Sprintf("$%d", len(args))
	})

	return jsql.SQLParse(positional, args...)
}

/**
* CanRun: Si un rol ejecuta una definición: access.roles vacío (todos), el rol está ahí o es uno de always (el admin)
* @param definition et.Json, roleId string, always ...string
* @return bool
**/
func CanRun(definition et.Json, roleId string, always ...string) bool {
	roles := definition.Json("access").ArrayStr("roles")
	if len(roles) == 0 || slices.Contains(always, roleId) {
		return true
	}

	return slices.Contains(roles, roleId)
}

/**
* Due: Si un cron de 5 campos cae en el minuto dado
* @param spec string, minute time.Time
* @return bool
**/
func Due(spec string, minute time.Time) bool {
	schedule, err := cron.ParseStandard(spec)
	if err != nil {
		return false
	}

	before := minute.Add(-time.Second)
	return schedule.Next(before).Equal(minute)
}

/**
* Send: Exporta una definición y la envía, adjunta, a cada correo de to con sender; sin asunto, el nombre del reporte
* @param definition, report et.Json, runner Runner, input et.Json, format string, to []string, subject, message string, sender Sender
* @return et.Item {sent, filename, errors, truncated}, error
**/
func Send(definition, report et.Json, runner Runner, input et.Json, format string, to []string, subject, message string, sender Sender) (et.Item, error) {
	if sender == nil {
		return et.Item{}, errors.New(MSG_SENDER_REQUIRED)
	}
	if err := EmailsOk(to); err != nil {
		return et.Item{}, err
	}

	file, data, _, err := ExportFile(definition, report, runner, input, format)
	if err != nil {
		return et.Item{}, err
	}

	name := report.Str("name")
	if strings.TrimSpace(subject) == "" {
		subject = name
	}
	if strings.TrimSpace(message) == "" {
		message = "<p>" + html.EscapeString(name) + "</p>"
	}

	filename := FileName(report, format)
	sent := 0
	for _, address := range to {
		mail := Mail{
			To:          address,
			Subject:     subject,
			Message:     message,
			Filename:    filename,
			ContentType: ContentType(format),
			Content:     file,
		}
		if err := sender(mail); err != nil {
			return et.Item{}, fmt.Errorf(MSG_SEND_FAILED, address, err.Error())
		}
		sent++
	}

	result := et.Json{
		"sent":      sent,
		"filename":  filename,
		"errors":    data.Result["errors"],
		"truncated": data.Result["truncated"],
	}
	return et.Item{Ok: true, Result: result}, nil
}
