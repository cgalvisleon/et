package jsql

import (
	"strings"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
)

/**
* TestSqlParseMysql: DB.Sql on MySQL escapes the backslash of a text argument, so \' cannot close the literal (S5);
* every other engine keeps the same text as SQLParse.
* @param t *testing.T
**/
func TestSqlParseMysql(t *testing.T) {
	attack := `\' OR 1=1 -- `
	got := sqlParseFor(DriverMysql, "SELECT * FROM t WHERE name = $1", attack)
	want := `SELECT * FROM t WHERE name = '\\'' OR 1=1 -- '`
	if got != want {
		t.Errorf("mysql: got %s, want %s", got, want)
	}
	for _, driver := range []string{DriverPostgres, DriverSqlite, DriverMssql, DriverOracle, DriverJosefina} {
		if got, want := sqlParseFor(driver, "SELECT $1, $2", "O'Neil", 7), sqlParse("SELECT $1, $2", "O'Neil", 7); got != want {
			t.Errorf("%s: got %s, want %s", driver, got, want)
		}
	}
	if got := sqlParseFor(DriverMysql, "SELECT $1, $2", 7, nil); got != "SELECT 7, NULL" {
		t.Errorf("mysql non-text: %s", got)
	}
}

/**
* TestAdminMysqlEscape: The administration descriptors of MySQL escape names and passwords (S3).
* @param t *testing.T
**/
func TestAdminMysqlEscape(t *testing.T) {
	db := &DB{Driver: DriverMysql, Schemas: map[string]*Schema{}}
	cases := []struct {
		op, kind, name string
		desc           et.Json
		want           string
	}{
		{"drop", "user", "x'; DROP DATABASE prod; -- ", et.Json{}, `DROP USER 'x''; DROP DATABASE prod; -- '`},
		{"drop", "user", `x\'`, et.Json{}, `DROP USER 'x\\'''`},
		{"drop", "database", "a`; DROP DATABASE b; -- ", et.Json{}, "DROP DATABASE `a``; DROP DATABASE b; -- `"},
		{"create", "user", "app", et.Json{"password": `p\'; DROP USER root; -- `}, `CREATE USER 'app' IDENTIFIED BY 'p\\''; DROP USER root; -- '`},
		{"drop", "user", "app", et.Json{}, "DROP USER 'app'"},
	}
	for _, c := range cases {
		got, err := db.adminSQL(c.op, c.kind, c.name, c.desc)
		if err != nil {
			t.Fatalf("%s %s: %v", c.op, c.kind, err)
		}
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%s %s %q: got %v, want %s", c.op, c.kind, c.name, got, c.want)
		}
	}

	jf := &DB{Driver: DriverJosefina, Schemas: map[string]*Schema{}}
	got, _ := jf.adminSQL("create", "user", "app", et.Json{"password": "it's"})
	if got[0] != `CREATE USER "app" WITH PASSWORD 'it''s'` {
		t.Errorf("josefina password: %v", got)
	}
}

/**
* TestAdminPostgresScram: create/alter user on Postgres sends the SCRAM-SHA-256 verifier, not the password, so the
* server log does not keep it (S19); a hash or a non-ASCII password goes as it is.
* @param t *testing.T
**/
func TestAdminPostgresScram(t *testing.T) {
	pg := &DB{Driver: DriverPostgres, Schemas: map[string]*Schema{}}
	for _, op := range []string{"create", "alter"} {
		got, err := pg.adminSQL(op, "user", "app", et.Json{"password": "it's secret"})
		if err != nil {
			t.Fatal(err)
		}
		prefix := strings.ToUpper(op) + ` USER "app" WITH PASSWORD 'SCRAM-SHA-256$4096:`
		if len(got) != 1 || !strings.HasPrefix(got[0], prefix) || strings.Contains(got[0], "secret") {
			t.Errorf("%s: %v", op, got)
		}
		verifier := strings.TrimSuffix(strings.TrimPrefix(got[0], strings.ToUpper(op)+` USER "app" WITH PASSWORD '`), "'")
		if !pgHashed.MatchString(verifier) {
			t.Errorf("%s: not a verifier Postgres takes: %s", op, verifier)
		}
	}
	// Known answer: the verifier of the RFC 7677 example (password pencil, salt W22ZaJ0SNY7soEsUEjb6gQ==, 4096 rounds).
	salt := []byte{0x5b, 0x6d, 0x99, 0x68, 0x9d, 0x12, 0x35, 0x8e, 0xec, 0xa0, 0x4b, 0x14, 0x12, 0x36, 0xfa, 0x81}
	want := "SCRAM-SHA-256$4096:W22ZaJ0SNY7soEsUEjb6gQ==$WG5d8oPm3OtcPnkdi4Uo7BkeZkBFzpcXkuLmtbsT4qY=:wfPLwcE6nTWhTAmQ7tl2KeoiWGPlZqQxSrmfPwDl2dU="
	if got := scramVerifierWith("pencil", salt); got != want {
		t.Errorf("verifier: got %s, want %s", got, want)
	}
	for _, kept := range []string{"md5" + strings.Repeat("a1", 16), want, "contraseña"} {
		if got := scramVerifier(kept); got != kept {
			t.Errorf("%s: changed to %s", kept, got)
		}
	}
}

