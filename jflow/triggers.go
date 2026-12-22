package jflow

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cgalvisleon/et/crontab"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jwf"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/reg"
	"github.com/cgalvisleon/et/timezone"
)

// Los tags de los nodos disparadores: por tiempo (cron y fecha), por evento y por webhook
const (
	TagCronTrigger     = "cronjob:trigger"
	TagScheduleTrigger = "schedule:trigger"
	TagEventTrigger    = "event:trigger"
	TagWebhookTrigger  = "webhook:trigger"
)

// Los límites de un webhook: el tiempo de espera por omisión y el máximo, y el tamaño del cuerpo
const (
	webhookTimeout    = 10 * time.Second
	webhookMaxTimeout = 2 * time.Minute
	webhookMaxBody    = 1 << 20
)

// atLayouts: los formatos que acepta la fecha de un schedule:trigger sin zona (en la del servidor)
var atLayouts = []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02 15:04:05"}

// webhookMethods: los métodos de un webhook
var webhookMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// webhookPath: la ruta de un webhook
var webhookPath = regexp.MustCompile(`^[A-Za-z0-9._~-]+(/[A-Za-z0-9._~-]+)*$`)

// hook: un nodo webhook:trigger de un flujo activo
type hook struct {
	TenantId     string
	FlowId       string
	TriggerId    string
	Method       string
	Path         string
	Description  string
	Enabled      bool
	ContentTypes []string
	Response     et.Json
	Timeout      time.Duration
	Await        bool
	Ctx          et.Json
	Calls        int
	Errors       int
	LastAt       time.Time
}

// listener: un nodo event:trigger de un flujo activo
type listener struct {
	Key       string
	TenantId  string
	FlowId    string
	TriggerId string
	Channel   string
	Ctx       et.Json
	Received  int
	Errors    int
	LastAt    time.Time
}

// triggers: los disparadores de los flujos activos en esta réplica: los jobs de crontab, los webhooks y los oyentes
type triggers struct {
	store     *Store
	mu        sync.Mutex
	cron      *crontab.Crontab
	jobs      map[string][]string // flujo → ids de sus jobs
	hooks     map[string]*hook    // método ruta → webhook
	listeners map[string][]*listener
	started   bool
}

/**
* newTriggers: Los disparadores de un store, sin arrancar
* @param store *Store
* @return *triggers
**/
func newTriggers(store *Store) *triggers {
	return &triggers{store: store, jobs: map[string][]string{}, hooks: map[string]*hook{}, listeners: map[string][]*listener{}}
}

/**
* StartTriggers: Arranca los disparadores de los flujos activos: jobs (et/crontab sobre NATS, grupo jflow:<base>:<esquema>),
* webhooks y oyentes
* @return error
**/
func (s *Store) StartTriggers() error {
	t := s.triggers
	cron, err := crontab.New("jflow:"+s.db.Name+":"+s.schema, nil, crontab.WithHandler(t.fire))
	if err != nil {
		return err
	}

	t.mu.Lock()
	t.cron = cron
	t.started = true
	t.mu.Unlock()

	rows, err := s.flows.
		Where(jsql.Eq(jsql.STATUS, jsql.ACTIVE)).
		All()
	if err != nil {
		return err
	}

	for _, row := range rows.Result {
		t.syncFlow(row.Str(jsql.ID))
	}

	return nil
}

/**
* StopTriggers: Detiene los disparadores de esta réplica
**/
func (s *Store) StopTriggers() {
	t := s.triggers
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, list := range t.listeners {
		for _, item := range list {
			event.UnsubscribeKey(item.Key)
		}
	}
	if t.cron != nil {
		t.cron.Close()
	}
	t.started = false
}

