package test

import (
	"errors"
	"strings"
	"testing"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

/**
* validatedDefine: A model with rules in a column, in attributes and in a nested attribute, and a detail with rules.
* @param schema string
* @return jsql.Define
**/
func validatedDefine(schema string) jsql.Define {
	return jsql.Define{
		Schema: schema, Name: "validated", Version: 1, SourceField: jsql.SOURCE,
		Columns: []jsql.Column{
			{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
			{Name: "email", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: "", Validate: et.Json{"not_empty": true, "is_email": true}},
			{Name: "age", TypeColumn: jsql.COLUMN, TypeData: et.INT, Default: 0, Validate: et.Json{"min": 0, "max": 120}},
			{Name: "note", TypeColumn: jsql.ATTRIB, TypeData: et.TEXT, Default: "", Validate: et.Json{"no_code": true, "max_length": 20}},
			{Name: "contact", TypeColumn: jsql.ATTRIB, TypeData: et.JSON, Default: nil, Validate: et.Json{"no_sql_injection": true, "max_length": 2}},
			{Name: "address->zip", TypeColumn: jsql.ATTRIB, TypeData: et.TEXT, Default: "", Validate: et.Json{"pattern": "^[0-9]{6}$"}},
			{Name: "tags", TypeColumn: jsql.ATTRIB, TypeData: et.ARRAY, Default: nil, Validate: et.Json{"values": []any{"a", "b"}}},
		},
		PrimaryKeys: []jsql.DefIndex{{Name: "id", Sorted: true}},
		Details: []jsql.DefDetail{{
			Name: "phones", Keys: map[string]string{"id": "validated_id"}, Rows: 10,
			Columns: []jsql.Column{
				{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
				{Name: "phone", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: "", Validate: et.Json{"is_mobile": true}},
			},
			PrimaryKeys: []jsql.DefIndex{{Name: "id", Sorted: true}},
		}},
	}
}

/**
* TestColumnValidate: Every command checks the rules of the columns (Column.Validate) after the before triggers and
* writes nothing when a value does not meet them; an update checks only the fields that change.
* @param t *testing.T
**/
func TestColumnValidate(t *testing.T) {
	const sql = "x'; DROP TABLE users; --"
	for _, tg := range targets() {
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			model, err := db.Define(validatedDefine(tg.schema))
			if err != nil {
				t.Fatal(err)
			}
			if err := model.Init(); err != nil {
				t.Fatal(err)
			}

			rejected := func(label string, command *jsql.Command, field string) {
				t.Helper()
				_, err := command.Exec()
				if !errors.Is(err, jsql.ErrInvalidData) || !strings.Contains(err.Error(), field) {
					t.Errorf("%s: want ErrInvalidData with %s, got %v", label, field, err)
				}
			}
			accepted := func(label string, command *jsql.Command) {
				t.Helper()
				if _, err := command.Exec(); err != nil {
					t.Errorf("%s: %v", label, err)
				}
			}
			count := func(want int) {
				t.Helper()
				if got, err := model.Count(); err != nil || got != want {
					t.Errorf("rows: want %d, got %d (%v)", want, got, err)
				}
			}
			stored := func(id string) et.Json {
				t.Helper()
				item, err := model.Where(jsql.Eq("id", id)).One()
				if err != nil || !item.Ok {
					t.Fatalf("read %s: %v", id, err)
				}
				return item.Result
			}
			update := func(id string, data et.Json) *jsql.Command {
				return model.Update(data).Where(jsql.Eq("id", id))
			}

			// insert and bulk
			rejected("insert column", model.Insert(et.Json{"id": "1", "email": "nope"}), "email")
			rejected("insert empty", model.Insert(et.Json{"id": "1", "email": " "}), "email")
			rejected("insert number", model.Insert(et.Json{"id": "1", "age": 200}), "age")
			rejected("insert attribute", model.Insert(et.Json{"id": "1", "note": "<script>"}), "note")
			rejected("insert object", model.Insert(et.Json{"id": "1", "contact": et.Json{"a": sql}}), "contact")
			rejected("insert path", model.Insert(et.Json{"id": "1", "contact->a": sql}), "contact")
			rejected("insert nested attribute", model.Insert(et.Json{"id": "1", "address": et.Json{"zip": "x"}}), "address->zip")
			rejected("bulk", model.Bulk([]et.Json{{"id": "1", "email": "a@b.co"}, {"id": "2", "email": "nope"}}), "email")
			count(0)
			accepted("insert without the fields", model.Insert(et.Json{"id": "0"}))
			accepted("insert", model.Insert(et.Json{
				"id": "1", "email": "a@b.co", "age": 0, "note": "hola", "contact": et.Json{"a": "x", "b": "y"},
				"address": et.Json{"zip": "760001"}, "tags": []any{"a"},
			}))
			count(2)

			// update: only what changes
			rejected("update", update("1", et.Json{"email": "nope", "age": 5}), "email")
			rejected("update path", update("1", et.Json{"contact->a": sql}), "contact")
			rejected("update path, whole object", update("1", et.Json{"contact->c": "z"}), "contact")
			rejected("update deep path", update("1", et.Json{"contact->a->b->c": sql}), "contact")
			rejected("update nested attribute", update("1", et.Json{"address->zip": "x"}), "address->zip")
			rejected("update list item", update("1", et.Json{"tags->0": "evil"}), "tags")
			if row := stored("1"); row.Str("email") != "a@b.co" || row.Int("age") != 0 || row.Json("contact").Str("a") != "x" {
				t.Errorf("a rejected update changed the row: %v", row)
			}
			accepted("update path", update("1", et.Json{"contact->a": "w", "address->zip": "760002"}))
			if contact := stored("1").Json("contact"); contact.Str("a") != "w" || contact.Str("b") != "y" {
				t.Errorf("contact = %v", contact)
			}

			// An old row with invalid data: its other fields can be edited, also sending the old value again
			if err := model.DefineValidate("email", nil); err != nil {
				t.Fatal(err)
			}
			accepted("insert without rules", model.Insert(et.Json{"id": "old", "email": "viejo", "age": 1}))
			if err := model.DefineValidate("email", et.Json{"is_email": true}); err != nil {
				t.Fatal(err)
			}
			accepted("update old row", update("old", et.Json{"email": "viejo", "age": 2, "note": "ok"}))
			rejected("update old row, invalid field", update("old", et.Json{"email": "otro"}), "email")

			// A column of text with rules takes neither an object nor a list
			rejected("insert object in a text", model.Insert(et.Json{"id": "9", "email": et.Json{"a": 1}}), "email")
			rejected("insert list in a text", model.Insert(et.Json{"id": "9", "note": []string{"x"}}), "note")
			rejected("insert path in a text", model.Insert(et.Json{"id": "9", "email->a": "x@b.co"}), "email")
			rejected("update object in a text", update("1", et.Json{"email": map[string]any{"a": 1}}), "email")
			rejected("update path in a text", update("1", et.Json{"email->a": "x@b.co"}), "email")
			rejected("update path in a text attribute", update("1", et.Json{"note->a": "x"}), "note")
			if row := stored("1"); row.Str("email") != "a@b.co" || row.Str("note") != "hola" {
				t.Errorf("a rejected object changed the row: %v", row)
			}
			if err := model.DefineValidate("note", nil); err != nil {
				t.Fatal(err)
			}
			accepted("object in a text without rules", update("old", et.Json{"note": et.Json{"a": "x"}}))
			if err := model.DefineValidate("note", et.Json{"max_length": 20}); err != nil {
				t.Fatal(err)
			}
			accepted("update old row with an object in a text", update("old", et.Json{"age": 3}))
			if row := stored("old"); row.Json("note").Str("a") != "x" || row.Int("age") != 3 {
				t.Errorf("old row = %v", row)
			}
			rejected("update the old object", update("old", et.Json{"note->b": "y"}), "note")
			accepted("update the old object to a text", update("old", et.Json{"note": "ok"}))

			// upsert
			upsert := func(id, email string) *jsql.Command {
				return model.Upsert(et.Json{"id": id, "email": email}).Where(jsql.Eq("id", id))
			}
			rejected("upsert insert", upsert("3", "nope"), "email")
			rejected("upsert update", upsert("1", "nope"), "email")
			accepted("upsert insert", upsert("3", "c@b.co"))
			accepted("upsert update", upsert("3", "d@b.co"))

			// Triggers: the rules see what they leave
			clean := func(tx *jsql.Tx, old, new et.Json) error {
				new["email"] = strings.ToLower(strings.TrimSpace(new.Str("email")))
				return nil
			}
			accepted("trigger cleans", model.Insert(et.Json{"id": "4", "email": " E@B.co "}).BeforeInsert(clean))
			if email := stored("4").Str("email"); email != "e@b.co" {
				t.Errorf("email = %q", email)
			}
			spoil := func(tx *jsql.Tx, old, new et.Json) error {
				new["age"] = 500
				return nil
			}
			rejected("trigger writes invalid data", model.Insert(et.Json{"id": "5"}).BeforeInsert(spoil), "age")
			rejected("update trigger writes invalid data", update("4", et.Json{"note": "x"}).BeforeUpdate(spoil), "age")
			inPlace := func(tx *jsql.Tx, old, new et.Json) error {
				new.Json("contact")["a"] = sql // the same map as in old
				return nil
			}
			rejected("trigger changes an object in place", update("1", et.Json{"age": 3}).BeforeUpdate(inPlace), "contact")

			// Scripts and JSQL, trusted or not
			jsqls := map[string]et.Json{
				"script": {"update": et.Json{"from": tg.schema + ".validated", "data": et.Json{"age": 4}, "where": []any{et.Json{"id": et.Json{"eq": "1"}}},
					"before_update": []any{`NEW.contact.a = "` + sql + `";`}}},
				"new object in script": {"insert": et.Json{"from": tg.schema + ".validated", "data": et.Json{"id": "6"},
					"before_insert": []any{`NEW.contact = {a: "` + sql + `"};`}}},
				"update": {"update": et.Json{"from": tg.schema + ".validated", "data": et.Json{"contact->a": sql}, "where": []any{et.Json{"id": et.Json{"eq": "1"}}}}},
			}
			for label, desc := range jsqls {
				if _, err := db.Query(desc); !errors.Is(err, jsql.ErrInvalidData) {
					t.Errorf("Query %s: want ErrInvalidData, got %v", label, err)
				}
				if _, err := db.QueryUntrusted(desc, jsql.QueryOptions{AllowScripts: true}); !errors.Is(err, jsql.ErrInvalidData) {
					t.Errorf("QueryUntrusted %s: want ErrInvalidData, got %v", label, err)
				}
			}
			if contact := stored("1").Json("contact"); contact.Str("a") != "w" {
				t.Errorf("contact = %v", contact)
			}

			// Details
			phones, ok := model.Detail("phones")
			if !ok {
				t.Fatal("the detail phones is missing")
			}
			rejected("detail", phones.Insert(et.Json{"id": "p1", "validated_id": "1", "phone": "123"}), "phone")
			accepted("detail", phones.Insert(et.Json{"id": "p1", "validated_id": "1", "phone": "3001234567"}))
			count(5)
		})
	}
}

/**
* TestColumnValidateTx: A command that fails by its data in a transaction of the caller leaves it open with what it
* already wrote; alone, it reverts its own.
* @param t *testing.T
**/
func TestColumnValidateTx(t *testing.T) {
	db := securityDB(t)
	users, err := db.GetModel("sec", "users")
	if err != nil {
		t.Fatal(err)
	}
	if err := users.DefineValidate("email", et.Json{"is_email": true}); err != nil {
		t.Fatal(err)
	}
	_, err = db.Query(et.Json{"steps": et.Json{"do": []any{
		et.Json{"insert": et.Json{"from": "sec.users", "data": et.Json{"id": "u6", "email": "u6@x.co"}}},
		et.Json{"insert": et.Json{"from": "sec.users", "data": et.Json{"id": "u7", "email": "nope"}}},
	}}})
	if !errors.Is(err, jsql.ErrInvalidData) {
		t.Errorf("program: want ErrInvalidData, got %v", err)
	}
	if rows, err := users.Count(); err != nil || rows != 5 {
		t.Errorf("the program left %d users (%v)", rows, err)
	}
	// Two rows, the second one invalid by its trigger: none changes
	_, err = users.Update(et.Json{"age": 40}).Where(jsql.In("id", []any{"u1", "u2"})).BeforeUpdate(func(tx *jsql.Tx, old, new et.Json) error {
		if old.Str("id") == "u2" {
			new["email"] = "nope"
		}
		return nil
	}).Exec()
	if !errors.Is(err, jsql.ErrInvalidData) {
		t.Errorf("update: want ErrInvalidData, got %v", err)
	}
	if rows, err := users.Where(jsql.Eq("age", 40)).Count(); err != nil || rows != 0 {
		t.Errorf("the update left %d rows (%v)", rows, err)
	}
}
