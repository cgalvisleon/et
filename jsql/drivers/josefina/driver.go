package josefina

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jsql/drivers/postgres"
	_ "github.com/lib/pq"
)

/**
* Josefina: jsql driver for Josefina (B5). Josefina speaks the PostgreSQL protocol (PG_PORT) and
* understands SQL through its jql language, chosen per connection with options=-c language=jql:
* the SQL comes from the Postgres driver and the connection is lib/pq's (Drop of a model is the
* Postgres one: DROP TABLE IF EXISTS). Josefina does not create databases through SQL (they are
* created with its API): Connect and CreateDB only check that the database exists; DropDB sends
* DROP DATABASE from another database.
**/
type Josefina struct {
	postgres.Postgres
}

func init() {
	jsql.Register(jsql.DriverJosefina, &Josefina{})
}

/**
* chain: The connection string to the Josefina database with the jql language
* @param params et.Json
* @return string
**/
func chain(params et.Json) string {
	host := params.ValStr("localhost", "host")
	port := params.ValInt(5432, "port")
	user := params.ValStr("admin", "user")
	password := params.ValStr("", "password")
	database := params.ValStr("josefina", "database")
	sslMode := params.ValStr("disable", "sslmode")
	if sslMode == "" {
		sslMode = "disable"
	}
	appName := params.ValStr("et", "app_name")
	query := url.Values{}
	query.Set("sslmode", sslMode)
	query.Set("application_name", appName)
	// jsql writes text literals doubling the quote only: a backslash must not be an escape (S13)
	query.Set("standard_conforming_strings", "on")
	query.Set("options", "-c language=jql")
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     fmt.Sprintf("%s:%d", host, port),
		Path:     "/" + database,
		RawQuery: query.Encode(),
	}
	return dsn.String()
}

/**
* connectTo: Opens the connection and checks that it answers
* @param ctx context.Context, dsn string
* @return *sql.DB, error
**/
func connectTo(ctx context.Context, dsn string) (*sql.DB, error) {
	result, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	if err := result.PingContext(ctx); err != nil {
		result.Close()
		return nil, err
	}
	return result, nil
}

/**
* Connect: Connects to the Josefina database of db.Params (it must exist). None or 0 timeout
* means no timeout.
* @param db *jsql.DB, timeout ...time.Duration
* @return *sql.DB, error
**/
func (s *Josefina) Connect(db *jsql.DB, timeout ...time.Duration) (*sql.DB, error) {
	ctx, cancel := jsql.TimeoutContext(timeout...)
	defer cancel()

	params := db.Params
	result, err := connectTo(ctx, chain(params))
	if err != nil {
		return nil, err
	}
	result.SetMaxOpenConns(params.ValInt(3, "pool_max_open"))
	result.SetMaxIdleConns(params.ValInt(1, "pool_max_idle"))
	result.SetConnMaxLifetime(time.Duration(params.ValInt(30, "pool_lifetime")) * time.Minute)
	result.SetConnMaxIdleTime(time.Duration(params.ValInt(2, "pool_idle_time")) * time.Minute)
	return result, nil
}

/**
* CreateDB: Checks that the database exists (Josefina creates them with its API, not through SQL)
* @param connection *jsql.ConnectParams, timeout ...time.Duration
* @return error
**/
func (s *Josefina) CreateDB(connection *jsql.ConnectParams, timeout ...time.Duration) error {
	if connection == nil || connection.Connection == nil {
		return fmt.Errorf(jsql.MSG_ATRIB_REQUIRED, "connection")
	}
	ctx, cancel := jsql.TimeoutContext(timeout...)
	defer cancel()

	db, err := connectTo(ctx, chain(connection.Connection.GetParams()))
	if err != nil {
		return fmt.Errorf("josefina: the database must exist (create it with Josefina's API): %w", err)
	}
	return db.Close()
}

/**
* DropDB: Drops the database of db.Params with DROP DATABASE, sent from another database of the same
* Josefina (admin_database, default josefina): Josefina does not drop the database of the session
* @param db *jsql.DB, timeout ...time.Duration
* @return error
**/
func (s *Josefina) DropDB(db *jsql.DB, timeout ...time.Duration) error {
	ctx, cancel := jsql.TimeoutContext(timeout...)
	defer cancel()

	params := db.Params
	database := params.ValStr("", "database")
	if database == "" {
		return fmt.Errorf(jsql.MSG_ATRIB_REQUIRED, "database")
	}
	admin := et.Json{}
	for k, v := range params {
		admin[k] = v
	}
	admin["database"] = params.ValStr("josefina", "admin_database")
	conn, err := connectTo(ctx, chain(admin))
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `DROP DATABASE IF EXISTS "`+strings.ReplaceAll(database, `"`, `""`)+`"`)
	return err
}

/**
* RootAttribs: Josefina keeps the ATTRIB fields of a model at the root of the document, not inside its SourceField
* (josefina spec §22, D52): the Postgres SQL names them by their path and reads the row with to_jsonb.
* @return bool
**/
func (s *Josefina) RootAttribs() bool {
	return true
}

/**
* LikeSearch: Josefina searches with LIKE (jsql.LikeSearch): its SQL has no tsvector and its fulltext extension cannot be
* reached from jsql (CREATE INDEX takes neither a gin method nor an expression, and fulltext.match looks in one field,
* is pushed down only over a column and rejects a text with a single quote; jsql/spec.md, B16).
* @return bool
**/
func (s *Josefina) LikeSearch() bool {
	return true
}

/**
* LoadIndexes: Josefina has no pg_trgm: an index with method trgm is a plain sorted index of its column, and a search
* has no index (jsql.Indexer).
* @param model *jsql.Model, timeout ...time.Duration
* @return string, error
**/
func (s *Josefina) LoadIndexes(model *jsql.Model, timeout ...time.Duration) (string, error) {
	base := strings.ReplaceAll(model.Table, ".", "_")
	stmts := []string{}
	for _, idx := range model.Indexes {
		col, ok := model.GetColumn(idx.Name)
		if idx.Method != jsql.INDEX_TRGM || !ok || col.TypeColumn != jsql.COLUMN {
			continue
		}
		stmts = append(stmts, fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s_%s_idx ON %s USING BTREE (%s);", base, idx.Name, model.Table, idx.Name))
	}
	return strings.Join(stmts, "\n"), nil
}

/**
* ApplyIndexes: Runs the DDL of LoadIndexes in a transaction (jsql.IndexApplier): Josefina has no CONCURRENTLY nor
* search indexes, so it does not take the path of the Postgres driver it embeds.
* @param model *jsql.Model, timeout ...time.Duration
* @return error
**/
func (s *Josefina) ApplyIndexes(model *jsql.Model, timeout ...time.Duration) error {
	sql, err := s.LoadIndexes(model, timeout...)
	if err != nil || sql == "" || model.Db() == nil {
		return err
	}
	_, err = model.Db().SqlTx(nil, sql)
	return err
}

/**
* Test: Tests a connection (jsql.Tester): opens the database and runs the query
* @param ctx context.Context, connection jsql.Connection, query string
* @return error
**/
func (s *Josefina) Test(ctx context.Context, connection jsql.Connection, query string) error {
	db, err := connectTo(ctx, chain(connection.GetParams()))
	if err != nil {
		return err
	}
	return jsql.Probe(ctx, db, query)
}
