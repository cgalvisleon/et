package jsql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
)

// ReadOnlyQuery runs a query that someone else wrote (an agent, a user) without letting it write or run forever: one
// SELECT in a READ ONLY transaction that is always rolled back, with a statement timeout and a row limit; its plan
// (EXPLAIN) may not call the functions that run SQL from a text or touch the server (forbiddenCalls); with Tables, it
// must read only those tables and no set-returning function; with Role, it runs as that role. Postgres only

// ReadOnly: the limits of ReadOnlyQuery
type ReadOnly struct {
	Limit      int           // the rows it returns (0: 100)
	Timeout    time.Duration // the statement timeout (0: 5s)
	SearchPath []string      // the schemas of the unqualified names (empty: the connection's)
	Tables     []string      // the tables (schema.table) its plan may read; empty: any
	Role       string        // the role it runs as (SET LOCAL ROLE), e.g. one with SELECT on its tables only; empty: the connection's
}

// forbiddenCalls: functions a read-only query may not call: they run SQL given as text (which the plan does not show),
// change the role or settings, take locks that outlive the transaction, or reach the server's files and sessions
var forbiddenCalls = regexp.MustCompile(`(?i)(^|[^a-z0-9_$])"?(query_to_xml\w*|table_to_xml\w*|cursor_to_xml\w*|schema_to_xml\w*|database_to_xml\w*|ts_stat|ts_rewrite|dblink\w*|pg_advisory\w*|pg_try_advisory\w*|pg_terminate_backend|pg_cancel_backend|pg_read_\w*|pg_ls_\w*|pg_stat_file|pg_file_\w*|lo_\w+|set_config|pg_reload_conf|pg_rotate_logfile|pg_promote|pg_switch_wal|pg_create_\w*|pg_drop_replication_slot|pg_logical_\w*)"?\s*\(`)

// planLiteral: a string literal as EXPLAIN prints it (between single quotes, a quote inside doubled)
var planLiteral = regexp.MustCompile(`'(?:[^']|'')*'`)

/**
* ReadOnlyQuery: Runs one SELECT (or WITH) read-only with the limits of opts and returns its rows and whether it had more
* than opts.Limit
* @param query string, opts ReadOnly
* @return et.Items, bool, error
**/
func (s *DB) ReadOnlyQuery(query string, opts ReadOnly) (et.Items, bool, error) {
	if s.Driver != DriverPostgres {
		return et.Items{}, false, fmt.Errorf(MSG_READONLY_UNSUPPORTED, s.Driver)
	}
	if s.db == nil {
		return et.Items{}, false, errors.New(MSG_DB_IS_NIL)
	}

	query = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(query), ";"))
	if query == "" || strings.Contains(query, ";") {
		return et.Items{}, false, errors.New(MSG_READONLY_ONE_STATEMENT)
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = 100
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout+time.Second)
	defer cancel()
	// A connection of its own: the session locks a query could take are released before it goes back to the pool
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return et.Items{}, false, err
	}
	defer conn.Close()
	defer conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock_all()")
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return et.Items{}, false, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", timeout.Milliseconds())); err != nil {
		return et.Items{}, false, err
	}

	if len(opts.SearchPath) > 0 {
		schemas := make([]string, len(opts.SearchPath))
		for i, schema := range opts.SearchPath {
			schemas[i] = quoteIdent(schema)
		}
		if _, err := tx.ExecContext(ctx, "SET LOCAL search_path = "+strings.Join(schemas, ", ")); err != nil {
			return et.Items{}, false, err
		}
	}

	if opts.Role != "" {
		if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE "+quoteIdent(opts.Role)); err != nil {
			return et.Items{}, false, err
		}
	}

	if err := planReads(ctx, tx, query, opts.Tables); err != nil {
		return et.Items{}, false, err
	}

	// The line break before ")" keeps a trailing -- comment of the query from hiding the LIMIT
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("SELECT * FROM (%s\n) AS readonly LIMIT %d", query, limit+1))
	if err != nil {
		return et.Items{}, false, err
	}

	items := rowsToItems(rows)
	more := len(items.Result) > limit
	if more {
		items.Result = items.Result[:limit]
		items.Count = limit
	}

	return items, more, nil
}

/**
* planReads: Checks in the plan of the query (EXPLAIN VERBOSE) that it calls no forbidden function (forbiddenCalls) and,
* with tables, that it reads only those tables (schema.table) and calls no set-returning function in its FROM
* @param ctx context.Context, tx *sql.Tx, query string, tables []string
* @return error
**/
func planReads(ctx context.Context, tx *sql.Tx, query string, tables []string) error {
	var text string
	if err := tx.QueryRowContext(ctx, "EXPLAIN (VERBOSE, FORMAT JSON) "+query).Scan(&text); err != nil {
		return err
	}

	plans := []map[string]any{}
	if err := json.Unmarshal([]byte(text), &plans); err != nil {
		return err
	}

	var walk func(node map[string]any) error
	walk = func(node map[string]any) error {
		if name, ok := forbiddenIn(node); ok {
			return fmt.Errorf(MSG_READONLY_CALLS, name)
		}
		if len(tables) == 0 {
			return walkChildren(node, walk)
		}
		if relation, ok := node["Relation Name"].(string); ok {
			schema, _ := node["Schema"].(string)
			table := schema + "." + relation
			if !slices.Contains(tables, table) {
				return fmt.Errorf(MSG_READONLY_TABLE, table)
			}
		}
		if kind, _ := node["Node Type"].(string); kind == "Function Scan" || kind == "Table Function Scan" {
			return fmt.Errorf(MSG_READONLY_FUNCTION, fmt.Sprint(node["Function Call"]))
		}
		return walkChildren(node, walk)
	}

	for _, plan := range plans {
		if node, ok := plan["Plan"].(map[string]any); ok {
			if err := walk(node); err != nil {
				return err
			}
		}
	}

	return nil
}

/**
* walkChildren: Runs walk over the child plans of a plan node
* @param node map[string]any, walk func(map[string]any) error
* @return error
**/
func walkChildren(node map[string]any, walk func(map[string]any) error) error {
	children, _ := node["Plans"].([]any)
	for _, child := range children {
		if plan, ok := child.(map[string]any); ok {
			if err := walk(plan); err != nil {
				return err
			}
		}
	}
	return nil
}

/**
* forbiddenIn: The first forbidden function a plan node calls, read from its texts (output, filters, function call)
* without their string literals
* @param node map[string]any
* @return string, bool
**/
func forbiddenIn(node map[string]any) (string, bool) {
	for key, value := range node {
		if key == "Plans" {
			continue
		}
		for _, text := range textsOf(value) {
			if match := forbiddenCalls.FindStringSubmatch(planLiteral.ReplaceAllString(text, "''")); match != nil {
				return match[2], true
			}
		}
	}
	return "", false
}

/**
* textsOf: The strings of a plan value (a string, or a list of them)
* @param value any
* @return []string
**/
func textsOf(value any) []string {
	switch v := value.(type) {
	case string:
		return []string{v}
	case []any:
		result := []string{}
		for _, item := range v {
			result = append(result, textsOf(item)...)
		}
		return result
	}
	return nil
}