/**
* syncFlow: Rehace los disparadores de un flujo: quita los que tenía y, si está activo, registra los de sus nodos
* @param flowId string
**/
func (t *triggers) syncFlow(flowId string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started {
		return
	}

	t.clear(flowId)
	current, err := t.store.flows.
		Where(jsql.Eq(jsql.ID, flowId)).
		One()
	if err != nil || !current.Ok || current.Result.Str(jsql.STATUS) != jsql.ACTIVE {
		return
	}

	row := current.Result
	flow, err := flowOf(row.Clone())
	if err != nil {
		logs.Alertf(MSG_TRIGGER_NOT_REGISTERED, flowId, err.Error())
		return
	}

	tenantId := row.Str(jsql.TENANT_ID)
	for _, trigger := range flow.Triggers {
		step, exists := flow.GetStep(trigger.StartId)
		if !exists {
			continue
		}

		var err error
		switch step.Tag {
		case TagCronTrigger, TagScheduleTrigger:
			err = t.addJob(tenantId, flow, trigger.StartId, step)
		case TagWebhookTrigger:
			err = t.addHook(tenantId, flowId, trigger.StartId, step.Params)
		case TagEventTrigger:
			err = t.addListener(tenantId, flowId, trigger.StartId, step.Params)
		}
		if err != nil {
			logs.Alertf(MSG_TRIGGER_NOT_REGISTERED, flowId+":"+trigger.StartId, err.Error())
		}
	}
}

/**
* clear: Quita los disparadores de un flujo
* @param flowId string
**/
func (t *triggers) clear(flowId string) {
	for _, id := range t.jobs[flowId] {
		if err := t.cron.RemoveJob(id); err != nil {
			logs.Error(err)
		}
	}
	delete(t.jobs, flowId)

	for key, item := range t.hooks {
		if item.FlowId == flowId {
			delete(t.hooks, key)
		}
	}

	for _, item := range t.listeners[flowId] {
		event.UnsubscribeKey(item.Key)
	}
	delete(t.listeners, flowId)
}

/**
* atOf: La fecha de un schedule:trigger: RFC 3339 o sin zona (en la del servidor)
* @param value string
* @return time.Time, error
**/
func atOf(value string) (time.Time, error) {
	if at, err := time.Parse(time.RFC3339, value); err == nil {
		return at, nil
	}

	for _, layout := range atLayouts {
		if at, err := time.ParseInLocation(layout, value, timezone.Location()); err == nil {
			return at, nil
		}
	}

	return time.Time{}, fmt.Errorf(MSG_SCHEDULE_AT_INVALID, value)
}

/**
* addJob: Registra el job de un nodo por tiempo: spec y repetitions (cron) o at (fecha), ctx, retries, retry_delay y timeout
* @param tenantId string, flow *jwf.Flow, nodeId string, step *jwf.Step
* @return error
**/
func (t *triggers) addJob(tenantId string, flow *jwf.Flow, nodeId string, step *jwf.Step) error {
	params := step.Params
	ctx := params.Json("ctx")
	if len(ctx) == 0 {
		ctx = params.Json("params")
	}

	options := []crontab.JobOption{}
	if retries := params.Int("retries"); retries > 0 {
		options = append(options, crontab.WithRetries(retries, params.ValDuration(0, "retry_delay")))
	}
	if timeout := params.ValDuration(0, "timeout"); timeout > 0 {
		options = append(options, crontab.WithTimeout(timeout))
	}

	id := flow.ID + ":" + nodeId
	data := et.Json{"tenant_id": tenantId, "flow_id": flow.ID, "trigger_id": nodeId, "ctx": ctx, "job": id}
	var err error
	if step.Tag == TagCronTrigger {
		spec, parseErr := crontab.ParseSpec(params.TrimString("spec"))
		if parseErr != nil {
			return parseErr
		}
		_, err = t.cron.CronJob(id, flow.ID, spec, max(params.Int("repetitions"), 0), data, nil, options...)
	} else {
		at, atErr := atOf(params.TrimString("at"))
		if atErr != nil {
			return atErr
		}
		if !at.After(timezone.Now()) {
			return fmt.Errorf(MSG_SCHEDULE_AT_INVALID, params.Str("at"))
		}
		_, err = t.cron.ScheduleJob(id, flow.ID, at, data, nil, options...)
	}
	if err != nil {
		return err
	}

	t.jobs[flow.ID] = append(t.jobs[flow.ID], id)
	return nil
}

