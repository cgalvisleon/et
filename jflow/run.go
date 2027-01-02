package jflow

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jwf"
)

// CallSource: el source de los tags de una ejecución que otro flujo llamó con flows.run
const CallSource = "flow"

// Los límites de una ejecución: líneas de consola y profundidad de llamadas entre flujos (FLOW_CALL_DEPTH)
const (
	maxRunLogs       = 500
	defaultCallDepth = 5
)

/**
* flowOf: Una fila de flujo como flujo de jwf
* @param row et.Json
* @return *jwf.Flow, error
**/
func flowOf(row et.Json) (*jwf.Flow, error) {
	config := row.Json("config")
	config["steps"] = WithScripts(config.Json("steps"))
	flow, err := jwf.LoadFlow(config)
	if err != nil {
		return nil, err
	}
	if flow == nil {
		return nil, errors.New(MSG_FLOW_NOT_FOUND)
	}

	flow.ID = row.Str(jsql.ID)
	flow.Tag = row.Str("tag")
	flow.Name = row.Str("name")
	flow.Description = row.Str("description")
	flow.Version = row.Str("version")
	flow.CreatedAt = row.Time(jsql.CREATED_AT)
	flow.UpdatedAt = row.Time(jsql.UPDATED_AT)
	flow.AppId = row.Str(MODULE_ID) // jwf.Flow no tiene módulo: AppId lleva el module_id
	flow.AuditLog = []et.Json{}
	if flow.ID == "" {
		return nil, errors.New(MSG_FLOW_NOT_FOUND)
	}
	if flow.Steps == nil {
		flow.Steps = make(map[string]*jwf.Step)
	}
	if flow.TimeAwait == 0 {
		flow.TimeAwait = time.Minute
	}

	for id, step := range flow.Steps {
		if step == nil {
			delete(flow.Steps, id)
			continue
		}
		if step.ID == "" {
			step.ID = id
		}
		step.OwnerId = flow.ID
		step.Up()
	}

	// Sin disparadores, cada paso de tipo trigger es uno
	if len(flow.Triggers) == 0 {
		for id, step := range flow.Steps {
			if step.Kind == jwf.KindTrigger {
				flow.Triggers = append(flow.Triggers, &jwf.Trigger{Tag: step.Tag, StartId: id})
			}
		}
	}

	return flow, nil
}

/**
* flow: El flujo de jwf por su id, como está en la base
* @param id string
* @return *jwf.Flow, et.Json, error
**/
func (s *Store) flow(id string) (*jwf.Flow, et.Json, error) {
	current, err := s.flowsCrud().row(id)
	if err != nil {
		return nil, nil, err
	}

	// Sin copia en memoria: otro proceso sobre la misma base pudo cambiarlo
	flow, err := flowOf(current.Result)
	if err != nil {
		return nil, nil, err
	}

	return flow, current.Result, nil
}

/**
* allowed: Si el tenant puede ejecutar un flujo: el suyo, el del tenant público o uno publicado
* @param tenantId string, row et.Json
* @return error
**/
func allowed(tenantId string, row et.Json) error {
	owner := row.Str(jsql.TENANT_ID)
	if owner == "" || owner == tenantId || owner == PublicTenantId || tenantId == PublicTenantId || row.Bool("public") {
		return nil
	}

	return errors.New(MSG_FLOW_NOT_ALLOWED)
}

// runLog: la consola de una ejecución: se publica en log:<runId> y se devuelve
type runLog struct {
	subject string
	lines   []et.Json
	cut     bool
	mu      sync.Mutex
}

/**
* newRunLog: Una consola que publica en log:<runId>
* @param runId string
* @return *runLog
**/
func newRunLog(runId string) *runLog {
	subject := ""
	if runId != "" {
		subject = "log:" + runId
	}
	return &runLog{subject: subject, lines: []et.Json{}}
}

/**
* add: Guarda y publica una línea de la consola
* @param line et.Json
**/
func (s *runLog) add(line et.Json) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cut {
		return
	}

	if len(s.lines) >= maxRunLogs {
		s.cut = true
		line = et.Json{"level": "warn", "message": MSG_RUN_LOGS_CUT, "at": line.Str("at"), "step_id": line.Str("step_id")}
	}

	s.lines = append(s.lines, line)
	if s.subject != "" {
		event.Publish(s.subject, line)
	}
}

