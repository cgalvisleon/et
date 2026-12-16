package sqlite

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/strs"
)

/**
* sqliteFromRef: Returns the table reference for FROM/JOIN clauses: the From Table (schema_name).
* @param f *jsql.From
* @return string
**/
func sqliteFromRef(f *jsql.From) string {
	return f.Table
}

/**
* sqliteJoinKeyword: Maps a JoinType to its SQL keyword.
* @param tp jsql.JoinType
* @return string
**/
func sqliteJoinKeyword(tp jsql.JoinType) string {
	switch tp {
	case jsql.LEFT_JOIN:
		return "LEFT JOIN"
	case jsql.RIGHT_JOIN:
		return "RIGHT JOIN"
	case jsql.FULL_JOIN:
		return "FULL JOIN"
	default:
		return "INNER JOIN"
	}
}

/**
* sqliteJsonPath: Builds a safe expression for a field that did not resolve against the model:
* identifiers are reduced to letters, digits, "_" and "."; a '->' path becomes json_extract with
* quoted keys.
* @param field string
* @return string
**/
func sqliteJsonPath(field string) string {
	parts := strings.Split(field, "->")
	root := sanitizeQualifiedIdent(parts[0])
	if len(parts) == 1 || root == "" {
		return root
	}
	return fmt.Sprintf("json_extract(%s, %s)", root, sqlitePath(parts[1:]))
}

/**
* sqliteFieldExpr: Resolves a logical field name to a SQL expression, prefixing
* unqualified names with alias and expanding '->' JSON paths.
* @param field *jsql.Field, useSource bool
* @return string
**/
func sqliteFieldExpr(field *jsql.Field, useSource bool) string {
	if field == nil {
		return ""
	}
	if field.From == nil {
		return ""
	}
	alias := field.From.As
	if field.TypeColumn == jsql.COLUMN {
		if alias == "" {
			return field.Name
		}
		return fmt.Sprintf("%s.%s", alias, field.Name)
	} else if field.TypeColumn == jsql.ATTRIB {
		// A joined model keeps its attributes in its source field even when the first from has none
		if useSource || (field.From.Model != nil && field.From.Model.SourceField != "") {
			sourceField := jsql.SOURCE
			if field.From.Model != nil && field.From.Model.SourceField != "" {
				sourceField = field.From.Model.SourceField
			}
			src := sourceField
			if alias != "" {
				src = alias + "." + sourceField
			}
			path := fmt.Sprintf("json_extract(%s, %s)", src, sqlitePath(strings.Split(field.Name, "->")))
			if cast := sqliteAttribCast(field.TypeData); cast != "" {
				return fmt.Sprintf("CAST(%s AS %s)", path, cast)
			}
			return path
		} else {
			name := field.Name
			if !jsql.IsAttribPath(name) {
				name = sqliteIdent(name)
			}
			if alias == "" {
				return name
			}
			return fmt.Sprintf("%s.%s", alias, name)
		}
	}
	return ""
}

/**
* findField: Returns the Field for field if it is an explicitly-defined field in
* the query.
* @param query *jsql.Query, field string
* @return *jsql.Field, bool
**/
func findField(query *jsql.Query, field string) (*jsql.Field, bool) {
	if query == nil {
		return nil, false
	}
	result, ok := query.GetField(field)
	if !ok {
		return nil, false
	}
	return result, true
}

/**
* sqliteInValues: Formats a Go slice as a comma-separated SQL IN-list.
* @param val any
* @return string
**/
func sqliteInValues(val any) string {
	rv := reflect.ValueOf(val)
	if !rv.IsValid() || (rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array) {
		return Quoted(et.NewValue(val))
	}
	parts := make([]string, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		parts[i] = Quoted(et.NewValue(rv.Index(i).Interface()))
	}
	return strings.Join(parts, ", ")
}