/**
* fire: Un disparo de un job: ejecuta el flujo desde su nodo, sin usuario
* @param params et.Json
* @return error
**/
func (t *triggers) fire(params et.Json) error {
	scope := Scope{TenantId: params.Str("tenant_id")}
	tags := et.Json{"source": "cron", "job": params.Str("job")}
	go func() {
		if _, err := t.store.RunFlow(scope, params.Str("flow_id"), params.Str("trigger_id"), "", params.Json("ctx").Clone(), tags); err != nil {
			logs.Alertf(MSG_TRIGGER_FAILED, params.Str("job"), err.Error())
		}
	}()
	return nil
}

/**
* FlowJobs: Los jobs de un flujo, con su próxima corrida
* @param flowId string
* @return et.Items, error
**/
func (s *Store) FlowJobs(flowId string) (et.Items, error) {
	t := s.triggers
	t.mu.Lock()
	defer t.mu.Unlock()

	result := et.Items{Ok: true, Result: []et.Json{}}
	if t.cron == nil {
		return result, nil
	}

	for _, id := range t.jobs[flowId] {
		job, exists := t.cron.GetJob(id)
		if !exists {
			continue
		}
		job[jsql.ID] = id
		if spec := job.Str("spec"); spec != "" && job.Str("status") == string(crontab.Scheduled) {
			if next, err := crontab.NextOf(spec, timezone.Now()); err == nil {
				job["next_run_at"] = next
			}
		}
		result.Result = append(result.Result, job)
	}

	result.Count = len(result.Result)
	return result, nil
}

/**
* SetFlowJob: Pausa (start false) o reanuda un job de un flujo
* @param flowId, jobId string, start bool
* @return et.Item, error
**/
func (s *Store) SetFlowJob(flowId, jobId string, start bool) (et.Item, error) {
	t := s.triggers
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cron == nil || !slices.Contains(t.jobs[flowId], jobId) {
		return et.Item{}, errors.New(MSG_JOB_NOT_FOUND)
	}

	if start {
		if err := t.cron.StartJob(jobId); err != nil {
			return et.Item{}, err
		}
		return et.Item{Ok: true, Result: et.Json{"message": MSG_JOB_STARTED}}, nil
	}

	if err := t.cron.StopJob(jobId); err != nil {
		return et.Item{}, err
	}
	return et.Item{Ok: true, Result: et.Json{"message": MSG_JOB_STOPPED}}, nil
}

/**
* paramList: Una lista de textos de los params: una lista o un texto separado por comas, sin vacíos ni repetidos
* @param params et.Json, key string
* @return []string
**/
func paramList(params et.Json, key string) []string {
	values := params.ArrayStr(key)
	if text, ok := params[key].(string); ok {
		values = strings.Split(text, ",")
	}

	result := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !slices.Contains(result, value) {
			result = append(result, value)
		}
	}

	return result
}

