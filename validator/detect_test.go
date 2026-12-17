package validator

import (
	"strings"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
)

// plainTexts: what neither IsSQL nor IsCode may reject
var plainTexts = []string{
	"", "O'Brien", "D'Angelo y O'Neil", "seleccione un producto", "select a product", "select a product from the list",
	"Select product(s) from the catalog", "drop-down", "a drop in the ocean", "drop table reservations at noon",
	"actualice la tabla de precios", "update the table of prices", "update your profile, set up the alarm",
	"insert the coin into the slot", "delete from the list what you do not need", "create user account",
	"Create user accounts with admin rights", "the student union will select a committee", "grant all access to users",
	"ana.gil+x@mail.example.com", "https://example.com/a?b=1&c=2#d", "https://x.com/select?from=users&order=asc",
	"Bogotá -- Medellín", "Firma\n--\nCesar", "Barrio 'El Prado' #12", "the dogs' and cats' food", "'A' or 'B'",
	"rock 'n' roll", "una pausa de 5; después, sigue", "100% algodón & lana", "precio: $ 10.000 (IVA incluido)",
	"US$(100)", "Aprendí JavaScript: fácil", "sleep (8 horas)", "5 < 6 y 7 > 3", "correo <ana@example.com>",
	"función principal (nueva)", "sistema operativo", "etc.../otros", "el gato cat come", "php y node son lenguajes",
	"sudo mucho al correr", "I'm online = yes", "it's 5 or 6", "entre 2 y 3 or more", "execute the plan",
	"Having 2 kids", "10 and 20 items", "{\"a\": \"b\"}", "ñandú; select the best", "el 'plan'; después", "true or false", "Paco (jefe) -- Ana", "Título\n-----", "5 or 6", "replace into the box",
	"O’Brien", "O\u02bcBrien", "Reunión “importante”", "los ‘favoritos’ – y más…", "“Casa” and “Finca”", "cuesta $50.000; aparte el envío", "$ 20 or $ 30",
}

/**
* TestIsSQL: Statements and injections that IsSQL detects and plain texts it lets pass
**/
func TestIsSQL(t *testing.T) {
	for _, text := range []string{
		"' OR '1'='1", "' OR 1=1 --", "' or ''='", "x' OR 1=1#", "admin'--", "admin' #", "' OR 1", "' OR 'a' LIKE 'a", "x') OR ('a'='a",
		"' AND 1=CONVERT(int, @@version)", "' or email is not null", "\" or \"\"=\"", "1 OR 1=1", "1 or x=x", "5) or (1=1", "0 or not 1=2", "'='",
		"1; DROP TABLE t", "x'; DROP TABLE t; --", "'; insert into t values (1)", "DROP TABLE clientes", "drop table if exists a, b cascade", "DROP\tTABLE\n\"public\".\"t\"",
		"1 UNION SELECT null, null", "' UNION ALL SELECT 1,2", "1/**/UNION/**/SELECT/**/1", "1 union(select 1)", "1e0UNION SELECT 1",
		"SELECT * FROM users", "select password from users where id = 1", "select a, b as c from s.t u order by 1", "(select count(*) from users)", "select version()",
		"id in (select id from t)", "1 and (select substring(password,1,1) from users limit 1)='a'",
		"insert into users (name) values ('x')", "UPDATE users SET role = 'admin'", "delete from users", "delete from users where id=1",
		"truncate table t", "alter table t drop column c", "create table t (id int)", "create or replace function f() returns int", "grant all privileges on db to ana",
		"pg_sleep(5)", "1; select pg_sleep(5)", "sleep(5)", "benchmark(1000000, md5(1))", "'; waitfor delay '0:0:5'--", "exec xp_cmdshell 'dir'", "exec master..xp_dirtree 'x'",
		"1 --", "--", "/* */", "\\'", "a\x00b", "x' order by 3", "'||(select password from t)||'", "into outfile '/tmp/x'", "'||1||'", "1 or true", "1;select 1", "' or not false -- x", "1)-- x", "replace into t values (1)",
		"’ or 1=1 --", "\u02bc; drop table t", "‘ OR ‘a’=’a", "“ or “”=“", "x\u02b9; delete from t", "admin’--", "＇ or 1", "select table_name from information_schema.tables",
	} {
		if !IsSQL(text) {
			t.Errorf("IsSQL(%q) = false", text)
		}
	}
	for _, text := range plainTexts {
		if IsSQL(text) {
			t.Errorf("IsSQL(%q) = true", text)
		}
	}
}

