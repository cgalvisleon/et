package jsql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
)

// ReadOnlyQuery runs a query that someone else wrote (an agent, a user) without letting it write or run forever: one
// SELECT in a READ ONLY transaction that is always rolled back, with a statement timeout and a row limit; with Tables,
// the plan (EXPLAIN) must read only those tables and no set-returning function. Postgres only

// ReadOnly: the limits of ReadOnlyQuery
type ReadOnly struct {
	Limit      int           // the rows it returns (0: 100)
	Timeout    time.Duration // the statement timeout (0: 5s)
	SearchPath []string      // the schemas of the unqualified names (empty: the connection's)
	Tables     []string      // the tables (schema.table) its plan may read; empty: any
}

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
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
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

	if len(opts.Tables) > 0 {
		if err := planReads(ctx, tx, query, opts.Tables); err != nil {
			return et.Items{}, false, err
		}
	}

	rows, err := tx.QueryContext(ctx, fmt.Sprintf("SELECT * FROM (%s) AS readonly LIMIT %d", query, limit+1))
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
* planReads: Checks in the plan of the query (EXPLAIN VERBOSE) that it reads only the allowed tables (schema.table) and
* calls no set-returning function in its FROM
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

	for _, plan := range plans {
		if node, ok := plan["Plan"].(map[string]any); ok {
			if err := walk(node); err != nil {
				return err
			}
		}
	}

	return nil
}