/**
* sqliteAggExpr: Renders an aggregate field (count, sum, avg, min, max) as a SQL expression.
* @param fld *jsql.Field
* @return string, bool
**/
func sqliteAggExpr(fld *jsql.Field) (string, bool) {
	if fld.Agg == nil || (fld.TypeColumn != jsql.COLUMN && fld.TypeColumn != jsql.ATTRIB) {
		return "", false
	}
	expr := sqliteFieldExpr(fld, true)
	if expr == "" {
		return "", false
	}
	switch fld.Agg.Function {
	case et.COUNT:
		return fmt.Sprintf("COUNT(%s)", expr), true
	case et.SUM:
		return fmt.Sprintf("COALESCE(SUM(%s), 0)", expr), true
	case et.AVG:
		return fmt.Sprintf("AVG(%s)", expr), true
	case et.MIN:
		return fmt.Sprintf("MIN(%s)", expr), true
	case et.MAX:
		return fmt.Sprintf("MAX(%s)", expr), true
	}
	return "", false
}

/**
* sqliteJoinColumnRef: In a JOIN ON condition, resolves a string value "alias.field" that names
* a field of the query origins as a column reference instead of a literal.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, val et.Value
* @return string, bool
**/
func sqliteJoinColumnRef(getField func(string) (*jsql.Field, bool), useSourceField bool, val et.Value) (string, bool) {
	str, ok := val.Value.(string)
	if !ok || !strings.Contains(str, ".") {
		return "", false
	}
	def, ok := et.ToField(str)
	if !ok || def.Source == "" || def.Agg != nil {
		return "", false
	}
	fld, ok := getField(str)
	if !ok || fld.From == nil || (fld.From.As != def.Source && fld.From.Name != def.Source) {
		return "", false
	}
	expr := sqliteFieldExpr(fld, useSourceField)
	return expr, expr != ""
}

/**
* sqliteFieldValueRef: Resolves a FIELD value (an et.Field, from {"field": "name"} in a JSON condition) as the column or
* aggregate expression of the query it names. Only fields of the query origins resolve: the name never goes to the SQL.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, val et.Value
* @return string, bool
**/
func sqliteFieldValueRef(getField func(string) (*jsql.Field, bool), useSourceField bool, val et.Value) (string, bool) {
	ref, ok := val.Value.(et.Field)
	if !ok {
		return "", false
	}
	fld, ok := getField(ref.Str())
	if !ok || fld.From == nil {
		return "", false
	}
	if fld.Agg != nil {
		return sqliteAggExpr(fld)
	}
	expr := sqliteFieldExpr(fld, useSourceField)
	return expr, expr != ""
}

/**
* sqliteCondExpr: Renders a single Condition as a SQL fragment using alias to
* qualify the field.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, cond *et.Condition, alias string, isJoin bool
* @return string
**/
func sqliteCondExpr(getField func(string) (*jsql.Field, bool), useSourceField bool, cond *et.Condition, alias string, isJoin bool) string {
	if cond.Operator == et.SEARCH {
		return sqliteSearchExpr(getField, useSourceField, cond)
	}
	var fieldExpr string
	if fld, ok := getField(cond.Field.String()); ok && fld.Agg != nil {
		fieldExpr, _ = sqliteAggExpr(fld)
	} else if ok {
		fieldExpr = sqliteFieldExpr(fld, useSourceField)
	}
	if fieldExpr == "" {
		f := sqliteJsonPath(cond.Field.String())
		if f == "" {
			return ""
		}
		if alias != "" && !strings.Contains(f, ".") {
			f = fmt.Sprintf("%s.%s", alias, f)
		}
		fieldExpr = f
	}
	// A FIELD value is a column (or an aggregate) of the query; one that does not resolve never matches
	fieldRef, isRef := "", cond.Value.Type == et.FIELD
	if isRef {
		var ok bool
		if fieldRef, ok = sqliteFieldValueRef(getField, useSourceField, cond.Value); !ok {
			return "1 = 0"
		}
	}

	value := func() string {
		if isRef {
			return fieldRef
		}
		if isJoin {
			if ref, ok := sqliteJoinColumnRef(getField, useSourceField, cond.Value); ok {
				return ref
			}
		}
		return Quoted(cond.Value)
	}

	switch cond.Operator {
	case et.NULL:
		return fmt.Sprintf("%s IS NULL", fieldExpr)
	case et.NOT_NULL:
		return fmt.Sprintf("%s IS NOT NULL", fieldExpr)
	case et.IN:
		return fmt.Sprintf("%s IN (%s)", fieldExpr, sqliteInValues(cond.Value.Value))
	case et.NOT_IN:
		return fmt.Sprintf("%s NOT IN (%s)", fieldExpr, sqliteInValues(cond.Value.Value))
	case et.BETWEEN, et.NOT_BETWEEN:
		bv, ok := et.ToBetween(cond.Value.Value)
		if !ok {
			return "1 = 0"
		}
		op := "BETWEEN"
		if cond.Operator == et.NOT_BETWEEN {
			op = "NOT BETWEEN"
		}
		return fmt.Sprintf("%s %s %s AND %s", fieldExpr, op, Quoted(et.NewValue(bv.Min)), Quoted(et.NewValue(bv.Max)))
	case et.LIKE:
		return fmt.Sprintf("%s LIKE %s", fieldExpr, value())
	case et.IS:
		return fmt.Sprintf("%s IS %s", fieldExpr, value())
	case et.IS_NOT:
		return fmt.Sprintf("%s IS NOT %s", fieldExpr, value())
	case et.NEG:
		return fmt.Sprintf("%s != %s", fieldExpr, value())
	case et.LESS:
		return fmt.Sprintf("%s < %s", fieldExpr, value())
	case et.LESS_EQ:
		return fmt.Sprintf("%s <= %s", fieldExpr, value())
	case et.MORE:
		return fmt.Sprintf("%s > %s", fieldExpr, value())
	case et.MORE_EQ:
		return fmt.Sprintf("%s >= %s", fieldExpr, value())
	default:
		return fmt.Sprintf("%s = %s", fieldExpr, value())
	}
}

