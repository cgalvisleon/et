package postgres

import (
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
* pgFromRef: Returns the qualified table reference for FROM/JOIN clauses: the From Table (schema.name).
* @param f *jsql.From
* @return string
**/
func pgFromRef(f *jsql.From) string {
	return f.Table
}

/**
* pgJoinKeyword: Maps a JoinType to its SQL keyword.
* @param tp jsql.JoinType
* @return string
**/
func pgJoinKeyword(tp jsql.JoinType) string {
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
* pgJsonbPath: Converts a field reference containing '->' separators into a PostgreSQL
* JSONB path expression: intermediate levels use -> 'key', the last level uses ->>'key'.
* @param field string
* @return string
**/
func pgJsonbPath(field string) string {
	if !strings.Contains(field, "->") {
		return field
	}
	parts := strings.Split(field, "->")
	root := parts[0]
	if strings.Contains(root, ".") {
		root = sanitizeQualifiedIdent(root)
	} else {
		root = sanitizeIdent(root)
	}
	return root + pgJsonbTail(parts[1:])
}

/**
* pgJsonbTail: The '->' steps of a JSONB path after its root: ->'key' for the intermediate levels, ->>'key' for the last.
* @param keys []string
* @return string
**/
func pgJsonbTail(keys []string) string {
	var sb strings.Builder
	for i, p := range keys {
		p = jsql.EscapeSQLString(p)
		if i == len(keys)-1 {
			sb.WriteString(fmt.Sprintf("->>'%s'", p))
		} else {
			sb.WriteString(fmt.Sprintf("->'%s'", p))
		}
	}
	return sb.String()
}

/**
* pgSourceOf: The field that holds the ATTRIB fields of model: "" when its driver keeps them at the root of the
* document (jsql.AttribsAtRoot, josefina), else its SourceField (jsql.SOURCE when it names none).
* @param model *jsql.Model
* @return string
**/
func pgSourceOf(model *jsql.Model) string {
	if jsql.AttribsAtRoot(model) {
		return ""
	}
	if model != nil && model.SourceField != "" {
		return model.SourceField
	}
	return jsql.SOURCE
}

/**
* pgAttribPath: The expression of an ATTRIB field (a nested one as a->b): inside the source field
* (alias._source->'a'->>'b') or, at the root, the field itself ("a"->>'b'), qualified with alias.
* @param model *jsql.Model, name, alias string
* @return string
**/
func pgAttribPath(model *jsql.Model, name, alias string) string {
	var path string
	if source := pgSourceOf(model); source != "" {
		path = pgJsonbPath(source + "->" + name)
	} else {
		parts := strings.Split(name, "->")
		path = pgIdent(parts[0]) + pgJsonbTail(parts[1:])
	}
	if alias != "" {
		path = alias + "." + path
	}
	return path
}

/**
* pgRowExpr: The whole row of a model whose attributes are at the root, as one JSON: to_jsonb(ref) without the
* document id (jid, unless the model has that column) and the hidden keys.
* @param model *jsql.Model, ref string, hiddens []string
* @return string
**/
func pgRowExpr(model *jsql.Model, ref string, hiddens []string) string {
	drop := []string{}
	if !slices.ContainsFunc(model.Columns, func(col *jsql.Column) bool { return col.Name == "jid" }) {
		drop = append(drop, "jid")
	}
	drop = append(drop, hiddens...)
	return pgSourceExpr(fmt.Sprintf("to_jsonb(%s)", ref), drop)
}

/**
* pgTableRef: The name a statement uses for the row of a table without alias: the table without its schema.
* @param table string
* @return string
**/
func pgTableRef(table string) string {
	if i := strings.LastIndex(table, "."); i != -1 {
		return table[i+1:]
	}
	return table
}

/**
* pgFieldExpr: Resolves a logical field name to a SQL expression, prefixing unqualified
* names with alias and expanding '->' JSONB paths.
* @param field *jsql.Field, useSource bool
* @return string
**/
func pgFieldExpr(field *jsql.Field, useSource bool) string {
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
			path := pgAttribPath(field.From.Model, field.Name, alias)
			switch field.TypeData {
			case et.INT:
				return fmt.Sprintf("(%s)::bigint", path)
			case et.FLOAT:
				return fmt.Sprintf("(%s)::double precision", path)
			case et.CURRENCY:
				return fmt.Sprintf("(%s)::numeric", path)
			case et.BOOL:
				return fmt.Sprintf("(%s)::boolean", path)
			case et.DATETIME:
				return fmt.Sprintf("(%s)::timestamptz", path)
			default:
				return path
			}
		} else {
			name := field.Name
			if !jsql.IsAttribPath(name) {
				name = pgIdent(name)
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
* findField: Returns the Field for field if it is an explicitly-defined field in the query.
* @param query *jsql.Query
* @param field string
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
* pgInValues: Formats a Go slice as a comma-separated SQL IN-list.
* @param val any
* @return string
**/
func pgInValues(val any) string {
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
* pgJoinColumnRef: In a JOIN ON condition, resolves a string value of the form "alias.field"
* that names a field of one of the query origins, so {"A.role_id": {"eq": "R.id"}} compares
* two columns instead of a column with the literal 'R.id'.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, val et.Value
* @return string, bool
**/
func pgJoinColumnRef(getField func(string) (*jsql.Field, bool), useSourceField bool, val et.Value) (string, bool) {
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
	expr := pgFieldExpr(fld, useSourceField)
	return expr, expr != ""
}

/**
* pgFieldValueRef: Resolves a FIELD value (an et.Field, from {"field": "name"} in a JSON condition) as the column or
* aggregate expression of the query it names, and its type. An untyped attribute (text in JSONB) is cast to left, the
* type of the other side, so a number compares with a number. Only fields of the query origins resolve: the name never
* goes to the SQL as it comes.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, val et.Value, left et.TypeData
* @return string, et.TypeData, bool
**/
func pgFieldValueRef(getField func(string) (*jsql.Field, bool), useSourceField bool, val et.Value, left et.TypeData) (string, et.TypeData, bool) {
	ref, ok := val.Value.(et.Field)
	if !ok {
		return "", et.ANY, false
	}
	fld, ok := getField(ref.Str())
	if !ok || fld.From == nil {
		return "", et.ANY, false
	}
	if fld.Agg != nil {
		expr, ok := pgAggExpr(fld)
		return expr, et.FLOAT, ok
	}
	expr := pgFieldExpr(fld, useSourceField)
	tp := fld.TypeData
	if fld.TypeColumn == jsql.ATTRIB && pgAttribCast(tp) == "" {
		if cast := pgAttribCast(left); cast != "" && expr != "" {
			expr, tp = fmt.Sprintf("(%s)::%s", expr, cast), left
		}
	}
	return expr, tp, expr != ""
}

/**
* pgCondExpr: Renders a single Condition as a SQL fragment using alias to qualify the field.
* Untyped ATTRIB fields (->> text) are cast according to the compared value, so numbers,
* booleans and times compare by value instead of failing with text = integer.
* A field that cannot be resolved is reduced to a safe identifier.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, cond *et.Condition, alias string, isJoin bool
* @return string
**/
func pgCondExpr(getField func(string) (*jsql.Field, bool), useSourceField bool, cond *et.Condition, alias string, isJoin bool) string {
	if cond.Operator == et.SEARCH {
		return pgSearchExpr(getField, cond)
	}
	var fieldExpr string
	fld, ok := getField(cond.Field.String())
	if ok && fld.Agg != nil {
		fieldExpr, _ = pgAggExpr(fld)
	} else if ok {
		fieldExpr = pgFieldExpr(fld, useSourceField)
		if fld.TypeColumn == jsql.ATTRIB && useSourceField && pgAttribCast(fld.TypeData) == "" {
			if cast := pgValueCast(cond.Value.Value); cast != "" {
				fieldExpr = fmt.Sprintf("(%s)::%s", fieldExpr, cast)
			}
		}
	}
	if fieldExpr == "" {
		f := pgJsonbPath(cond.Field.String())
		if !strings.Contains(cond.Field.String(), "->") {
			f = sanitizeQualifiedIdent(f)
		}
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
		left, untyped := et.ANY, false
		if lf, ok := getField(cond.Field.String()); ok && lf.Agg != nil {
			left = et.FLOAT
		} else if ok {
			left = lf.TypeData
			untyped = lf.TypeColumn == jsql.ATTRIB && useSourceField && pgAttribCast(lf.TypeData) == ""
		}
		var refType et.TypeData
		var ok bool
		if fieldRef, refType, ok = pgFieldValueRef(getField, useSourceField, cond.Value, left); !ok {
			return "1 = 0"
		}
		// An untyped attribute on the left compares as the type of the field it is compared with
		if cast := pgAttribCast(refType); untyped && cast != "" {
			fieldExpr = fmt.Sprintf("(%s)::%s", fieldExpr, cast)
		}
	}

	value := func() string {
		if isRef {
			return fieldRef
		}
		if isJoin {
			if ref, ok := pgJoinColumnRef(getField, useSourceField, cond.Value); ok {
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
		return fmt.Sprintf("%s IN (%s)", fieldExpr, pgInValues(cond.Value.Value))
	case et.NOT_IN:
		return fmt.Sprintf("%s NOT IN (%s)", fieldExpr, pgInValues(cond.Value.Value))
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
		return fmt.Sprintf("%s ILIKE %s", fieldExpr, value())
	case et.IS:
		// IS compares NULL-safely: IS NULL, or IS NOT DISTINCT FROM a value (plain IS only takes NULL/booleans).
		if cond.Value.Value == nil {
			return fmt.Sprintf("%s IS NULL", fieldExpr)
		}
		return fmt.Sprintf("%s IS NOT DISTINCT FROM %s", fieldExpr, value())
	case et.IS_NOT:
		if cond.Value.Value == nil {
			return fmt.Sprintf("%s IS NOT NULL", fieldExpr)
		}
		return fmt.Sprintf("%s IS DISTINCT FROM %s", fieldExpr, value())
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
* pgConds: Renders a Condition slice as a SQL clause body joined by AND/OR connectors.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string, isJoin bool
* @return string
**/
func pgConds(getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string, isJoin bool) string {
	var parts []string
	first := true
	for _, cond := range conds {
		expr := pgCondExpr(getField, useSourceField, cond, alias, isJoin)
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
* pgCondsSQL: Renders the WHERE / HAVING conditions as a SQL clause body.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string
* @return string
**/
func pgCondsSQL(getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string) string {
	return pgConds(getField, useSourceField, conds, alias, false)
}

/**
* pgJoinCondsSQL: Renders the ON conditions of a JOIN; "alias.field" string values are column references.
* @param getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string
* @return string
**/
func pgJoinCondsSQL(getField func(string) (*jsql.Field, bool), useSourceField bool, conds []*et.Condition, alias string) string {
	return pgConds(getField, useSourceField, conds, alias, true)
}

/**
* pgSourceExpr: Returns the SourceField expression without the hidden keys (source - '{"a","b"}'::text[]).
* @param source string, hiddens []string
* @return string
**/
func pgSourceExpr(source string, hiddens []string) string {
	if len(hiddens) == 0 {
		return source
	}
	return fmt.Sprintf("(%s - %s::text[])", source, pgTextArray(hiddens))
}

/**
* pgMergeObject: Builds source || jsonb_build_object(pairs...), splitting pairs into chunks of 50
* because PostgreSQL functions accept at most 100 arguments. An empty source returns only the object.
* @param source string, pairs []string ("'key', expr")
* @return string
**/
func pgMergeObject(source string, pairs []string) string {
	const maxPairs = 50
	parts := make([]string, 0)
	if source != "" {
		parts = append(parts, source)
	}
	for i := 0; i < len(pairs); i += maxPairs {
		end := min(i+maxPairs, len(pairs))
		parts = append(parts, fmt.Sprintf("jsonb_build_object(\n%s\n)", strings.Join(pairs[i:end], ",\n")))
	}
	if len(parts) == 0 {
		return "'{}'::jsonb"
	}
	return strings.Join(parts, " ||\n")
}

/**
* pgAggExpr: Renders an aggregate field (count, sum, avg, min, max) as a SQL expression.
* sum/avg are cast to double precision and count to bigint so results scan as JSON numbers.
* @param fld *jsql.Field
* @return string, bool
**/
func pgAggExpr(fld *jsql.Field) (string, bool) {
	if fld.TypeColumn != jsql.COLUMN && fld.TypeColumn != jsql.ATTRIB {
		return "", false
	}
	fieldExpr := pgFieldExpr(fld, true)
	if fieldExpr == "" {
		return "", false
	}
	if fld.Agg == nil {
		return "", false
	}
	if fld.TypeColumn == jsql.ATTRIB && pgAttribCast(fld.TypeData) == "" && fld.Agg.Function != et.COUNT {
		fieldExpr = fmt.Sprintf("(%s)::numeric", fieldExpr)
	}
	switch jsql.RollupOperation(fld.Agg.Function.Str()) {
	case jsql.RollupCount:
		return fmt.Sprintf("COUNT(%s)::bigint", fieldExpr), true
	case jsql.RollupSum:
		return fmt.Sprintf("COALESCE(SUM(%s), 0)::double precision", fieldExpr), true
	case jsql.RollupAvg:
		return fmt.Sprintf("AVG(%s)::double precision", fieldExpr), true
	case jsql.RollupMin:
		return fmt.Sprintf("MIN(%s)", fieldExpr), true
	case jsql.RollupMax:
		return fmt.Sprintf("MAX(%s)", fieldExpr), true
	}
	return "", false
}

/**
* pgSelectExpr: Resolves an explicit field name from query.Selects into a SQL expression.
* Detects ATTRIB columns and emits the appropriate _source extraction.
* @param query *jsql.Query, field string
* @return string, bool
**/
func pgSelectExpr(query *jsql.Query, field string) (string, bool) {
	fld, ok := findField(query, field)
	if !ok {
		return "", false
	}
	alias := fld.From.As
	if alias == fld.From.Table {
		alias = ""
	}
	if fld.Agg != nil {
		expr, ok := pgAggExpr(fld)
		if !ok {
			return "", false
		}
		if query.UseSourceField {
			return fmt.Sprintf("%s, %s", pgQuoteKey(fld.As), expr), true
		}
		return fmt.Sprintf("%s AS %s", expr, fld.As), true
	}
	if fld.TypeColumn == jsql.COLUMN {
		if query.UseSourceField {
			expr := fld.Name
			expr = strs.Append(alias, expr, ".")
			return fmt.Sprintf("%s, %s", pgQuoteKey(fld.As), expr), true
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
		path := pgAttribPath(fld.From.Model, fld.Name, alias)
		switch fld.TypeData {
		case et.INT:
			return fmt.Sprintf("%s, (%s)::bigint", pgQuoteKey(fld.As), path), true
		case et.FLOAT:
			return fmt.Sprintf("%s, (%s)::double precision", pgQuoteKey(fld.As), path), true
		case et.CURRENCY:
			return fmt.Sprintf("%s, (%s)::numeric", pgQuoteKey(fld.As), path), true
		case et.BOOL:
			return fmt.Sprintf("%s, (%s)::boolean", pgQuoteKey(fld.As), path), true
		case et.DATETIME:
			return fmt.Sprintf("%s, (%s)::timestamptz", pgQuoteKey(fld.As), path), true
		default:
			// Without a grouping, read the attribute as jsonb (-> instead of ->> on the leaf)
			// so it keeps its JSON type; a grouped query must select the text it groups by.
			if i := strings.LastIndex(path, "->>"); i != -1 && len(query.GroupsBy) == 0 {
				path = path[:i] + "->" + path[i+3:]
			}
			return fmt.Sprintf("%s, %s", pgQuoteKey(fld.As), path), true
		}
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
* pgSelects: Generates the SELECT expressions of the query (one "result" object when UseSourceField is set).
* @param query *jsql.Query
* @return []string
**/
func pgSelects(query *jsql.Query) []string {
	var selectExprs []string

	// The columns of the froms (no selects, or "*" in selects): StarFields, without the hidden ones
	addColumns := func() {
		for _, name := range query.StarFields() {
			if columnExpr, ok := pgSelectExpr(query, name); ok {
				selectExprs = append(selectExprs, columnExpr)
			}
		}
	}

	if len(query.Selects) > 0 {
		for _, field := range query.Selects {
			if field == jsql.STAR {
				addColumns()
				continue
			}
			if slices.Contains(query.Hiddens, field) {
				continue
			}
			if field == jsql.SOURCE {
				continue
			}
			selectExpr, ok := pgSelectExpr(query, field)
			if !ok {
				continue
			}
			selectExprs = append(selectExprs, selectExpr)
		}
	} else {
		addColumns()
	}

	if query.UseSourceField {
		source := ""
		// Without selects or with "*", also the attributes of the source field of the first from
		if (len(query.Selects) == 0 || query.HasStar()) && len(query.Froms) > 0 {
			from := query.Froms[0]
			alias := from.As
			if alias == from.Table {
				alias = ""
			}
			if sourceField := pgSourceOf(from.Model); sourceField != "" {
				source = pgSourceExpr(strs.Append(alias, sourceField, "."), query.SourceHiddens(from))
			} else if alias != "" {
				source = pgRowExpr(from.Model, alias, query.SourceHiddens(from))
			} else {
				source = pgRowExpr(from.Model, pgTableRef(from.Table), query.SourceHiddens(from))
			}
		}
		return []string{fmt.Sprintf("%s AS %s", pgMergeObject(source, selectExprs), jsql.RESULT)}
	}

	return []string{strings.Join(selectExprs, ",\n")}
}

/**
* pgFrom: Generates the FROM clause of the query, one entry per from (with alias when it differs from the table).
* @param query *jsql.Query
* @return []string
**/
func pgFrom(query *jsql.Query) []string {
	result := []string{}
	primary := query.Froms[0]
	ref := pgFromRef(primary)
	if ref == primary.As {
		result = append(result, fmt.Sprintf("\nFROM %s", ref))
	} else {
		result = append(result, fmt.Sprintf("\nFROM %s AS %s", ref, primary.As))
	}
	for _, from := range query.Froms[1:] {
		ref := pgFromRef(from)
		if ref == from.As {
			result = append(result, fmt.Sprintf(",\n%s", ref))
		} else {
			result = append(result, fmt.Sprintf(",\n%s AS %s", ref, from.As))
		}
	}

	return result
}

/**
* Query: Generates the SQL SELECT string for the given Query descriptor.
* @param query *jsql.Query, timeout ...time.Duration
* @return string, error
**/
func (s *Postgres) Query(query *jsql.Query, timeout ...time.Duration) (string, error) {
	if len(query.Froms) == 0 {
		return "", errors.New(jsql.MSG_QUERY_NO_FROM)
	}

	primary := query.Froms[0]

	var sb strings.Builder
	if query.IsExists {
		// EXISTS
		sb.WriteString("SELECT 1")
	} else if query.IsCount {
		// COUNT
		sb.WriteString("SELECT COUNT(*)")
	} else {
		// SELECT
		selects := pgSelects(query)
		sb.WriteString("SELECT\n")
		sb.WriteString(strings.Join(selects, ",\n"))
	}

	// FROM
	// Each FROM part already carries its separator ("\nFROM …", ",\n…").
	sb.WriteString(strings.Join(pgFrom(query), ""))

	// JOINs
	for _, join := range query.Joins {
		sb.WriteString(fmt.Sprintf("\n%s %s AS %s", pgJoinKeyword(join.Type), pgFromRef(join.To), join.To.As))
		if len(join.Condition) > 0 {
			onSQL := pgJoinCondsSQL(query.GetField, query.UseSourceField, join.Condition, join.To.As)
			if onSQL != "" {
				sb.WriteString("\n  ON " + onSQL)
			}
		}
	}

	// WHERE
	if len(query.Conditions) > 0 {
		// With several origins (FROM a, b) the tables are related in the WHERE, so "alias.field" string
		// values that name a field of the query are column references, as in a JOIN ON.
		whereSQL := pgConds(query.GetField, query.UseSourceField, query.Conditions, primary.As, len(query.Froms) > 1)
		if whereSQL != "" {
			sb.WriteString("\nWHERE " + whereSQL)
		}
	}

	// GROUP BY
	if len(query.GroupsBy) > 0 {
		exprs := make([]string, 0, len(query.GroupsBy))
		for _, name := range query.GroupsBy {
			fld, ok := query.GetField(name)
			if !ok {
				continue
			}
			exprs = append(exprs, pgFieldExpr(fld, query.UseSourceField))
		}
		sb.WriteString("\nGROUP BY " + strings.Join(exprs, ", "))
	}

	// HAVING
	if len(query.Havings) > 0 {
		havingSQL := pgCondsSQL(query.GetField, query.UseSourceField, query.Havings, primary.As)
		if havingSQL != "" {
			sb.WriteString("\nHAVING " + havingSQL)
		}
	}

	// COUNT(*) takes no ORDER BY or LIMIT: postgres rejects an ORDER BY over a non-grouped column.
	if query.IsCount {
		sb.WriteString(";")
		return sb.String(), nil
	}

	// ORDER BY
	if len(query.OrdersBy) > 0 {
		parts := make([]string, 0, len(query.OrdersBy))
		for _, idx := range query.OrdersBy {
			dir := "ASC"
			if !idx.Sorted {
				dir = "DESC"
			}
			expr, ok := pgOrderExpr(query, idx.Name)
			if !ok {
				continue
			}
			parts = append(parts, fmt.Sprintf("%s %s", expr, dir))
		}
		if len(parts) > 0 {
			sb.WriteString("\nORDER BY " + strings.Join(parts, ", "))
		}
	}

	// LIMIT / OFFSET
	if query.Rows > 0 {
		sb.WriteString(fmt.Sprintf("\nLIMIT %d", query.Rows))
	}
	if query.Offset > 0 {
		sb.WriteString(fmt.Sprintf("\nOFFSET %d", query.Offset))
	}

	if query.IsExists {
		// For EXISTS queries, we only need a dummy select
		sql := fmt.Sprintf("SELECT EXISTS(%s)", sb.String())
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
* pgOrderExpr: Resolves an ORDER BY entry: the alias of a selected field or aggregate first
* ("n" for "count(id):n"), then any field of the query.
* @param query *jsql.Query, name string
* @return string, bool
**/
func pgOrderExpr(query *jsql.Query, name string) (string, bool) {
	fld, ok := query.GetSelectField(name)
	if !ok {
		fld, ok = query.GetField(name)
	}
	if !ok {
		return "", false
	}
	if fld.TypeColumn == jsql.SEARCH {
		return pgSearchRank(query, name)
	}
	if fld.Agg != nil {
		return pgAggExpr(fld)
	}
	expr := pgFieldExpr(fld, query.UseSourceField)
	return expr, expr != ""
}