/**
* addHook: Registra el webhook de un nodo: method, path, enabled, contentTypes, response, timeout, await y ctx
* @param tenantId, flowId, nodeId string, params et.Json
* @return error
**/
func (t *triggers) addHook(tenantId, flowId, nodeId string, params et.Json) error {
	method := cmp.Or(params.UpperString("method"), http.MethodPost)
	if !slices.Contains(webhookMethods, method) {
		return fmt.Errorf(MSG_WEBHOOK_METHOD_INVALID, method)
	}

	path := strings.Trim(params.TrimString("path"), "/")
	if path == "" || !webhookPath.MatchString(path) {
		return fmt.Errorf(MSG_WEBHOOK_PATH_INVALID, path)
	}

	key := method + " " + path
	if other, exists := t.hooks[key]; exists && other.FlowId != flowId {
		return fmt.Errorf(MSG_WEBHOOK_TAKEN, key)
	}

	timeout := params.ValDuration(0, "timeout")
	if ms := params.Int("timeout"); timeout == 0 && ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
	}
	if timeout <= 0 {
		timeout = webhookTimeout
	}

	contentTypes := []string{}
	for _, item := range paramList(params, "contentTypes") {
		contentTypes = append(contentTypes, strings.ToLower(item))
	}

	t.hooks[key] = &hook{
		TenantId:     tenantId,
		FlowId:       flowId,
		TriggerId:    nodeId,
		Method:       method,
		Path:         path,
		Description:  params.Str("description"),
		Enabled:      params.ValBool(false, "enabled"),
		ContentTypes: contentTypes,
		Response:     params.Json("response"),
		Timeout:      min(timeout, webhookMaxTimeout),
		Await:        params.ValBool(true, "await"),
		Ctx:          params.Json("ctx"),
	}
	return nil
}

/**
* FlowWebhooks: Los webhooks de un flujo con sus contadores
* @param flowId string
* @return et.Items, error
**/
func (s *Store) FlowWebhooks(flowId string) (et.Items, error) {
	t := s.triggers
	t.mu.Lock()
	defer t.mu.Unlock()

	result := et.Items{Ok: true, Result: []et.Json{}}
	for _, item := range t.hooks {
		if item.FlowId != flowId {
			continue
		}
		result.Result = append(result.Result, et.Json{
			"flow_id": item.FlowId, "trigger_id": item.TriggerId, "method": item.Method, "path": item.Path,
			"description": item.Description, "enabled": item.Enabled, "await": item.Await, "timeout": item.Timeout.Milliseconds(),
			"content_types": item.ContentTypes, "calls": item.Calls, "errors": item.Errors, "last_at": item.LastAt,
		})
	}

	result.Count = len(result.Result)
	return result, nil
}

/**
* CallWebhook: Atiende una llamada a un webhook: corre su flujo desde el nodo con {request} en el ctx; responde el
* estado HTTP y el ctx final (o {instance_id} si no espera)
* @param scope Scope, r *http.Request, path string
* @return int, et.Json, error
**/
func (s *Store) CallWebhook(scope Scope, r *http.Request, path string) (int, et.Json, error) {
	t := s.triggers
	t.mu.Lock()
	item, exists := t.hooks[r.Method+" "+strings.Trim(path, "/")]
	t.mu.Unlock()
	if !exists || !item.Enabled {
		return http.StatusNotFound, nil, errors.New(MSG_WEBHOOK_NOT_FOUND)
	}

	contentType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	raw, err := io.ReadAll(io.LimitReader(r.Body, webhookMaxBody))
	if err != nil {
		return http.StatusBadRequest, nil, err
	}
	if len(item.ContentTypes) > 0 && len(raw) > 0 && !slices.Contains(item.ContentTypes, contentType) {
		return http.StatusUnsupportedMediaType, nil, errors.New(MSG_WEBHOOK_CONTENT_TYPE)
	}

	var body any = string(raw)
	if strings.Contains(contentType, "json") && len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			return http.StatusBadRequest, nil, err
		}
	}

	query := et.Json{}
	for key, values := range r.URL.Query() {
		query[key] = strings.Join(values, ",")
	}
	ctx := item.Ctx.Clone()
	ctx["request"] = et.Json{"method": r.Method, "path": item.Path, "query": query, "body": body}
	tags := et.Json{"source": "webhook", "method": r.Method, "path": item.Path}
	scope.TenantId = cmp.Or(scope.TenantId, item.TenantId)

	count := func(err error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		item.Calls++
		item.LastAt = timezone.Now()
		if err != nil {
			item.Errors++
		}
	}

	instanceId := reg.UUID()
	if !item.Await {
		go func() {
			_, err := s.RunFlow(scope, item.FlowId, item.TriggerId, instanceId, ctx, tags)
			count(err)
		}()
		return http.StatusAccepted, et.Json{"instance_id": instanceId}, nil
	}

	type outcome struct {
		result et.Json
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := s.RunFlow(scope, item.FlowId, item.TriggerId, instanceId, ctx, tags)
		count(err)
		done <- outcome{result, err}
	}()

	timer := time.NewTimer(item.Timeout)
	defer timer.Stop()
	select {
	case out := <-done:
		if out.err != nil {
			return http.StatusBadRequest, nil, out.err
		}
		if len(item.Response) == 0 {
			return http.StatusOK, out.result, nil
		}
		return http.StatusOK, jsql.Bind(item.Response, out.result), nil
	case <-timer.C:
		return http.StatusGatewayTimeout, et.Json{"instance_id": instanceId}, errors.New(MSG_WEBHOOK_TIMEOUT)
	}
}

