package jflow

import (
	"github.com/cgalvisleon/et/jsql"
	"testing"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jwf"
)

/**
* TestTriggerOf: el disparador por id, por tag y, sin ninguno, el dispatcher
* @param t *testing.T
**/
func TestTriggerOf(t *testing.T) {
	flow := &jwf.Flow{Triggers: []*jwf.Trigger{{Tag: "cronjob:trigger", StartId: "n1"}, {Tag: TagDispatcherTrigger, StartId: "n2"}}}
	cases := map[string]string{"n1": "n1", "cronjob:trigger": "n1", "": "n2"}
	for key, want := range cases {
		got, err := triggerOf(flow, key)
		if err != nil || got.StartId != want {
			t.Fatalf("%q: %v %v", key, got, err)
		}
	}
	if _, err := triggerOf(flow, "nx"); err == nil {
		t.Fatal("nx: sin error")
	}
	if _, err := triggerOf(&jwf.Flow{}, ""); err == nil {
		t.Fatal("sin disparadores: sin error")
	}
}

/**
* TestChainOf: la cadena solo sigue a una llamada entre flujos
* @param t *testing.T
**/
func TestChainOf(t *testing.T) {
	run := Run{FlowId: "c", Tags: et.Json{"source": CallSource, "call_chain": []any{"a", "b"}}}
	if got := chainOf(run); len(got) != 3 || got[2] != "c" {
		t.Fatalf("chain: %v", got)
	}
	run.Tags = et.Json{"call_chain": []any{"a"}}
	if got := chainOf(run); len(got) != 1 {
		t.Fatalf("sin source: %v", got)
	}
}

/**
* TestAllowed: el propio tenant, el público y los publicados
* @param t *testing.T
**/
func TestAllowed(t *testing.T) {
	if allowed("tenant:a", et.Json{"tenant_id": "tenant:a"}) != nil || allowed("tenant:a", et.Json{"tenant_id": PublicTenantId}) != nil {
		t.Fatal("propio o público")
	}
	if allowed("tenant:a", et.Json{"tenant_id": "tenant:b", "public": true}) != nil {
		t.Fatal("publicado")
	}
	if allowed("tenant:a", et.Json{"tenant_id": "tenant:b"}) == nil {
		t.Fatal("ajeno sin error")
	}
}

/**
* TestParamsOfTriggers: la lista de textos y la fecha de un schedule
* @param t *testing.T
**/
func TestParamsOfTriggers(t *testing.T) {
	if got := paramList(et.Json{"x": "a, b,,a"}, "x"); len(got) != 2 {
		t.Fatalf("lista: %v", got)
	}
	if _, err := atOf("2030-01-02T03:04"); err != nil {
		t.Fatal(err)
	}
	if _, err := atOf("mañana"); err == nil {
		t.Fatal("fecha mala sin error")
	}
}

/**
* TestFlowColumns: las columnas del proyecto van en su modelo de flujos, con índice; sin ellas, la definición no cambia
* @param t *testing.T
**/
func TestFlowColumns(t *testing.T) {
	base := flowsDefinition("a")
	own := flowsDefinition("a", text(jsql.KIND))
	if len(own.Columns) != len(base.Columns)+1 || len(own.Indexes) != len(base.Indexes)+1 {
		t.Fatalf("columnas %d y %d, índices %d y %d", len(base.Columns), len(own.Columns), len(base.Indexes), len(own.Indexes))
	}
	last := own.Indexes[len(own.Indexes)-1].Name
	if last != jsql.KIND {
		t.Fatalf("falta el índice de la columna propia: %s", last)
	}
}