/**
* bindings: Los accesos de los scripts de una ejecución: Constants (vacío si el Host no lo da), los del Host y los de jflow
* (ids, require, bind y flows.run)
* @param run Run
* @return map[string]any
**/
func (s *Store) bindings(run Run) map[string]any {
	result := map[string]any{"Constants": map[string]any{}}
	if host := s.host.Bindings(run); host != nil {
		maps.Copy(result, host)
	}

	result["TenantId"] = run.TenantId
	result["ModuleId"] = run.ModuleId
	result["FlowId"] = run.FlowId
	result["InstanceId"] = run.InstanceId
	result["UserId"] = run.UserId
	result["Authorization"] = run.Authorization
	result["bind"] = jsql.BindWrapper()
	result["require"] = s.require
	result["flows"] = map[string]any{
		"run": func(key string, ctx, options et.Json) (et.Json, error) {
			return s.callFlow(run, key, ctx, options.ValBool(true, "await"))
		},
	}
	return result
}

/**
* triggerOf: El disparador por su id o su tag; sin ninguno, el flow:dispacher:trigger del flujo
* @param flow *jwf.Flow, triggerId string
* @return *jwf.Trigger, error
**/
func triggerOf(flow *jwf.Flow, triggerId string) (*jwf.Trigger, error) {
	if len(flow.Triggers) == 0 {
		return nil, errors.New(MSG_FLOW_WITHOUT_TRIGGER)
	}

	for _, trigger := range flow.Triggers {
		if trigger.StartId == triggerId || (triggerId != "" && trigger.Tag == triggerId) {
			return trigger, nil
		}
	}

	if triggerId == "" {
		for _, trigger := range flow.Triggers {
			if trigger.Tag == TagDispatcherTrigger {
				return trigger, nil
			}
		}
		if len(flow.Triggers) == 1 {
			return flow.Triggers[0], nil
		}
	}

	return nil, fmt.Errorf(MSG_TRIGGER_NOT_FOUND, triggerId)
}

/**
* execute: Ejecuta un flujo con un disparador; await, si no es nil, manda sobre el atributo await del disparador; caller, la ejecución que lo llama
* @param scope Scope, flow *jwf.Flow, triggerId, instanceId string, ctx, tags et.Json, await *bool, caller Run
* @return et.Json, error
**/
func (s *Store) execute(scope Scope, flow *jwf.Flow, triggerId, instanceId string, ctx, tags et.Json, await *bool, caller Run) (et.Json, error) {
	trigger, err := triggerOf(flow, triggerId)
	if err != nil {
		return et.Json{}, err
	}

	step, exists := flow.GetStep(trigger.StartId)
	if !exists {
		return et.Json{}, fmt.Errorf(MSG_STEP_NOT_IN_FLOW, trigger.StartId)
	}

	wait := step.Params.ValBool(true, "await")
	if await != nil {
		wait = *await
	}

	code, err := s.host.Code(SerieInstance)
	if err != nil {
		return et.Json{}, err
	}

	if tags == nil {
		tags = et.Json{}
	}
	instance := flow.NewInstance(instanceId, code, flow.Name, tags, trigger, scope.UserId)
	run := Run{Scope: scope, FlowId: flow.ID, InstanceId: instance.ID, Tags: tags, Tx: caller.Tx, Work: caller.Work}
	run.ModuleId = flow.AppId

	// Con transacción se espera siempre a que termine: el commit va después
	if flow.Transaction {
		return s.executeTx(run, flow, instance, ctx)
	}

	for key, value := range s.bindings(run) {
		instance.SetBinding(key, value)
	}

	keys := channelsOf(run)
	console := newRunLog(instance.ID)
	instance.OnLog(console.add)
	instance.OnChange(func(data et.Json) {
		for _, key := range keys {
			event.Publish(key, data)
		}
		if !flow.SaveInstances {
			return
		}
		if _, err := s.upsertInstance(scope.TenantId, flow.AppId, instance.ID, scope.UserId, data); err != nil {
			instance.Error = err.Error()
		}
	})

	return instance.Run(ctx, wait)
}

/**
* channelsOf: Los canales donde se publican los cambios de una ejecución
* @param run Run
* @return []string
**/
func channelsOf(run Run) []string {
	return []string{
		fmt.Sprintf("tenant:%s:instance:%s", run.TenantId, run.InstanceId),
		fmt.Sprintf("tenant:%s:flow:%s", run.TenantId, run.FlowId),
		fmt.Sprintf("flow:%s", run.FlowId),
		fmt.Sprintf("instance:%s", run.InstanceId),
	}
}