/**
* sqliteCondsSQL: Renders a Condition slice as a SQL clause body joined by AND/OR
* connectors.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string
* @return string
**/
func sqliteCondsSQL(getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string) string {
	return sqliteConds(getField, useSourceField, conds, alias, false)
}

/**
* sqliteJoinCondsSQL: Renders the ON conditions of a JOIN; "alias.field" string values are column references.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string
* @return string
**/
func sqliteJoinCondsSQL(getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string) string {
	return sqliteConds(getField, useSourceField, conds, alias, true)
}

/**
* sqliteConds: Renders a Condition slice as a SQL clause body joined by AND/OR connectors.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string, isJoin bool
* @return string
**/
func sqliteConds(getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string, isJoin bool) string {
	var parts []string
	first := true
	for _, cond := range conds {
		expr := sqliteCondExpr(getField, useSourceField, cond, alias, isJoin)
		if expr == "" {
			continue
		}
		if first || cond.Connector == et.NaC {
			parts = append(parts, expr)
			first = false
		} else if cond.Connector == et.OR {
			parts = append(parts, "OR "+expr)
		} else {
			parts = append(parts, "AND "+expr)
		}
	}
	return strings.Join(parts, "\n  ")
}

/**
* sqliteSelectExpr: Resolves an explicit field name from query.Selects into a SQL
* expression. Detects ATTRIB columns and emits the appropriate _source extraction.
* @param query *jsql.Query, field string
* @return string, bool
**/
func sqliteSelectExpr(query *jsql.Query, field string) (string, bool) {
	fld, ok := findField(query, field)
	if !ok {
		return "", false
	}
	alias := fld.From.As
	if alias == fld.From.Table {
		alias = ""
	}
	if fld.Agg != nil {
		expr, ok := sqliteAggExpr(fld)
		if !ok {
			return "", false
		}
		if query.UseSourceField {
			return fmt.Sprintf("%s, %s", sqliteQuoteKey(fld.As), expr), true
		}
		return fmt.Sprintf("%s AS %s", expr, fld.As), true
	}
	if fld.TypeColumn == jsql.COLUMN {
		if query.UseSourceField {
			expr := fld.Name
			expr = strs.Append(alias, expr, ".")
			return fmt.Sprintf("%s, %s", sqliteQuoteKey(fld.As), sqliteColumnJson(expr, fld.TypeData)), true
		} else {
			expr := fld.Name
			if expr != fld.As {
				expr = strs.Append(expr, fld.As, " AS ")
			}
			expr = strs.Append(alias, expr, ".")
			return expr, true
		}
	}
	if fld.TypeColumn == jsql.ATTRIB {
		sourceField := jsql.SOURCE
		if fld.From.Model != nil && fld.From.Model.SourceField != "" {
			sourceField = fld.From.Model.SourceField
		}
		src := strs.Append(alias, sourceField, ".")
		path := sqlitePath(strings.Split(fld.Name, "->"))
		if !query.UseSourceField {
			return fmt.Sprintf("json_extract(%s, %s) AS %s", src, path, fld.As), true
		}
		return fmt.Sprintf("%s, json(%s -> %s)", sqliteQuoteKey(fld.As), src, path), true
	}
	if fld.TypeColumn == jsql.DETAIL {
		if fld.From == nil {
			return "", false
		}
		if fld.From.Model == nil {
			return "", false
		}
		detail, ok := fld.From.Model.Details[fld.Name]
		if !ok {
			return "", false
		}
		query.Details[fld.Name] = &jsql.QueryDetail{
			To:     detail.To,
			Keys:   detail.Keys,
			Select: detail.Select,
			Page:   fld.Page,
			Rows:   detail.Rows,
		}
	} else if fld.TypeColumn == jsql.MASTER {
		if fld.From == nil {
			return "", false
		}
		if fld.From.Model == nil {
			return "", false
		}
		master, ok := fld.From.Model.Masters[fld.Name]
		if !ok {
			return "", false
		}
		query.Masters[fld.Name] = &jsql.QueryDetail{
			To:     master.To,
			Bridge: master.Bridge,
			ToKeys: master.ToKeys,
			Keys:   master.Keys,
			Select: master.Select,
			Page:   fld.Page,
			Rows:   masterRows(master, query.MaxRows),
		}
	} else if fld.TypeColumn == jsql.ROLLUP {
		if fld.From == nil {
			return "", false
		}
		if fld.From.Model == nil {
			return "", false
		}
		rollup, ok := fld.From.Model.Rollups[fld.Name]
		if !ok {
			return "", false
		}
		query.Rollups[fld.Name] = rollup.QueryRollups()
	} else if fld.TypeColumn == jsql.CALC {
		if fld.From == nil {
			return "", false
		}
		if fld.From.Model == nil {
			return "", false
		}
		query.Calcs[fld.Name] = &jsql.Calc{
			Model:  fld.From.Model,
			Module: "",
		}
	} else if fld.TypeColumn == jsql.CALCFUNC {
		if fld.From == nil {
			return "", false
		}
		if fld.From.Model == nil {
			return "", false
		}
		calc, ok := fld.From.Model.GetCalcFunc(fld.Name)
		if ok {
			query.CalcFuns[fld.Name] = calc
		}
	}

	return "", false
}

