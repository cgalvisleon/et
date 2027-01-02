package jsql

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/timezone"
)

/**
* sqlParse: Replaces $N positional placeholders in sql with their quoted argument values.
* @param sql string
* @param args ...any
* @return string
**/
func sqlParse(sql string, args ...any) string {
	if len(args) == 0 {
		return sql
	}
	// One pass over whole placeholders: $10 is never read as $1 followed by 0, and a "$2" inside
	// an already substituted value is not replaced again.
	return placeholder.ReplaceAllStringFunc(sql, func(match string) string {
		n, err := strconv.Atoi(match[1:])
		if err != nil || n < 1 || n > len(args) {
			return match
		}
		return fmt.Sprintf(`%v`, Quoted(args[n-1]))
	})
}

var placeholder = regexp.MustCompile(`\$\d+`)

/**
* sqlParseFor: sqlParse in the dialect of a driver: MySQL also escapes the backslash of text values (its literals
* read \ as an escape), every other engine doubles the single quote only.
* @param driver, sql string, args ...any
* @return string
**/
func sqlParseFor(driver, sql string, args ...any) string {
	if driver != DriverMysql || len(args) == 0 {
		return sqlParse(sql, args...)
	}
	escaped := make([]any, len(args))
	for i, arg := range args {
		escaped[i] = mysqlArg(arg)
	}
	return sqlParse(sql, escaped...)
}

// rawLiteral: a value already written as a SQL literal, which quoted leaves as it is
type rawLiteral string

/**
* mysqlArg: A text argument (or a pointer to one) as a MySQL literal, with \ and ' escaped; other values unchanged.
* @param arg any
* @return any
**/
func mysqlArg(arg any) any {
	switch v := arg.(type) {
	case string:
		return rawLiteral(mysqlText(v))
	case *string:
		if v != nil {
			return rawLiteral(mysqlText(*v))
		}
	}
	return arg
}

/**
* mysqlText: s as a MySQL string literal: \ and ' escaped.
* @param s string
* @return string
**/
func mysqlText(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

/**
* mysqlIdent: name as a MySQL identifier between backticks (a backtick inside is doubled).
* @param name string
* @return string
**/
func mysqlIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

/**
* numberLiteral: A numeric value as SQL text: Go numbers as %v, json.Number and text only when they parse as a
* finite number. Anything else (lists, objects, words) is not a number.
* @param val any
* @return string, bool
**/
func numberLiteral(val any) (string, bool) {
	switch v := val.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprintf("%v", v), true
	case json.Number:
		return numericText(v.String())
	case string:
		return numericText(v)
	}
	return "", false
}

/**
* numericText: s when it is a finite decimal number (no NaN, Inf nor hex).
* @param s string
* @return string, bool
**/
func numericText(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !numericPattern.MatchString(s) {
		return "", false
	}
	if _, err := strconv.ParseFloat(s, 64); err != nil {
		return "", false
	}
	return s, true
}

var numericPattern = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// fieldRefPattern: a column of a query as an aggregate may name it: name, alias.name or *
var fieldRefPattern = regexp.MustCompile(`^(\*|([A-Za-z0-9_]+\.)?([A-Za-z0-9_]+|\*))$`)

/**
* isFieldRef: Whether s is a plain field reference (name, alias.name or *), the only text an aggregate value takes.
* @param s string
* @return bool
**/
func isFieldRef(s string) bool {
	return fieldRefPattern.MatchString(strings.TrimSpace(s))
}

// attribPathPattern: an attribute as a query may name it: name or a path a->b
var attribPathPattern = regexp.MustCompile(`^[A-Za-z0-9_]+(->[A-Za-z0-9_]+)*$`)

/**
* isAttribPath: Whether s is a plain attribute name or path (a, a->b), safe to write as is.
* @param s string
* @return bool
**/
func isAttribPath(s string) bool {
	return attribPathPattern.MatchString(s)
}

// identPattern: a name the DDL writes as is (schema, table, column, index)
var identPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// literalPattern: a SQL string literal ('…' with ” or \ escapes)
var literalPattern = regexp.MustCompile(`'(?:[^'\\]|''|\\.)*'`)

// secretMask: what ToJson and the scripts' getParams show instead of a password
const secretMask = "***"