/**
* RunFlow: Ejecuta un flujo activo por su id con un disparador (vacío: su flow:dispacher:trigger)
* @param scope Scope, flowId, triggerId, instanceId string, ctx, tags et.Json
* @return et.Json, error
**/
func (s *Store) RunFlow(scope Scope, flowId, triggerId, instanceId string, ctx, tags et.Json) (et.Json, error) {
	flow, row, err := s.flow(flowId)
	if err != nil {
		return et.Json{}, err
	}

	if row.Str(jsql.STATUS) != jsql.ACTIVE {
		return et.Json{}, errors.New(MSG_FLOW_NOT_ACTIVE)
	}

	if err := allowed(scope.TenantId, row); err != nil {
		return et.Json{}, err
	}

	return s.execute(scope, flow, triggerId, instanceId, ctx, tags, nil, Run{})
}

/**
* RunFlowByTag: Ejecuta el flujo activo de ese tag por su flow:dispacher:trigger; sin él, error
* @param scope Scope, tag string, ctx et.Json
* @return et.Json, error
**/
func (s *Store) RunFlowByTag(scope Scope, tag string, ctx et.Json) (et.Json, error) {
	current, err := s.GetFlowByTag(tag)
	if err != nil {
		return et.Json{}, err
	}

	// Por su tag solo se llama a los que lo ofrecen
	config := current.Result.Json("config")
	if !HasDispatcher(config) {
		return et.Json{}, fmt.Errorf(MSG_FLOW_TAG_DISPATCHER, tag)
	}

	flowId := current.Result.Str(jsql.ID)
	return s.RunFlow(scope, flowId, TagDispatcherTrigger, "", ctx, et.Json{})
}

/**
* TestFlow: Prueba un flujo (también un borrador o uno archivado)
* @param scope Scope, flowId, triggerId, instanceId string, ctx, tags et.Json
* @return et.Json, error
**/
func (s *Store) TestFlow(scope Scope, flowId, triggerId, instanceId string, ctx, tags et.Json) (et.Json, error) {
	flow, row, err := s.flow(flowId)
	if err != nil {
		return et.Json{}, err
	}

	if err := allowed(scope.TenantId, row); err != nil {
		return et.Json{}, err
	}

	if tags == nil {
		tags = et.Json{}
	}
	tags["test"] = true
	return s.execute(scope, flow, triggerId, instanceId, ctx, tags, nil, Run{})
}

/**
* callDepth: La profundidad máxima de una cadena de llamadas (FLOW_CALL_DEPTH, 5 por defecto)
* @return int
**/
func callDepth() int {
	result := envar.GetInt("FLOW_CALL_DEPTH", defaultCallDepth)
	if result <= 0 {
		return defaultCallDepth
	}
	return result
}

/**
* chainOf: La cadena de llamadas de una ejecución más su propio flujo
* @param run Run
* @return []string
**/
func chainOf(run Run) []string {
	result := []string{}
	if run.Tags.Str("source") == CallSource {
		switch list := run.Tags["call_chain"].(type) {
		case []string:
			result = append(result, list...)
		case []any:
			for _, item := range list {
				if id, ok := item.(string); ok && id != "" {
					result = append(result, id)
				}
			}
		}
	}
	if run.FlowId != "" {
		result = append(result, run.FlowId)
	}
	return result
}

/**
* CallFlow: Corre otro flujo desde un acceso del host (Host.Bindings) como flows.run: con la cadena de llamadas de run, que
* corta los ciclos y limita la profundidad
* @param run Run, key string, ctx et.Json, await bool
* @return et.Json, error
**/
func (s *Store) CallFlow(run Run, key string, ctx et.Json, await bool) (et.Json, error) {
	return s.callFlow(run, key, ctx, await)
}