/**
* addListener: Suscribe el oyente de un nodo event:trigger a su canal (channel), en cola por flujo y nodo
* @param tenantId, flowId, nodeId string, params et.Json
* @return error
**/
func (t *triggers) addListener(tenantId, flowId, nodeId string, params et.Json) error {
	channel := params.TrimString("channel")
	if channel == "" {
		return errors.New(MSG_EVENT_CHANNEL_REQUIRED)
	}
	if channel == "flow:"+flowId {
		return fmt.Errorf(MSG_EVENT_CHANNEL_OWN_FLOW, channel)
	}

	item := &listener{
		Key:       "jflow:" + tenantId + ":" + flowId + ":" + nodeId,
		TenantId:  tenantId,
		FlowId:    flowId,
		TriggerId: nodeId,
		Channel:   channel,
		Ctx:       params.Json("ctx"),
	}
	queue := cmp.Or(params.TrimString("queue"), flowId+":"+nodeId)
	err := event.QueueWith(item.Key, channel, queue, func(m event.Message) {
		t.onEvent(item, m)
	})
	if err != nil {
		return err
	}

	t.listeners[flowId] = append(t.listeners[flowId], item)
	return nil
}

/**
* onEvent: Un mensaje en el canal de un oyente: corre su flujo con {event} en el ctx (no uno que salió del mismo flujo)
* @param item *listener, m event.Message
**/
func (t *triggers) onEvent(item *listener, m event.Message) {
	if m.Data.Json("_origin").Str("flow_id") == item.FlowId {
		return
	}

	ctx := item.Ctx.Clone()
	ctx["event"] = et.Json{"id": m.Id, "channel": item.Channel, "data": m.Data, "created_at": m.CreatedAt, "from_id": m.FromId}
	tags := et.Json{"source": "event", "channel": item.Channel}
	_, err := t.store.RunFlow(Scope{TenantId: item.TenantId}, item.FlowId, item.TriggerId, "", ctx, tags)

	t.mu.Lock()
	defer t.mu.Unlock()
	item.Received++
	item.LastAt = timezone.Now()
	if err != nil {
		item.Errors++
		logs.Alertf(MSG_TRIGGER_FAILED, item.Key, err.Error())
	}
}

/**
* FlowListeners: Los oyentes de un flujo con sus contadores
* @param flowId string
* @return et.Items, error
**/
func (s *Store) FlowListeners(flowId string) (et.Items, error) {
	t := s.triggers
	t.mu.Lock()
	defer t.mu.Unlock()

	result := et.Items{Ok: true, Result: []et.Json{}}
	for _, item := range t.listeners[flowId] {
		result.Result = append(result.Result, et.Json{
			"flow_id": item.FlowId, "trigger_id": item.TriggerId, "channel": item.Channel,
			"received": item.Received, "errors": item.Errors, "last_at": item.LastAt,
		})
	}

	result.Count = len(result.Result)
	return result, nil
}