// secretKeys: the connection params that are never shown
var secretKeys = []string{"password", "token", "secret"}

/**
* maskSecrets: A copy of connection params with the password (and token or secret) replaced by secretMask.
* @param params et.Json
* @return et.Json
**/
func maskSecrets(params et.Json) et.Json {
	result := params.Clone()
	for _, key := range secretKeys {
		if value, ok := result[key]; ok && value != nil && value != "" {
			result[key] = secretMask
		}
	}
	return result
}

/**
* debugSQL: Logs generated SQL; with DB_DEBUG_VALUES=false its text literals are replaced by '?'.
* @param label, sql string
**/
func debugSQL(label, sql string) {
	if !debugValues() {
		sql = redactSQL(sql)
	}
	logs.Debug(label, sql)
}

/**
* redactSQL: sql with each text literal replaced by '?'.
* @param sql string
* @return string
**/
func redactSQL(sql string) string {
	return literalPattern.ReplaceAllString(sql, "'?'")
}

/**
* debugValues: Whether the debug log may show values (DB_DEBUG_VALUES, true by default).
* @return bool
**/
func debugValues() bool {
	return envar.GetBool("DB_DEBUG_VALUES", true)
}

/**
* quoted: Returns val formatted as a SQL literal (quoted string, bare number, NULL, etc.).
* Pointers are dereferenced (nil is NULL); anything else goes as its JSON text, quoted.
* @param val any
* @return any
**/
func quoted(val any) any {
	format := `'%v'`
	switch v := val.(type) {
	case rawLiteral:
		return string(v)
	case string:
		return fmt.Sprintf(format, EscapeSQLString(v))
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, bool:
		return v
	case time.Time:
		return fmt.Sprintf(format, inZone(v).Format("2006-01-02 15:04:05"))
	case []uint8:
		return fmt.Sprintf("'\\x%s'", hex.EncodeToString(v))
	case nil:
		return "NULL"
	}

	rv := reflect.ValueOf(val)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return "NULL"
		}
		return quoted(rv.Elem().Interface())
	}

	str, err := JsonString(val)
	if err != nil {
		logs.Errorf("Quote, type:%v, value:%v, error marshalling: %v", reflect.TypeOf(val), val, err)
		return "NULL"
	}
	return fmt.Sprintf(format, EscapeSQLString(str))
}