/**
* TestIsCode: Code and commands that IsCode detects and plain texts it lets pass
**/
func TestIsCode(t *testing.T) {
	for _, text := range []string{
		"<script>alert(1)</script>", "<SCRIPT src=x", "< script >", "</script>", "<img src=x onerror=alert(1)>", "<img/src=x/onerror=a>", "<svg/onload=alert(1)>", "<b>x</b>", "<br/>",
		"<a href='x'>", "<x onclick=alert(1)>", "\" onmouseover=\"alert(1)", "<!-- x -->", "<?php echo 1 ?>", "<?= 1 ?>", "<% x %>", "<iframe", "<style>",
		"javascript:alert(1)", "JavaScript: alert(1)", "vbscript:msgbox", "data:text/html,x", "{{7*7}}", "${7*7}", "#{7*7}", "{% if x %}",
		"eval(x)", "document.cookie", "window.location", "function f() { return 1 }", "(a) => a", "setTimeout(x)",
		"$(id)", "$(cat /etc/passwd)", "`id`", "a && b", "a || b", "ls | sh", "../x", "..\\x", "a/../../b", "rm -rf /", "x; cat /etc/passwd", "x\ncurl http://x.com", "; whoami",
		"sudo rm x", "cmd.exe /c dir", "powershell -enc x", "> /dev/null", "/bin/sh", "a\x00b", "a\x1b[31m",
	} {
		if !IsCode(text) {
			t.Errorf("IsCode(%q) = false", text)
		}
	}
	for _, text := range plainTexts {
		if IsCode(text) {
			t.Errorf("IsCode(%q) = true", text)
		}
	}
}

/**
* TestSafeNested: NoSqlInjection and NoCode go through lists, objects and keys (V4); what is too deep is rejected
**/
func TestSafeNested(t *testing.T) {
	sql := func(c *Condition) { c.NoSqlInjection() }
	code := func(c *Condition) { c.NoCode() }
	attack := "x'; DROP TABLE t; --"
	clean := et.Json{"name": "O'Brien", "qty": 5, "on": true, "at": time.Now(), "none": nil, "tags": []any{"a", et.Json{"b": 1.5}}}

	for _, value := range []any{"O'Brien", "", nil, 5, 1.5, true, time.Now(), []byte("a"), []int{1}, []string{"a"}, clean, []et.Json{clean}, map[string]any(clean)} {
		check(t, "noSqlInjection", sql, value, true)
		check(t, "noCode", code, value, true)
	}
	for _, value := range []any{attack, []byte(attack), []string{"a", attack}, []any{1, attack}, et.Json{"a": attack}, et.Json{attack: 1},
		map[string]any{"a": []any{et.Json{"b": attack}}}, []et.Json{{"a": map[string]string{"b": attack}}}} {
		check(t, "noSqlInjection", sql, value, false)
	}
	check(t, "noCode", code, et.Json{"a": []any{"<script>"}}, false)
	check(t, "noSqlInjection", sql, et.Json{"a": struct{ B string }{attack}}, false)

	nested := func(levels int) any {
		var value any = "a"
		for range levels {
			value = []any{value}
		}
		return value
	}
	check(t, "noSqlInjection", sql, nested(maxDepth), true)
	check(t, "noSqlInjection", sql, nested(maxDepth+1), false)
	cycle := et.Json{}
	cycle["self"] = cycle
	check(t, "noCode", code, cycle, false)
}

/**
* TestDetectLongText: A long text takes a time proportional to its length
**/
func TestDetectLongText(t *testing.T) {
	elapsed := func(size int) time.Duration {
		text := strings.Repeat("' or a (select <b ", size)
		start := time.Now()
		IsSQL(text)
		IsCode(text)
		return time.Since(start)
	}
	short, long := elapsed(2_000), elapsed(20_000)
	t.Logf("36 KB: %s, 360 KB: %s", short, long)
	if long > 40*short+time.Second {
		t.Errorf("36 KB: %s, 360 KB: %s", short, long)
	}
}