/**
* sqliteSelects: Generates the SQL SELECT string for the given Query descriptor.
* @param query *jsql.Query
* @return []string
**/
func sqliteSelects(query *jsql.Query) []string {
	var selectExprs []string
	if len(query.Selects) > 0 {
		// "*" is the columns of the froms (StarFields); the other fields of selects add to it
		fields := make([]string, 0, len(query.Selects))
		for _, field := range query.Selects {
			if field == jsql.STAR {
				fields = append(fields, query.StarFields()...)
				continue
			}
			if slices.Contains(query.Hiddens, field) || field == jsql.SOURCE {
				continue
			}
			fields = append(fields, field)
		}

		// With "*" and a source field, the attributes of the first from with the fields on top (json_set keeps the nulls)
		if from := query.Froms[0]; query.UseSourceField && query.HasStar() && from.Model != nil {
			pairs := make([]string, 0, len(fields))
			for _, field := range fields {
				if pair, ok := sqliteSetPair(query, field); ok {
					pairs = append(pairs, pair)
				}
			}
			alias := from.As
			if alias == from.Table {
				alias = ""
			}
			sourceField := cmp.Or(from.Model.SourceField, jsql.SOURCE)
			source := sqliteSourceExpr(strs.Append(alias, sourceField, "."), query.SourceHiddens(from))
			return []string{fmt.Sprintf("%s AS %s", sqliteSetObject(source, pairs), jsql.RESULT)}
		}

		for _, field := range fields {
			if selectExpr, ok := sqliteSelectExpr(query, field); ok {
				selectExprs = append(selectExprs, selectExpr)
			}
		}
		if query.UseSourceField {
			return []string{fmt.Sprintf("json_object(\n%s\n) AS %s", strings.Join(selectExprs, ",\n"), jsql.RESULT)}
		}
		return []string{strings.Join(selectExprs, ",\n")}
	}

	pairs := make([]string, 0)
	for _, from := range query.Froms {
		model := from.Model
		alias := from.As
		if alias == from.Table {
			alias = ""
		}
		for _, col := range model.Columns {
			if slices.Contains(query.Hiddens, col.Name) || slices.Contains(model.Hiddens, col.Name) {
				continue
			}
			if col.TypeColumn != jsql.COLUMN || col.Name == model.SourceField {
				continue
			}
			ref := strs.Append(alias, col.Name, ".")
			if query.UseSourceField {
				pairs = append(pairs, fmt.Sprintf("%s, %s", sqlitePath([]string{col.Name}), sqliteColumnJson(ref, col.TypeData)))
			} else {
				selectExprs = append(selectExprs, ref)
			}
		}
	}

	if !query.UseSourceField {
		return []string{strings.Join(selectExprs, ",\n")}
	}

	from := query.Froms[0]
	alias := from.As
	if alias == from.Table {
		alias = ""
	}
	sourceField := jsql.SOURCE
	hiddens := slices.Clone(query.Hiddens)
	if from.Model != nil {
		if from.Model.SourceField != "" {
			sourceField = from.Model.SourceField
		}
		hiddens = append(hiddens, from.Model.Hiddens...)
	}
	source := sqliteSourceExpr(strs.Append(alias, sourceField, "."), hiddens)
	return []string{fmt.Sprintf("%s AS %s", sqliteSetObject(source, pairs), jsql.RESULT)}
}

