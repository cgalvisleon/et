package jsql

import (
	"database/sql"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/timezone"
)

// zonelessTypes: the column types that keep a date without its zone, as each driver names them
var zonelessTypes = map[string]bool{
	"TIMESTAMP":     true, // PostgreSQL
	"DATE":          true,
	"DATETIME":      true, // SQL Server and SQLite
	"DATETIME2":     true, // SQL Server
	"SMALLDATETIME": true, // SQL Server
	"TIMESTAMPDTY":  true, // Oracle
}

/**
* inZone: The time in the zone of et (TIMEZONE), the one in which a column without zone keeps its dates.
* @param t time.Time
* @return time.Time
**/
func inZone(t time.Time) time.Time {
	// The zero time would fall in the year 0, which no database accepts
	if t.IsZero() {
		return t
	}
	return t.In(timezone.Location())
}

/**
* parseTime: A text as a time in the zone of et; without a zone, the text is already in it.
* @param layouts []string, value string
* @return time.Time, bool
**/
func parseTime(layouts []string, value string) (time.Time, bool) {
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, value, timezone.Location()); err == nil {
			return inZone(t), true
		}
	}
	return time.Time{}, false
}

/**
* zonelessColumns: The columns of a result that keep a date without its zone.
* @param rows *sql.Rows
* @return []string
**/
func zonelessColumns(rows *sql.Rows) []string {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil
	}
	result := []string{}
	for _, tp := range types {
		name := strings.ToUpper(tp.DatabaseTypeName())
		if zonelessTypes[name] {
			result = append(result, tp.Name())
		}
	}
	return result
}

/**
* readInZone: Gives the zone of et to the dates of a row that came without one (the driver marks them as UTC).
* @param item et.Json, columns []string
**/
func readInZone(item et.Json, columns []string) {
	for _, name := range columns {
		t, ok := item[name].(time.Time)
		if !ok || t.IsZero() {
			continue
		}
		// SQLite reads the zone when the text has it: that one is right
		if _, offset := t.Zone(); offset != 0 {
			continue
		}
		item[name] = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), timezone.Location())
	}
}

/**
* zonedValue: A text with zone (RFC 3339) as a time, and those of a list or a range; anything else as it is.
* @param value any
* @return any
**/
func zonedValue(value any) any {
	switch v := value.(type) {
	case string:
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return inZone(t)
		}
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = zonedValue(item)
		}
		return result
	case []string:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = zonedValue(item)
		}
		return result
	case et.BetweenValue:
		v.Min = zonedValue(v.Min)
		v.Max = zonedValue(v.Max)
		return v
	}
	return value
}

/**
* zonedRow: Turns the texts with zone of the DATETIME columns of a row into times: the database would ignore their zone.
* @param model *Model, row et.Json
**/
func zonedRow(model *Model, row et.Json) {
	if model == nil {
		return
	}
	for _, column := range model.Columns {
		if column.TypeColumn != COLUMN || column.TypeData != et.DATETIME {
			continue
		}
		if value, ok := row[column.Name]; ok {
			row[column.Name] = zonedValue(value)
		}
	}
}

/**
* zonedConditions: The conditions with the texts with zone compared with a DATETIME column as times; the given ones do not change.
* @param query *Query, conditions []*et.Condition
* @return []*et.Condition
**/
func zonedConditions(query *Query, conditions []*et.Condition) []*et.Condition {
	result := make([]*et.Condition, len(conditions))
	for i, cond := range conditions {
		result[i] = cond
		if cond == nil || cond.Value.Type == et.FIELD {
			continue
		}
		field, ok := query.getField(cond.Field.String())
		if !ok || field.TypeColumn != COLUMN || field.TypeData != et.DATETIME {
			continue
		}
		copied := *cond
		copied.Value = et.NewValue(zonedValue(cond.Value.Value))
		result[i] = &copied
	}
	return result
}

/**
* withZonedConditions: Leaves the conditions of the query ready for its SQL (zonedConditions) and returns how to restore them.
* @return func()
**/
func (s *Query) withZonedConditions() func() {
	conditions, havings := s.Conditions, s.Havings
	joins := make([][]*et.Condition, len(s.Joins))
	s.Conditions = zonedConditions(s, conditions)
	s.Havings = zonedConditions(s, havings)
	for i, join := range s.Joins {
		joins[i] = join.Condition
		join.Condition = zonedConditions(s, join.Condition)
	}

	return func() {
		s.Conditions, s.Havings = conditions, havings
		for i, join := range s.Joins {
			join.Condition = joins[i]
		}
	}
}