/**
* callFlow: Corre el flujo que key nombra (id o tag) por su flow:dispacher:trigger; con await, el ctx final del hijo
* @param run Run, key string, ctx et.Json, await bool
* @return et.Json, error
**/
func (s *Store) callFlow(run Run, key string, ctx et.Json, await bool) (et.Json, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return et.Json{}, errors.New(MSG_FLOW_REQUIRED)
	}

	flowId := key
	if exists, _ := s.flowsCrud().exists(key); !exists {
		current, err := s.GetFlowByTag(key)
		if err != nil {
			return et.Json{}, err
		}
		flowId = current.Result.Str(jsql.ID)
	}

	chain := chainOf(run)
	if slices.Contains(chain, flowId) {
		return et.Json{}, fmt.Errorf(MSG_FLOW_CALL_CYCLE, key, strings.Join(append(chain, flowId), " → "))
	}

	depth := len(chain)
	if limit := callDepth(); depth > limit {
		return et.Json{}, fmt.Errorf(MSG_FLOW_CALL_DEPTH, depth, limit)
	}

	flow, row, err := s.flow(flowId)
	if err != nil {
		return et.Json{}, err
	}

	if err := allowed(run.TenantId, row); err != nil {
		return et.Json{}, err
	}

	if !HasDispatcher(row.Json("config")) {
		return et.Json{}, fmt.Errorf(MSG_FLOW_WITHOUT_DISPATCHER, key)
	}

	if run.Tx != nil {
		status := row.Str(jsql.STATUS)
		if err := checkCallTx(run, flow, status, await); err != nil {
			return et.Json{}, err
		}
	}

	tags := et.Json{"source": CallSource, "parent_flow": run.FlowId, "parent_instance": run.InstanceId, "call_chain": chain, "depth": depth}
	input := et.Json{}
	if ctx != nil {
		input = ctx.Clone()
	}

	result, err := s.execute(run.Scope, flow, TagDispatcherTrigger, "", input, tags, &await, run)
	if err != nil {
		return et.Json{}, err
	}

	if !await {
		return et.Json{"instance_id": result.Str("instance_id")}, nil
	}

	return result.Clone(), nil
}

/**
* TestFlowStep: Prueba un nodo de un flujo solo, sin ejecución; la consola llega por log:<runId>
* @param scope Scope, flowId, nodeId string, ctx et.Json, runId string
* @return et.Json, error
**/
func (s *Store) TestFlowStep(scope Scope, flowId, nodeId string, ctx et.Json, runId string) (et.Json, error) {
	flow, row, err := s.flow(flowId)
	if err != nil {
		return et.Json{}, err
	}

	if err := allowed(scope.TenantId, row); err != nil {
		return et.Json{}, err
	}

	shared, exists := flow.GetStep(nodeId)
	if !exists {
		return et.Json{}, fmt.Errorf(MSG_STEP_NOT_IN_FLOW, nodeId)
	}

	// Una copia del nodo: el del flujo lo comparten sus ejecuciones
	step, err := jwf.LoadStep(shared.ToJson())
	if err != nil {
		return et.Json{}, err
	}

	run := Run{Scope: scope, FlowId: flowId, Tags: et.Json{"test": true}}
	run.ModuleId = flow.AppId
	return s.runStep(step, ctx, []string{fmt.Sprintf("step:%s", nodeId)}, s.bindings(run), runId)
}

/**
* TestStep: Prueba un paso del catálogo solo; la consola llega por log:<runId>
* @param scope Scope, stepId string, ctx et.Json, runId string
* @return et.Json, error
**/
func (s *Store) TestStep(scope Scope, stepId string, ctx et.Json, runId string) (et.Json, error) {
	row, def, err := s.StepDefinition(stepId)
	if err != nil {
		return et.Json{}, err
	}

	step, err := jwf.LoadStep(def)
	if err != nil {
		return et.Json{}, err
	}

	step.ID = stepId
	run := Run{Scope: scope, Tags: et.Json{"test": true}}
	run.ModuleId = row.Str(MODULE_ID)
	return s.runStep(step, ctx, []string{fmt.Sprintf("step:%s", stepId)}, s.bindings(run), runId)
}

/**
* runStep: Corre un paso suelto con sus accesos, sin ejecución; responde el ctx y la consola (logs)
* @param step *jwf.Step, ctx et.Json, keys []string, bindings map[string]any, runId string
* @return et.Json, error
**/
func (s *Store) runStep(step *jwf.Step, ctx et.Json, keys []string, bindings map[string]any, runId string) (et.Json, error) {
	if step == nil {
		return et.Json{}, errors.New(MSG_STEP_NOT_FOUND)
	}

	console := newRunLog(runId)
	step.OnLog(console.add)
	step.OnChange(func(data et.Json) {
		for _, key := range keys {
			event.Publish(key, data)
		}
	})

	if ctx == nil {
		ctx = et.Json{}
	}
	bindings["ctx"] = ctx
	for name, binding := range bindings {
		step.SetBinding(name, binding)
	}

	result, err := step.RunScript(nil, ctx)
	if err != nil {
		return et.Json{}, err
	}

	return result, nil
}