/**
* escapeSQLString: Escapes single quotes in s by doubling them (standard SQL
* string-literal escaping), so a value can be safely embedded between the
* surrounding '...' produced by Quoted.
* @param s string
* @return string
**/
func escapeSQLString(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

/**
* jsonString: Serializes val as compact JSON without HTML escaping, so characters
* such as <, > and & are stored as-is instead of \u003c, \u003e and \u0026.
* The result still needs EscapeSQLString before being embedded in a SQL literal.
* @param val any
* @return string, error
**/
func jsonString(val any) (string, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(val); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

/**
* rowsToItems: Scans all rows from a *sql.Rows result set into an et.Items collection.
* @param rows *sql.Rows
* @return et.Items
**/
func rowsToItems(rows *sql.Rows) et.Items {
	defer rows.Close()

	result := et.Items{Result: []et.Json{}}
	append := func(item et.Json) {
		result.Add(item)
	}

	// Every result set is read: MySQL and SQL Server run a command as a batch (DML followed by the
	// SELECT that stands in for RETURNING), whose rows come in a later result set.
	for {
		zoneless := zonelessColumns(rows)
		for rows.Next() {
			var item et.Json
			item.ScanRows(rows)
			readInZone(item, zoneless)

			if len(item) == 1 {
				for _, v := range item {
					switch val := v.(type) {
					case et.Json:
						append(val)
					case map[string]interface{}:
						append(et.Json(val))
					default:
						append(item)
					}
				}
			} else {
				append(item)
			}
		}
		if !rows.NextResultSet() {
			break
		}
	}

	return result
}

/**
* argWithAs: Returns an array with the argument and its alias.
* @param arg string
* @return []string, bool
**/
func argWithAs(arg string) ([]string, bool) {
	pattern := regexp.MustCompile(`^([A-Za-z0-9_.>-]+):([A-Za-z0-9_]+)$`) // field:as, or schema.field:as
	ok := pattern.MatchString(arg)
	if ok {
		matches := pattern.FindStringSubmatch(arg)
		if len(matches) == 3 {
			return []string{matches[1], matches[2]}, true
		}
	}
	return []string{arg}, false
}

/**
* argWithSchema: Returns an array with the argument and its schema.
* @param arg string
* @return []string, bool
**/
func argWithSchema(arg string) ([]string, bool) {
	pattern := regexp.MustCompile(`^([A-Za-z0-9_>-]+)\.([A-Za-z0-9_]+)$`) // schema.table
	ok := pattern.MatchString(arg)
	if ok {
		matches := pattern.FindStringSubmatch(arg)
		if len(matches) == 3 {
			return []string{matches[1], matches[2]}, true
		}
	}
	return []string{arg}, false
}

/**
* addAuditLog: Appends an entry {created_at, user_id, action} to auditLog (created when nil).
* @param auditLog []et.Json, userId string, action string
* @return []et.Json
**/
func addAuditLog(auditLog []et.Json, userId string, action string) []et.Json {
	if auditLog == nil {
		auditLog = make([]et.Json, 0)
	}

	now := timezone.Now()
	auditLog = append(auditLog, et.Json{
		"created_at": now,
		"user_id":    userId,
		"action":     action,
	})
	maxAuditLog := envar.GetInt("MAX_AUDIT_LOG", 1000)
	if len(auditLog) > maxAuditLog {
		auditLog = auditLog[len(auditLog)-maxAuditLog:]
	}
	return auditLog
}

var variable = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)*)\s*\}\}`)

/**
* Bind: Applies vars to the {{name}} variables of a json (a jsql query, a command…): a string that is only "{{name}}"
* takes the value as is (number, list, object); inside a longer text it is replaced by its text. In a list, a variable
* whose value is a list is expanded. A name with dots is a path in vars ({{user.id}}). Unknown variables are left as
* they are. Values stay values (jsql sends them as parameters): do not bind raw SQL text with it
* @param source, vars et.Json
* @return et.Json
**/
func Bind(source, vars et.Json) et.Json {
	result, ok := bindValue(source, vars).(et.Json)
	if !ok {
		return et.Json{}
	}
	return result
}

/**
* bindValue: Bind over any value of a json (object, list, text or other)
* @param value any, vars et.Json
* @return any
**/
func bindValue(value any, vars et.Json) any {
	switch v := value.(type) {
	case et.Json:
		result := et.Json{}
		for key, item := range v {
			result[key] = bindValue(item, vars)
		}
		return result
	case map[string]any:
		return bindValue(et.Json(v), vars)
	case []et.Json:
		result := make([]any, 0, len(v))
		for _, item := range v {
			result = append(result, bindValue(item, vars))
		}
		return result
	case []any:
		result := make([]any, 0, len(v))
		for _, item := range v {
			bound := bindValue(item, vars)
			list, isList := bound.([]any)
			if isList && isVariable(item) {
				result = append(result, list...)
				continue
			}
			result = append(result, bound)
		}
		return result
	case string:
		return bindText(v, vars)
	default:
		return v
	}
}

/**
* bindText: A text with variables: only "{{name}}" gives the value as is; otherwise each one is replaced by its text
* @param text string, vars et.Json
* @return any
**/
func bindText(text string, vars et.Json) any {
	if isVariable(text) {
		name := variable.FindStringSubmatch(text)[1]
		val, ok := varOf(vars, name)
		if !ok {
			return text
		}
		return val
	}

	return variable.ReplaceAllStringFunc(text, func(match string) string {
		name := variable.FindStringSubmatch(match)[1]
		val, ok := varOf(vars, name)
		if !ok {
			return match
		}
		return fmt.Sprintf("%v", val)
	})
}

/**
* varOf: The value of a variable; a name with dots is a path (user.id)
* @param vars et.Json, name string
* @return any, bool
**/
func varOf(vars et.Json, name string) (any, bool) {
	missing := &struct{}{}
	path := strings.Split(name, ".")
	val := vars.ValAny(missing, path...)
	if val == missing {
		return nil, false
	}
	return val, true
}

/**
* isVariable: Whether a value is only one variable ("{{name}}")
* @param value any
* @return bool
**/
func isVariable(value any) bool {
	text, ok := value.(string)
	return ok && text != "" && variable.FindString(text) == text
}

/**
* where: Returns a WHERE condition (field = value).
* @param field, value interface{}
* @return *et.Condition
**/
func where(field, value interface{}) *et.Condition {
	return et.Where(field, value)
}

/**
* and: Returns a AND condition (field = value).
* @param field, operator et.Operator, value interface{}
* @return *et.Condition
**/
func and(field interface{}, operator et.Operator, value interface{}) *et.Condition {
	return et.And(field, operator, value)
}

/**
* or: Returns a OR condition (field = value).
* @param field, operator et.Operator, value interface{}
* @return *et.Condition
**/
func or(field interface{}, operator et.Operator, value interface{}) *et.Condition {
	return et.Or(field, operator, value)
}

/**
* eq: Returns an equality condition (field = value).
* @param field string, value interface{}
* @return *et.Condition
**/
func eq(field string, value interface{}) *et.Condition {
	return et.Eq(field, value)
}

/**
* neg: Returns a not-equal condition (field <> value).
* @param field string, value interface{}
* @return *et.Condition
**/
func neg(field string, value interface{}) *et.Condition {
	return et.Neg(field, value)
}

/**
* less: Returns a less-than condition (field < value).
* @param field string, value interface{}
* @return *et.Condition
**/
func less(field string, value interface{}) *et.Condition {
	return et.Less(field, value)
}

/**
* lessEq: Returns a less-than-or-equal condition (field <= value).
* @param field string, value interface{}
* @return *et.Condition
**/
func lessEq(field string, value interface{}) *et.Condition {
	return et.LessEq(field, value)
}

/**
* more: Returns a greater-than condition (field > value).
* @param field string, value interface{}
* @return *et.Condition
**/
func more(field string, value interface{}) *et.Condition {
	return et.More(field, value)
}

/**
* moreEq: Returns a greater-than-or-equal condition (field >= value).
* @param field string, value interface{}
* @return *et.Condition
**/
func moreEq(field string, value interface{}) *et.Condition {
	return et.MoreEq(field, value)
}

/**
* like: Returns a case-insensitive pattern match condition (field ILIKE value).
* @param field string, value interface{}
* @return *et.Condition
**/
func like(field string, value interface{}) *et.Condition {
	return et.Like(field, value)
}

/**
* search: Returns a text search condition (the web syntax of et.ToSearch).
* @param field string, value interface{}
* @return *et.Condition
**/
func search(field string, value interface{}) *et.Condition {
	return et.Search(field, value)
}

/**
* in: Returns an inclusion condition (field IN (values...)).
* @param field string, value []interface{}
* @return *et.Condition
**/
func in(field string, value []interface{}) *et.Condition {
	return et.In(field, value)
}

/**
* notIn: Returns an exclusion condition (field NOT IN (values...)).
* @param field string, value []interface{}
* @return *et.Condition
**/
func notIn(field string, value []interface{}) *et.Condition {
	return et.NotIn(field, value)
}

/**
* is: Returns an IS condition (field IS value), typically used with NULL or booleans.
* @param field string, value interface{}
* @return *et.Condition
**/
func is(field string, value interface{}) *et.Condition {
	return et.Is(field, value)
}

/**
* isNot: Returns an IS NOT condition (field IS NOT value).
* @param field string, value interface{}
* @return *et.Condition
**/
func isNot(field string, value interface{}) *et.Condition {
	return et.IsNot(field, value)
}

/**
* null: Returns an IS NULL condition (field IS NULL).
* @param field string
* @return *et.Condition
**/
func null(field string) *et.Condition {
	return et.Null(field)
}

/**
* notNull: Returns an IS NOT NULL condition (field IS NOT NULL).
* @param field string
* @return *et.Condition
**/
func notNull(field string) *et.Condition {
	return et.NotNull(field)
}

/**
* between: Returns a range condition (field BETWEEN min AND max).
* @param field string, min any, max any
* @return *et.Condition
**/
func between(field string, min, max any) *et.Condition {
	return et.Between(field, min, max)
}

/**
* notBetween: Returns a negated range condition (field NOT BETWEEN min AND max).
* @param field string, min any, max any
* @return *et.Condition
**/
func notBetween(field string, min, max any) *et.Condition {
	return et.NotBetween(field, min, max)
}
