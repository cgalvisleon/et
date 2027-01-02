package jflow

import (
	"strings"
	"testing"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jwf"
)

/**
* TestCheckTransaction: solo pasos de datos, disparadores a mano o por llamada y ninguno que se detenga
* @param t *testing.T
**/
func TestCheckTransaction(t *testing.T) {
	config := func(tag, kind string, stop bool) et.Json {
		return et.Json{"transaction": true, "steps": et.Json{
			"n0": et.Json{"tag": TagDispatcherTrigger, "kind": KindTrigger},
			"n1": et.Json{"tag": tag, "kind": kind, "stop": stop},
		}}
	}
	if _, err := flowConfig(config("database:insert", KindDatabase, false)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]et.Json{
		"http":    config("http:request", KindAction, false),
		"espera":  config("delay", KindDelay, false),
		"cron":    config("cronjob:trigger", KindTrigger, false),
		"detiene": config("database:insert", KindDatabase, true),
	} {
		if _, err := flowConfig(bad); err == nil {
			t.Fatalf("%s: sin error", name)
		}
		bad["transaction"] = false
		if _, err := flowConfig(bad); err != nil {
			t.Fatalf("%s sin transacción: %v", name, err)
		}
	}
}

/**
* TestClosedInTx: usar un acceso cerrado, como función o por una de las suyas, es un error que lo nombra
* @param t *testing.T
**/
func TestClosedInTx(t *testing.T) {
	bindings := map[string]any{"fetch": ClosedInTx("fetch"), "event": ClosedInTx("event")}
	for name, code := range map[string]string{"fetch": `fetch("GET", "x")`, "event": `event.publish("x", {})`} {
		_, _, err := jwf.Run(code, bindings)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

/**
* TestCheckCallTx: dentro de una transacción solo se llama a otro activo, con transacción, del mismo módulo y esperándolo
* @param t *testing.T
**/
func TestCheckCallTx(t *testing.T) {
	run := Run{Scope: Scope{ModuleId: "m"}}
	good := &jwf.Flow{Tag: "x", AppId: "m", Transaction: true}
	if err := checkCallTx(run, good, jsql.ACTIVE, true); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"sin esperar":     checkCallTx(run, good, jsql.ACTIVE, false),
		"archivado":       checkCallTx(run, good, jsql.ARCHIVED, true),
		"sin transacción": checkCallTx(run, &jwf.Flow{AppId: "m"}, jsql.ACTIVE, true),
		"de otro módulo":  checkCallTx(run, &jwf.Flow{AppId: "n", Transaction: true}, jsql.ACTIVE, true),
	} {
		if err == nil {
			t.Fatalf("%s: sin error", name)
		}
	}
}