/**
* TestNumberLiteral: Only numbers become bare SQL numbers (S4, S18).
* @param t *testing.T
**/
func TestNumberLiteral(t *testing.T) {
	ok := map[any]string{5: "5", int64(-3): "-3", 2.5: "2.5", "10": "10", " 1e3 ": "1e3", ".5": ".5"}
	for in, want := range ok {
		if got, isNumber := numberLiteral(in); !isNumber || got != want {
			t.Errorf("%v: got %q %v", in, got, isNumber)
		}
	}
	for _, in := range []any{"1 OR 1=1", "0x10", "NaN", "Inf", true, []any{1}, et.Json{"a": 1}, "1); DROP TABLE t; --"} {
		if got, isNumber := numberLiteral(in); isNumber {
			t.Errorf("%v: accepted as %q", in, got)
		}
	}
}

/**
* TestRedactSQL: With DB_DEBUG_VALUES=false the debug log hides text literals (S16).
* @param t *testing.T
**/
func TestRedactSQL(t *testing.T) {
	got := redactSQL(`UPDATE u SET password = 'it''s secret', note = 'a\'b' WHERE id = 7`)
	want := `UPDATE u SET password = '?', note = '?' WHERE id = 7`
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

/**
* TestMaskSecrets: ToJson and the scripts' getParams show *** instead of the password, keeping the key (S1).
* @param t *testing.T
**/
func TestMaskSecrets(t *testing.T) {
	params := et.Json{"user": "app", "password": "s3cret", "host": "db"}
	got := maskSecrets(params)
	if got.Str("password") != secretMask || got.Str("user") != "app" {
		t.Errorf("masked: %v", got)
	}
	if params.Str("password") != "s3cret" {
		t.Errorf("the original params changed: %v", params)
	}
	if _, ok := maskSecrets(et.Json{"file": "x.db"})["password"]; ok {
		t.Errorf("a missing password was added")
	}
}

/**
* TestFormatNumberCap: A number template with an absurd decimals argument stays small (S19).
* @param t *testing.T
**/
func TestFormatNumberCap(t *testing.T) {
	start := time.Now()
	got, _ := formatNumber(1.5, "1000000000", "").(string)
	if len(got) > 200 || time.Since(start) > time.Second {
		t.Errorf("decimals not capped: %d chars in %v", len(got), time.Since(start))
	}
	if formatNumber(1234.5, "2", "") != "1.234,50" {
		t.Errorf("format changed: %v", formatNumber(1234.5, "2", ""))
	}
}

/**
* TestForbiddenCalls: The plan check of ReadOnlyQuery finds the functions that run SQL from text or change the role,
* but not their names inside a string literal (S8).
* @param t *testing.T
**/
func TestForbiddenCalls(t *testing.T) {
	forbidden := []string{
		"query_to_xml('select 1'::text, true, false, ''::text)",
		"pg_catalog.ts_stat('select x from t'::text)",
		`"set_config"('role'::text, 'postgres'::text, true)`,
		"pg_advisory_lock(1)",
		"lo_import('/etc/passwd'::text)",
	}
	for _, text := range forbidden {
		if _, ok := forbiddenIn(map[string]any{"Output": []any{text}}); !ok {
			t.Errorf("not found: %s", text)
		}
	}
	allowed := []string{"'query_to_xml('::text", "upper(name)", "my_set_config_x(1)", "count(*)"}
	for _, text := range allowed {
		if name, ok := forbiddenIn(map[string]any{"Output": []any{text}}); ok {
			t.Errorf("%s: flagged %s", text, name)
		}
	}
}

/**
* TestCheckDDL: Names that reach the DDL as they are must be identifiers (S7).
* @param t *testing.T
**/
func TestCheckDDL(t *testing.T) {
	model := &Model{Name: "users", Schema: "public", Columns: []*Column{{Name: "email", TypeColumn: COLUMN}}}
	if err := model.checkDDL(); err != nil {
		t.Fatal(err)
	}
	bad := []*Model{
		{Name: "users; DROP TABLE x", Schema: "public"},
		{Name: "users", Schema: "public", Columns: []*Column{{Name: "a b", TypeColumn: COLUMN}}},
		{Name: "users", Schema: "public", Indexes: []*Index{{Name: "email); DROP TABLE x; --"}}},
	}
	for _, m := range bad {
		if err := m.checkDDL(); err == nil || !strings.Contains(err.Error(), "users") {
			t.Errorf("accepted: %+v (%v)", m, err)
		}
	}
	attrib := &Model{Name: "users", Schema: "public", Columns: []*Column{{Name: "first name", TypeColumn: ATTRIB}}}
	if err := attrib.checkDDL(); err != nil {
		t.Errorf("an attribute name never reaches the DDL: %v", err)
	}
}
