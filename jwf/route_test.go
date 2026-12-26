package jwf

import (
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
)

/**
* routeFlow: start → check (condition, two outputs) and only check[0] → yes; check[1] has no connection
**/
func routeFlow(t *testing.T) *Flow {
	script := func(code string) []any {
		return []any{et.Json{"code": code, "language": LANGUAGE_JAVASCRIPT}}
	}
	step := func(id string, kind Kind, outputs int, code string) et.Json {
		return et.Json{"id": id, "kind": kind, "tag": id, "version": "1.0.0", "title": id, "definition": script(code), "params": et.Json{}, "inputs": 1, "outputs": outputs}
	}
	conn := func(id, from string, index int, to string) et.Json {
		return et.Json{
			"id":     id,
			"kind":   PortOutput,
			"source": et.Json{"steper_id": from, "port": PortOutput, "index": index},
			"target": et.Json{"steper_id": to, "port": "input", "index": 0},
		}
	}
	flow, err := LoadFlow(et.Json{
		"id":      "flow:route",
		"tag":     "route",
		"name":    "route",
		"version": "1.0.0",
		"steps": et.Json{
			"start": step("start", KindTrigger, 1, ``),
			"check": step("check", KindCondition, 2, `goTo(ctx.Bool("ok") ? 0 : 1)`),
			"yes":   step("yes", KindAction, 1, `ctx.Set("yes", true)`),
		},
		"connections": []any{conn("c1", "start", 0, "check"), conn("c2", "check", 0, "yes")},
		"triggers":    []any{et.Json{"tag": "start", "start_id": "start"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return flow
}

/**
* TestGoToWithoutConnection: an output chosen with goTo that has no connection ends the run at that step; it does not
* fall back to the connection of output 0
**/
func TestGoToWithoutConnection(t *testing.T) {
	for _, tc := range []struct {
		ok      bool
		wantYes bool
	}{
		{true, true},
		{false, false},
	} {
		flow := routeFlow(t)
		instance := flow.NewInstance("", "", flow.Name, et.Json{}, flow.Triggers[0], "")
		if _, err := instance.Run(et.Json{"ok": tc.ok}, true); err != nil {
			t.Fatalf("ok=%v: %v", tc.ok, err)
		}
		if got := instance.Ctx.Bool("yes"); got != tc.wantYes {
			t.Errorf("ok=%v: yes = %v, want %v", tc.ok, got, tc.wantYes)
		}
		if instance.Status != DONE {
			t.Errorf("ok=%v: status = %v, want %v", tc.ok, instance.Status, DONE)
		}
	}
}

/**
* TestGoToFromLastStep: a condition whose output 0 has no connection is the last step until it runs; if it chooses with
* goTo an output that has one (only the false branch connected), the run follows it
**/
func TestGoToFromLastStep(t *testing.T) {
	step := func(id string, kind Kind, outputs int, code string) et.Json {
		definition := []any{et.Json{"code": code, "language": LANGUAGE_JAVASCRIPT}}
		return et.Json{"id": id, "kind": kind, "tag": id, "version": "1.0.0", "title": id, "definition": definition, "params": et.Json{}, "inputs": 1, "outputs": outputs}
	}
	conn := func(id, from string, index int, to string) et.Json {
		return et.Json{
			"id":     id,
			"kind":   PortOutput,
			"source": et.Json{"steper_id": from, "port": PortOutput, "index": index},
			"target": et.Json{"steper_id": to, "port": "input", "index": 0},
		}
	}
	for _, tc := range []struct {
		ok     bool
		wantNo bool
	}{
		{true, false},
		{false, true},
	} {
		flow, err := LoadFlow(et.Json{
			"id":      "flow:route:false",
			"tag":     "route",
			"name":    "route",
			"version": "1.0.0",
			"steps": et.Json{
				"start": step("start", KindTrigger, 1, ``),
				"check": step("check", KindCondition, 2, `goTo(ctx.Bool("ok") ? 0 : 1)`),
				"no":    step("no", KindAction, 1, `ctx.Set("no", true)`),
			},
			"connections": []any{conn("c1", "start", 0, "check"), conn("c2", "check", 1, "no")},
			"triggers":    []any{et.Json{"tag": "start", "start_id": "start"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		instance := flow.NewInstance("", "", flow.Name, et.Json{}, flow.Triggers[0], "")
		if _, err := instance.Run(et.Json{"ok": tc.ok}, true); err != nil {
			t.Fatalf("ok=%v: %v", tc.ok, err)
		}
		if got := instance.Ctx.Bool("no"); got != tc.wantNo {
			t.Errorf("ok=%v: no = %v, want %v", tc.ok, got, tc.wantNo)
		}
		if instance.Status != DONE {
			t.Errorf("ok=%v: status = %v, want %v", tc.ok, instance.Status, DONE)
		}
	}
}

/**
* TestInstanceError: a step that fails leaves its message in the instance's Error, awaited or in the background (before,
* only the step had it and Error stayed empty)
**/
func TestInstanceError(t *testing.T) {
	for _, await := range []bool{true, false} {
		flow := routeFlow(t)
		flow.Steps["yes"].Definition[0].Code = `throw new Error("no se pudo escribir")`
		instance := flow.NewInstance("", "", flow.Name, et.Json{}, flow.Triggers[0], "")
		_, err := instance.Run(et.Json{"ok": true}, await)
		if await && err == nil {
			t.Fatalf("await=%v: no error", await)
		}
		for range 100 {
			if instance.getStatus() == FAILED {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := instance.getError(); got != "no se pudo escribir" {
			t.Errorf("await=%v: Error = %q (status %v)", await, got, instance.getStatus())
		}
	}
}

/**
* TestErrorPortByNodeKey: the error port of a node runs its target also when the node's id is the catalog step's
* (error:throw) and not its key in the flow (the connections name the key), and the run stays failed
**/
func TestErrorPortByNodeKey(t *testing.T) {
	script := func(code string) []any {
		return []any{et.Json{"code": code, "language": LANGUAGE_JAVASCRIPT}}
	}
	node := func(id string, kind Kind, code string) et.Json {
		return et.Json{"id": id, "kind": kind, "tag": id, "version": "1.0.0", "title": id, "definition": script(code), "params": et.Json{}, "inputs": 1, "outputs": 1}
	}
	flow, err := LoadFlow(et.Json{
		"id":      "flow:error:port",
		"tag":     "error-port",
		"name":    "error port",
		"version": "1.0.0",
		"steps": et.Json{
			"start":  node("start:trigger", KindTrigger, ``),
			"boom":   node("error:throw", KindAction, `throw new Error("boom")`),
			"caught": node("data:set", KindAction, `ctx.Set("caught", true)`),
		},
		"connections": []any{
			et.Json{"id": "c1", "kind": PortOutput, "source": et.Json{"steper_id": "start", "port": PortOutput, "index": 0}, "target": et.Json{"steper_id": "boom", "port": "input", "index": 0}},
			et.Json{"id": "c2", "kind": PortError, "source": et.Json{"steper_id": "boom", "port": PortError, "index": 0}, "target": et.Json{"steper_id": "caught", "port": "input", "index": 0}},
		},
		"triggers": []any{et.Json{"tag": "start:trigger", "start_id": "start"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	instance := flow.NewInstance("", "", flow.Name, et.Json{}, flow.Triggers[0], "")
	_, err = instance.Run(et.Json{}, true)
	if err == nil || err.Error() != "boom" {
		t.Fatalf("err = %v", err)
	}
	if !instance.Ctx.Bool("caught") || instance.getStatus() != FAILED {
		t.Errorf("caught = %v, status %v", instance.Ctx["caught"], instance.getStatus())
	}
}