/**
* sqliteSetPair: The json_set pair ('$."key"', value) of a field: the one of sqliteSelectExpr ('key', value) with the path
* @param query *jsql.Query, field string
* @return string, bool
**/
func sqliteSetPair(query *jsql.Query, field string) (string, bool) {
	pair, ok := sqliteSelectExpr(query, field)
	if !ok {
		return "", false
	}
	fld, ok := findField(query, field)
	if !ok {
		return "", false
	}
	key := sqliteQuoteKey(fld.As) + ", "
	if !strings.HasPrefix(pair, key) {
		return "", false
	}
	return sqlitePath([]string{fld.As}) + ", " + strings.TrimPrefix(pair, key), true
}

/**
* sqliteFrom: Generates the SQL FROM string for the given Query descriptor.
* @param query *jsql.Query
* @return []string
**/
func sqliteFrom(query *jsql.Query) []string {
	result := []string{}
	primary := query.Froms[0]
	ref := sqliteFromRef(primary)
	if ref == primary.As {
		result = append(result, fmt.Sprintf("\nFROM %s", ref))
	} else {
		result = append(result, fmt.Sprintf("\nFROM %s AS %s", ref, primary.As))
	}
	for _, from := range query.Froms[1:] {
		ref := sqliteFromRef(from)
		if ref == from.As {
			result = append(result, fmt.Sprintf(",\n%s", ref))
		} else {
			result = append(result, fmt.Sprintf(",\n%s AS %s", ref, from.As))
		}
	}

	return result
}

