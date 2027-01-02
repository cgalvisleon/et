package jflow

import (
	"fmt"
	"slices"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jwf"
	"github.com/cgalvisleon/et/logs"
	"github.com/dop251/goja"
)

// closedInTx: los accesos de et que no se usan dentro de una transacción: salen a otro servicio, esperan o no se pueden deshacer
var closedInTx = []string{"fetch", "fetchTls", "jrpc", "cache", "event", "sleep"}

// txTriggers: los disparadores de un flujo con transacción: a mano o llamado desde otro flujo o por su tag
var txTriggers = []string{"manual:trigger", TagDispatcherTrigger}

// txDenied: los pasos del catálogo que no van en un flujo con transacción; uno propio que lo intente falla al correr (closedInTx)
var txDenied = []string{
	"http:request", "rpc:call", "delay", "ia:agent", "data:migrate", "entity:record",
	"email:send", "email:otp", "sms:send", "sms:otp", "whatsapp:send", "whatsapp:otp", "otp:verify",
	"database:connect", "database:sql", "database:query", "database:upsert",
}

// TxWork: lo que comparten los flujos de una transacción. Values: lo que un acceso del Host guarda mientras dura
type TxWork struct {
	Values map[string]any
	checks []func() error
	failed error
}

/**
* BeforeCommit: Agrega una revisión de antes de guardar: con un error, no se guarda nada
* @param fn func() error
**/
func (s *TxWork) BeforeCommit(fn func() error) {
	s.checks = append(s.checks, fn)
}

/**
* check: Corre las revisiones de antes de guardar, en orden; el fallo de un flujo llamado vale aunque el script lo atrape
* @return error
**/
func (s *TxWork) check() error {
	if s.failed != nil {
		return s.failed
	}
	for _, fn := range s.checks {
		if err := fn(); err != nil {
			return err
		}
	}

	return nil
}

/**
* ClosedInTx: Un acceso cerrado dentro de una transacción: usarlo es un error que lo dice
* @param name string
* @return jwf.Binder
**/
func ClosedInTx(name string) jwf.Binder {
	return func(vm *goja.Runtime) goja.Value {
		closed := func() goja.Value {
			panic(vm.NewGoError(fmt.Errorf(MSG_TX_CLOSED, name)))
		}
		target := vm.ToValue(func(goja.FunctionCall) goja.Value { return closed() }).ToObject(vm)
		proxy := vm.NewProxy(target, &goja.ProxyTrapConfig{
			Get: func(*goja.Object, string, goja.Value) goja.Value { return closed() },
		})
		return vm.ToValue(proxy)
	}
}

/**
* checkTransaction: Revisa los pasos de un flujo con transacción: solo leen y escriben datos, y ninguno se detiene
* @param steps et.Json
* @return error
**/
func checkTransaction(steps et.Json) error {
	for id := range steps {
		step := steps.Json(id)
		tag := step.Str("tag")
		kind := step.Str("kind")
		trigger := kind == KindTrigger && !slices.Contains(txTriggers, tag)
		if trigger || slices.Contains(txDenied, tag) {
			return fmt.Errorf(MSG_TX_STEP, id, tag)
		}
		if step.Bool("stop") {
			return fmt.Errorf(MSG_TX_STOP, id)
		}
	}

	return nil
}

/**
* maxTransactions: Cuántos flujos con transacción corren a la vez: los del pool de la base menos uno
* @param db *jsql.DB
* @return int
**/
func maxTransactions(db *jsql.DB) int {
	// Cada uno ocupa una conexión hasta terminar y puede necesitar otra para leer: si ocuparan todas, se esperarían entre ellos
	conns := db.MaxOpenConns()
	return max(conns-1, 1)
}

/**
* checkCallTx: Revisa el flujo que otro llama dentro de su transacción: activo, también con transacción, del mismo módulo y esperando su respuesta
* @param run Run, flow *jwf.Flow, status string, await bool
* @return error
**/
func checkCallTx(run Run, flow *jwf.Flow, status string, await bool) error {
	if status != jsql.ACTIVE {
		return fmt.Errorf(MSG_TX_CALL_STATUS, flow.Tag)
	}
	if !flow.Transaction || flow.AppId != run.ModuleId {
		return fmt.Errorf(MSG_TX_CALL, flow.Tag)
	}
	if !await {
		return fmt.Errorf(MSG_TX_CALL_AWAIT, flow.Tag)
	}

	return nil
}

/**
* executeTx: Corre un flujo con transacción: guarda todo si termina bien o nada. Uno llamado por otro usa la del que lo llama, que es quien guarda
* @param run Run, flow *jwf.Flow, instance *jwf.Instance, ctx et.Json
* @return et.Json, error
**/
func (s *Store) executeTx(run Run, flow *jwf.Flow, instance *jwf.Instance, ctx et.Json) (result et.Json, err error) {
	// Los pasos pudieron guardarse antes de marcar el flujo
	steps := et.Json{}
	for id, step := range flow.Steps {
		steps[id] = et.Json{"tag": step.Tag, "kind": step.Kind, "stop": step.Stop}
	}
	if err := checkTransaction(steps); err != nil {
		return et.Json{}, err
	}

	// Un reintento seguiría en segundo plano, con la transacción ya cerrada
	flow.TotalAttempts = 0

	root := run.Tx == nil
	if root {
		s.txs <- struct{}{}
		defer func() { <-s.txs }()

		run.Tx = jsql.NewTx()
		run.Work = &TxWork{Values: map[string]any{}}
	}
	done := false
	defer func() {
		if !done {
			run.Tx.Rollback()
		}
	}()

	for key, value := range s.bindings(run) {
		instance.SetBinding(key, value)
	}
	for _, name := range closedInTx {
		instance.SetBinding(name, ClosedInTx(name))
	}

	// La ejecución se guarda al final, fuera de la transacción: también queda la que falló
	channels := channelsOf(run)
	var last et.Json
	console := newRunLog(instance.ID)
	instance.OnLog(console.add)
	instance.OnChange(func(data et.Json) {
		last = data
		if data.Str(jsql.STATUS) == string(jwf.DONE) {
			return
		}
		for _, channel := range channels {
			event.Publish(channel, data)
		}
	})

	result, err = instance.Run(ctx, true)
	if err == nil && instance.Status != jwf.DONE {
		err = fmt.Errorf(MSG_TX_NOT_DONE, instance.Status)
	}
	if err == nil && root {
		err = run.Work.check()
	}
	if err == nil && root {
		err = run.Tx.Commit()
	}
	done = err == nil
	if err != nil {
		// La causa es la del primero que falló, aunque un script la atrape y siga
		if run.Work.failed != nil {
			err = run.Work.failed
		}
		run.Work.failed = err
		run.Tx.Rollback()
		result = et.Json{}
	}

	save := func() {
		if last == nil {
			return
		}
		if err != nil {
			last[jsql.STATUS] = jwf.FAILED
			last["error"] = err.Error()
		}
		for _, channel := range channels {
			event.Publish(channel, last)
		}
		if flow.SaveInstances {
			// Lo guardado ya no se deshace: una ejecución sin registrar no es un error del flujo
			if _, errSave := s.upsertInstance(run.TenantId, flow.AppId, instance.ID, run.UserId, last); errSave != nil {
				logs.Error(errSave)
			}
		}
	}
	if root || err != nil {
		save()
	} else {
		// La de un flujo llamado, cuando el que lo llamó guarde
		run.Tx.OnCommit(save)
	}

	return result, err
}
