package sqlite

import (
	"fmt"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

/**
* sqliteType: Maps an et.TypeData to the corresponding SQLite column type.
* @param tp et.TypeData
* @return string
**/
func sqliteType(tp et.TypeData) string {
	switch tp {
	case et.BYTE:
		return "BLOB"
	case et.INT, et.BOOL:
		return "INTEGER"
	case et.FLOAT:
		return "REAL"
	case et.CURRENCY:
		return "NUMERIC"
	case et.KEY, et.TEXT, et.MEMO, et.DATETIME:
		return "TEXT"
	case et.JSON, et.ARRAY, et.ARRAY_JSON, et.ARRAY_STRING, et.ARRAY_INT, et.ARRAY_FLOAT, et.ARRAY_BOOL, et.ARRAY_DATETIME, et.VAL_BETWEEN:
		// SQLite has no arrays: they are stored as JSON text
		return "TEXT"
	default: // ANY
		return "TEXT"
	}
}

/**
* sqliteDefault: Returns the SQL DEFAULT expression for a given TypeData and value.
* @param tp et.TypeData, val any
* @return string
**/
func sqliteDefault(tp et.TypeData, val any) string {
	if val == nil || val == "" {
		return "NULL"
	}
	switch tp {
	case et.INT, et.FLOAT, et.CURRENCY:
		if n, ok := jsql.NumberLiteral(val); ok {
			return n
		}
		return sqliteQuoteString(val)
	case et.BOOL:
		return sqliteBoolDefault(val)
	case et.JSON:
		return "'{}'"
	case et.ARRAY, et.ARRAY_JSON, et.ARRAY_STRING, et.ARRAY_INT, et.ARRAY_FLOAT, et.ARRAY_BOOL, et.ARRAY_DATETIME:
		return "'[]'"
	case et.DATETIME:
		return "CURRENT_TIMESTAMP"
	default:
		return sqliteQuoteString(val)
	}
}

/**
* sqliteBoolDefault: A BOOL default: a bool, a number or the words true/false as they are; anything else quoted.
* @param val any
* @return string
**/
func sqliteBoolDefault(val any) string {
	switch v := val.(type) {
	case bool:
		return fmt.Sprintf("%v", v)
	case string:
		if strings.EqualFold(v, "true") || strings.EqualFold(v, "false") {
			return v
		}
	}
	if n, ok := jsql.NumberLiteral(val); ok {
		return n
	}
	return sqliteQuoteString(val)
}