/**
* Query: Generates the SQL SELECT string for the given Query descriptor. RIGHT JOIN and
* FULL JOIN are emitted as such (supported natively since SQLite 3.39).
* @param query *jsql.Query
* @return string, error
**/
func (s *Sqlite) Query(query *jsql.Query, timeout ...time.Duration) (string, error) {
	if len(query.Froms) == 0 {
		return "", errors.New(jsql.MSG_QUERY_NO_FROM)
	}

	primary := query.Froms[0]

	var sb strings.Builder
	if query.IsExists {
		sb.WriteString("SELECT 1")
	} else if query.IsCount {
		// SQLite names an unaliased column after its expression ("COUNT(*)");
		// jsql reads the result as "count", like Postgres names it.
		sb.WriteString("SELECT COUNT(*) AS count")
	} else {
		selects := sqliteSelects(query)
		sb.WriteString("SELECT\n")
		sb.WriteString(strings.Join(selects, ",\n"))
	}

	// Each FROM part already carries its separator ("\nFROM …", ",\n…").
	sb.WriteString(strings.Join(sqliteFrom(query), ""))

	for _, join := range query.Joins {
		sb.WriteString(fmt.Sprintf("\n%s %s AS %s", sqliteJoinKeyword(join.Type), sqliteFromRef(join.To), join.To.As))
		if len(join.Condition) > 0 {
			onSQL := sqliteJoinCondsSQL(query.GetField, query.UseSourceField, join.Condition, join.To.As)
			if onSQL != "" {
				sb.WriteString("\n  ON " + onSQL)
			}
		}
	}

	if len(query.Conditions) > 0 {
		// With several origins (FROM a, b) the tables are related in the WHERE, so "alias.field" string
		// values that name a field of the query are column references, as in a JOIN ON.
		whereSQL := sqliteConds(query.GetField, query.UseSourceField, query.Conditions, primary.As, len(query.Froms) > 1)
		if whereSQL != "" {
			sb.WriteString("\nWHERE " + whereSQL)
		}
	}

	if len(query.GroupsBy) > 0 {
		exprs := make([]string, 0, len(query.GroupsBy))
		for _, name := range query.GroupsBy {
			fld, ok := query.GetField(name)
			if !ok {
				continue
			}
			exprs = append(exprs, sqliteFieldExpr(fld, query.UseSourceField))
		}
		sb.WriteString("\nGROUP BY " + strings.Join(exprs, ", "))
	}

	if len(query.Havings) > 0 {
		havingSQL := sqliteCondsSQL(query.GetField, query.UseSourceField, query.Havings, primary.As)
		if havingSQL != "" {
			sb.WriteString("\nHAVING " + havingSQL)
		}
	}

	// COUNT(*) takes no ORDER BY or LIMIT (a LIMIT with OFFSET would hide the only row).
	if query.IsCount {
		sb.WriteString(";")
		return sb.String(), nil
	}

	if len(query.OrdersBy) > 0 {
		parts := make([]string, 0, len(query.OrdersBy))
		for _, idx := range query.OrdersBy {
			dir := "ASC"
			if !idx.Sorted {
				dir = "DESC"
			}
			expr, ok := sqliteOrderExpr(query, idx.Name)
			if !ok {
				continue
			}
			parts = append(parts, fmt.Sprintf("%s %s", expr, dir))
		}
		if len(parts) > 0 {
			sb.WriteString("\nORDER BY " + strings.Join(parts, ", "))
		}
	}

	if query.Rows > 0 {
		sb.WriteString(fmt.Sprintf("\nLIMIT %d", query.Rows))
	}
	if query.Offset > 0 {
		sb.WriteString(fmt.Sprintf("\nOFFSET %d", query.Offset))
	}

	if query.IsExists {
		sql := fmt.Sprintf("SELECT EXISTS(%s) AS \"exists\"", sb.String())
		sb.Reset()
		sb.WriteString(sql)
	}

	sb.WriteString(";")
	return sb.String(), nil
}

/**
* masterRows: Returns how many records a master shows: its Rows, or limit when it is not set.
* @param master *jsql.Master, limit int
* @return int
**/
func masterRows(master *jsql.Master, limit int) int {
	if master.Rows > 0 {
		return master.Rows
	}
	return limit
}

/**
* sqliteOrderExpr: Resolves an ORDER BY entry: the alias of a selected field or aggregate first
* ("n" for "count(id):n"), then any field of the query.
* @param query *jsql.Query, name string
* @return string, bool
**/
func sqliteOrderExpr(query *jsql.Query, name string) (string, bool) {
	fld, ok := query.GetSelectField(name)
	if !ok {
		fld, ok = query.GetField(name)
	}
	if !ok || fld.TypeColumn == jsql.SEARCH {
		return "", false // a search has no relevance without text search
	}
	if fld.Agg != nil {
		return sqliteAggExpr(fld)
	}
	expr := sqliteFieldExpr(fld, query.UseSourceField)
	return expr, expr != ""
}
