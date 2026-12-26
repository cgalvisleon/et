package jwf

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/reg"
	"github.com/cgalvisleon/et/resilience"
	"github.com/cgalvisleon/et/timezone"
)

type Status string

/**
* Str: The status as a string.
* @return string
**/
func (s Status) Str() string {
	return string(s)
}

const (
	SYSTEM     Status = "system"
	ACTIVE     Status = "active"
	ARCHIVED   Status = "archived"
	CANCELED   Status = "canceled"
	FOR_DELETE Status = "for_delete"
	// Instance Status
	IN_PROCESS string = "in_process"
	CREATED    Status = "created"
	PENDING    Status = "pending"
	RUNNING    Status = "running"
	ROLLBACK   Status = "rollback"
	DONE       Status = "done"
	FAILED     Status = "failed"
	CANCEL     Status = "cancel"
	// Process status
	APPROVED Status = "approved"
	REJECTED Status = "rejected"
	// Step Status (inside an instance)
	COMPLETED Status = "completed"
)

var StatusList = map[Status]bool{
	ACTIVE:     true,
	ARCHIVED:   true,
	CANCELED:   true,
	SYSTEM:     true,
	FOR_DELETE: true,
	PENDING:    true,
	APPROVED:   true,
	REJECTED:   true,
}

var IsEditableStatus = []Status{ACTIVE, PENDING}
var IsExcludedStatus = []Status{ACTIVE, SYSTEM}

func statusList() []Status {
	return []Status{ACTIVE, ARCHIVED, CANCELED, SYSTEM, FOR_DELETE, PENDING, APPROVED, REJECTED}
}

var (
	hostname              string
	ErrInstanceNotFound                   = errors.New(MSG_INSTANCE_NOT_FOUND)
	ErrorInstanceNotFound                 = ErrInstanceNotFound // Deprecated: use ErrInstanceNotFound
	FlowStatusList        map[Status]bool = map[Status]bool{
		CREATED:  true,
		PENDING:  true,
		RUNNING:  true,
		ROLLBACK: true,
		DONE:     true,
		FAILED:   true,
		CANCEL:   true,
	}
)

func init() {
	var err error
	hostname, err = os.Hostname()
	if err != nil {
		hostname = "unknown"
	}
}

type Current struct {
	SourceId   string `json:"source_id"`
	TargetId   string `json:"target_id"`
	ErrorId    string `json:"error_id"`
	Index      int    `json:"index"`
	IsFinished bool   `json:"is_finished"`
}

type Instance struct {
	StartedAt   time.Time              `json:"started_at"`
	UpdatedAt   time.Time              `json:"updated_at"`
	DoneAt      time.Time              `json:"done_at"`
	Duration    time.Duration          `json:"duration"`
	ID          string                 `json:"id"`
	FlowId      string                 `json:"flow_id"`
	FlowTag     string                 `json:"flow_tag"`
	FlowVersion string                 `json:"flow_version"`
	Code        string                 `json:"code"`
	Name        string                 `json:"name"`
	Status      Status                 `json:"status"`
	Ctx         et.Json                `json:"ctx"`
	Params      et.Json                `json:"params"`
	Steps       []et.Json              `json:"steps"`
	Tags        et.Json                `json:"tags"`
	Trigger     *Trigger               `json:"trigger"`
	Current     *Connection            `json:"current"`
	Step        *Step                  `json:"step"`
	StepId      string                 `json:"step_id"`
	IsDone      bool                   `json:"is_done"`
	IsEnd       bool                   `json:"is_end"`
	UserId      string                 `json:"user_id"`
	Error       string                 `json:"error"`
	stop        bool                   `json:"-"`
	isDebug     bool                   `json:"-"`
	isChanged   bool                   `json:"-"`
	flow        *Flow                  `json:"-"`
	bindings    map[string]any         `json:"-"`
	resilience  *resilience.Resilience `json:"-"`
	goTo        int                    `json:"-"`
	again       *Connection            `json:"-"`
	onChange    []func(data et.Json)   `json:"-"`
	onLog       []func(line et.Json)   `json:"-"`
	mu          sync.Mutex             `json:"-"`
	hostname    string                 `json:"-"`
}

/**
* NewInstance
* @return *Instance
**/
func (s *Flow) NewInstance(id, code, name string, tags et.Json, trigger *Trigger, userId string) *Instance {
	now := timezone.Now()
	id = reg.GetUUID(id)
	result := &Instance{
		StartedAt:   now,
		ID:          id,
		FlowId:      s.ID,
		FlowTag:     s.Tag,
		FlowVersion: s.Version,
		Code:        code,
		Name:        name,
		Status:      CREATED,
		Params:      et.Json{},
		Ctx:         et.Json{},
		Steps:       make([]et.Json, 0),
		Tags:        tags,
		Trigger:     trigger,
		IsDone:      false,
		IsEnd:       false,
		UserId:      userId,
		flow:        s,
		bindings:    make(map[string]interface{}),
		onChange:    make([]func(data et.Json), 0),
		mu:          sync.Mutex{},
	}
	result.up()
	for name, binding := range s.bindings {
		result.SetBinding(name, binding)
	}
	return result
}

/**
* LoadInstance
* @param def et.Json
* @return *Instance, error
**/
func (s *Flow) LoadInstance(def et.Json) (*Instance, error) {
	bt, err := def.ToByte()
	if err != nil {
		return nil, err
	}

	var result *Instance
	if err := json.Unmarshal(bt, &result); err != nil {
		return nil, err
	}

	result.flow = s
	result.up()
	for name, binding := range s.bindings {
		result.SetBinding(name, binding)
	}
	return result, nil
}

/**
* up
* @return *Instance
**/
func (s *Instance) up() *Instance {
	if s.Steps == nil {
		s.Steps = make([]et.Json, 0)
	}
	if s.onChange == nil {
		s.onChange = make([]func(data et.Json), 0)
	}
	s.hostname = hostname
	s.wrapperConsole()
	s.wrapperCtx()
	s.wrapperGoTo()
	s.wrapperAgain()
	return s
}

/**
* SetBinding
* @param key string, value any
* @return *Instance
**/
func (s *Instance) SetBinding(key string, value any) *Instance {
	if s.bindings == nil {
		s.bindings = make(map[string]any)
	}
	s.bindings[key] = value
	return s
}

/**
* push
* @return error
**/
func (s *Instance) push() {
	stepId := s.StepId
	if stepId == "" {
		stepId = "unknown"
	}

	if message := s.getError(); message != "" {
		logs.Logf(packageName, MSG_INSTANCE_ERROR, s.ID, s.FlowId, stepId, message)
	} else {
		logs.Logf(packageName, MSG_INSTANCE_STATUS, s.ID, s.FlowId, stepId, s.Status)
	}

	for _, fn := range s.onChange {
		fn(s.ref())
	}
}

/**
* OnLog: Receives each console line of the scripts of the instance ({level, message, at, step_id, instance_id})
* @param fn func(line et.Json)
* @return *Instance
**/
func (s *Instance) OnLog(fn func(line et.Json)) *Instance {
	s.onLog = append(s.onLog, fn)
	return s
}

/**
* emitLog: Sends a console line of the running step (with its step_id and the instance_id) to the OnLog handlers
* @param line et.Json
**/
func (s *Instance) emitLog(line et.Json) {
	line["instance_id"] = s.ID
	line["step_id"] = s.StepId
	for _, fn := range s.onLog {
		fn(line)
	}
}

/**
* OnChange
* @param fn func(data et.Json)
* @return *Instance
**/
func (s *Instance) OnChange(fn func(data et.Json)) *Instance {
	if s.onChange == nil {
		s.onChange = make([]func(data et.Json), 0)
	}
	s.onChange = append(s.onChange, fn)
	return s
}

/**
* ref: The summary of the instance sent to the OnChange hooks (ids, status, current step, error).
* @return et.Json
**/
func (s *Instance) ref() et.Json {
	current := any(nil)
	if s.Step != nil {
		current = et.Json{
			"step_id": s.Step.ID,
			"kind":    s.Step.Kind,
			"version": s.Step.Version,
			"status":  s.Step.Status,
			"title":   s.Step.Title,
		}
	}

	return et.Json{
		"id":           s.ID,
		"code":         s.Code,
		"flow_id":      s.FlowId,
		"flow_tag":     s.FlowTag,
		"flow_version": s.FlowVersion,
		"name":         s.Name,
		"duration":     s.Duration,
		"status":       s.getStatus(),
		"started_at":   timezone.Format(s.StartedAt, timezone.RFC3339),
		"updated_at":   timezone.Format(s.UpdatedAt, timezone.RFC3339),
		"done_at":      timezone.Format(s.DoneAt, timezone.RFC3339),
		"current":      current,
		"trigger":      s.Trigger,
		"params":       s.Params,
		"ctx":          s.Ctx,
		"steps":        s.Steps,
		"tags":         s.Tags,
		"step_id":      s.StepId,
		"is_done":      s.IsDone,
		"is_end":       s.IsEnd,
		"error":        nilIfEmpty(s.getError()),
		"user_id":      s.UserId,
	}
}

/**
* nilIfEmpty: Returns nil for an empty string, so it is encoded as JSON null.
* @param value string
* @return any
**/
func nilIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

/**
* ToJson
* @return et.Json
**/
func (s *Instance) ToJson() et.Json {
	return et.Json{
		"started_at":   timezone.Format(s.StartedAt, timezone.RFC3339),
		"updated_at":   timezone.Format(s.UpdatedAt, timezone.RFC3339),
		"done_at":      timezone.Format(s.DoneAt, timezone.RFC3339),
		"id":           s.ID,
		"flow_id":      s.FlowId,
		"flow_tag":     s.FlowTag,
		"flow_version": s.FlowVersion,
		"code":         s.Code,
		"name":         s.Name,
		"status":       s.Status,
		"ctx":          s.Ctx,
		"params":       s.Params,
		"steps":        s.Steps,
		"tags":         s.Tags,
		"trigger":      s.Trigger,
		"current":      s.Current,
		"step":         s.Step,
		"step_id":      s.StepId,
		"is_done":      s.IsDone,
		"is_end":       s.IsEnd,
		"error":        s.getError(),
		"user_id":      s.UserId,
	}
}

/**
* ToString
* @return string
**/
func (s *Instance) ToString() string {
	return s.ToJson().ToString()
}

/**
* getStatus
* @return Status
**/
func (s *Instance) getStatus() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Status
}

/**
* getError
* @return string
**/
func (s *Instance) getError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Error
}

/**
* setStatus: Changes the status and notifies it; running again (a retry) clears the error of the attempt before
* @param status Status
**/
func (s *Instance) setStatus(status Status) {
	s.mu.Lock()
	if s.Status == status {
		s.mu.Unlock()
		return
	}
	if status == RUNNING {
		s.Error = ""
	}
	s.moveTo(status)
	s.mu.Unlock()
	s.push()
}

/**
* setFailed: Leaves the instance failed with its error in one change: who sees FAILED sees also why
* @param err error
**/
func (s *Instance) setFailed(err error) {
	s.mu.Lock()
	s.Error = err.Error()
	s.moveTo(FAILED)
	s.mu.Unlock()
	s.push()
}

/**
* moveTo: Writes the status and its dates; the caller holds mu
* @param status Status
**/
func (s *Instance) moveTo(status Status) {
	s.Status = status
	s.UpdatedAt = timezone.Now()
	switch status {
	case DONE:
		s.DoneAt = s.UpdatedAt
		s.IsDone = true
	case FAILED, CANCEL:
		s.DoneAt = s.UpdatedAt
	}
}

/**
* setCtx
* @param ctx et.Json, step int
* @return et.Json
**/
func (s *Instance) setCtx(ctx et.Json) et.Json {
	for k, v := range ctx {
		s.Ctx[k] = v
	}

	stepId := s.StepId
	if stepId == "" {
		return ctx
	}

	cp := et.Json{}
	maps.Copy(cp, ctx)
	s.Steps = append(s.Steps, et.Json{
		"step_id": stepId,
		"status":  s.getStatus(),
		"ctx":     cp,
		"result":  et.Json{},
		"error":   et.Json{},
	})

	s.push()
	return s.Ctx
}

/**
* setResult
* @param result et.Json, err error
* @return et.Json, error
**/
func (s *Instance) setResult(result et.Json, err error) *Instance {
	errMessage := et.Json{}
	if err != nil {
		errMessage = et.Json{
			"message": err.Error(),
		}
	}

	stepId := s.StepId
	if stepId == "" {
		return s
	}

	cp := et.Json{}
	maps.Copy(cp, result)
	for _, step := range s.Steps {
		if step.Str("step_id") == stepId {
			step["status"] = s.getStatus()
			step["result"] = cp
			step["error"] = errMessage
			break
		}
	}

	s.push()
	return s
}

/**
* setError
* @param err error
* @return error
**/
func (s *Instance) setError(err error) {
	if err != nil {
		s.mu.Lock()
		s.Error = err.Error()
		s.mu.Unlock()
	}
	s.push()
}

/**
* setTag
* @param tags et.Json
* @return et.Json
**/
func (s *Instance) setTag(tags et.Json) et.Json {
	maps.Copy(s.Tags, tags)
	s.push()
	return s.Tags
}

/**
* SetParams: Merges params into the instance params and notifies the change.
* @param params et.Json
* @return et.Json
**/
func (s *Instance) SetParams(params et.Json) et.Json {
	maps.Copy(s.Params, params)
	s.push()
	return s.Params
}

/**
* Done
* @return *Instance
**/
func (s *Instance) Done() *Instance {
	s.setStatus(DONE)
	return s
}

/**
* setEnd: Makes step the last one of the run (no current connection, IsEnd) and notifies the change.
* @param step *Step, stepId string
* @return bool
**/
func (s *Instance) setEnd(step *Step, stepId string) bool {
	s.mu.Lock()
	s.Step = step
	s.StepId = stepId
	s.goTo = 0
	s.Current = nil
	s.IsEnd = true
	ok := s.Step != nil
	s.mu.Unlock()
	s.push()
	return ok
}

/**
* setCurrent: Moves the instance to connection, whose source step becomes the current one, and notifies the change.
* @param connection *Connection
* @return bool
**/
func (s *Instance) setCurrent(connection *Connection) bool {
	s.mu.Lock()
	s.Current = connection
	s.Step, _ = s.flow.GetStep(connection.Source.StepId)
	s.StepId = connection.Source.StepId
	s.goTo = 0
	ok := s.Step != nil
	s.mu.Unlock()
	s.push()
	return ok
}

/**
* isStop
* @return bool
**/
func (s *Instance) isStop() bool {
	if s.Step != nil && s.Step.Stop {
		return true
	}

	if s.stop {
		return true
	}

	key := fmt.Sprintf("instance:%s:stop", s.ID)
	stop, _, err := cache.GetBool(key, false)
	if err != nil {
		return false
	}

	return stop
}

/**
* next
* @return bool
**/
func (s *Instance) next() bool {
	if s.isStop() {
		s.setStatus(PENDING)
		return false
	}

	if s.IsDone {
		return false
	}

	if s.IsEnd {
		// El último paso sin salida 0 conectada pudo elegir con goTo otra que sí lo está (un if con solo la rama falsa)
		connection, exists := s.flow.getOutput(s.StepId, s.goTo)
		if !exists {
			s.Done()
			return false
		}
		s.mu.Lock()
		s.IsEnd = false
		s.mu.Unlock()
		return s.follow(connection)
	}

	status := s.getStatus()
	if status == CANCEL {
		return false
	}

	if s.Current == nil {
		connection, exists := s.flow.getOutput(s.Trigger.StartId, s.goTo)
		if !exists {
			return false
		}
		return s.setCurrent(connection)
	} else {
		if s.Current.Source.Index != s.goTo {
			// La salida elegida con goTo sin conexión termina la ejecución en ese paso (no sigue por la salida 0)
			connection, exists := s.flow.getOutput(s.Current.Source.StepId, s.goTo)
			if !exists {
				s.Done()
				return false
			}
			s.setCurrent(connection)
		}
		return s.follow(s.Current)
	}
}

/**
* follow: Pasa al paso destino de connection: con su salida 0 conectada, esa conexión es la actual; sin ella, el paso es
* el último (setEnd), y su goTo todavía puede seguir por otra salida
* @param connection *Connection
* @return bool
**/
func (s *Instance) follow(connection *Connection) bool {
	stepId := connection.Target.StepId
	next, exists := s.flow.getOutput(stepId, 0)
	if exists {
		return s.setCurrent(next)
	}

	step, exists := s.flow.GetStep(stepId)
	if !exists {
		return false
	}
	return s.setEnd(step, stepId)
}

/**
* execution
* @return et.Json
**/
func (s *Instance) execution() et.Json {
	return et.Json{
		"instance_id": s.ID,
		"flow_id":     s.FlowId,
		"flow_tag":    s.FlowTag,
		"code":        s.Code,
		"name":        s.Name,
		"status":      s.Status,
		"trigger":     s.Trigger,
		"ctx":         s.Ctx,
	}
}

/**
* setGoto
* @param idx int
**/
func (s *Instance) setGoto(idx int) {
	s.goTo = idx
	s.again = nil
}

/**
* setAgain
* @param connection *Connection
**/
func (s *Instance) setAgain() {
	if s.again == nil {
		s.again = s.Current
		s.next()
	} else {
		s.setCurrent(s.again)
		s.running(s.Ctx)
	}
}

/**
* run
* @param ctx, tags et.Json, await bool
* @return et.Json, error
**/
func (s *Instance) Run(ctx et.Json, await bool) (et.Json, error) {
	var err error
	var result et.Json
	defer func() {
		s.Duration = timezone.Now().Sub(s.StartedAt)
		if err != nil {
			s.setError(err)
		}
	}()

	status := s.getStatus()
	if status == DONE {
		err = fmt.Errorf(MSG_INSTANCE_ALREADY_DONE, s.ID)
		return et.Json{}, err
	} else if status == RUNNING {
		err = fmt.Errorf(MSG_INSTANCE_ALREADY_RUNNING, status)
		return et.Json{}, err
	} else if status == ROLLBACK {
		err = fmt.Errorf(MSG_INSTANCE_ROLLBACK, s.ID)
		return et.Json{}, err
	} else if status == CANCEL {
		err = fmt.Errorf(MSG_INSTANCE_CANCEL, s.ID)
		return et.Json{}, err
	}

	if await {
		return s.running(ctx)
	}

	// Taken before the run starts, with its own ctx: the run writes both
	result = s.execution()
	result["ctx"] = s.Ctx.Clone()
	go func() {
		_, err := s.running(ctx)
		if err != nil {
			logs.Logf(packageName, MSG_INSTANCE_ERROR, s.ID, s.FlowId, s.StepId, err.Error())
		}
	}()

	return result, nil
}

/**
* running: Runs the instance; a failure is kept in s.Error (the instance's error), also when it runs in the background
* @param ctx et.Json
* @return (et.Json, error)
**/
func (s *Instance) running(ctx et.Json) (et.Json, error) {
	var result et.Json
	var err error
	for s.next() {
		step := s.Step
		if step == nil {
			err = errors.New(MSG_STEP_NOT_FOUND)
			s.setError(err)
			return et.Json{}, err
		}

		ctx = s.setCtx(ctx)
		result, err = step.Run(s, ctx)
		if err != nil {
			result, err = s.runResilience(ctx, err)
			if err != nil {
				result, err = s.runError(ctx, err)
			}
		}

		s.setResult(result, err)
		if err != nil {
			s.setError(err)
			return result, err
		}
	}
	return result, nil
}

/**
* runResilience
* @param ctx et.Json, err error
* @return (bool, error)
**/
func (s *Instance) runResilience(ctx et.Json, err error) (et.Json, error) {
	if s.flow.TotalAttempts == 0 {
		return et.Json{}, err
	}

	if s.resilience == nil {
		resilience, err := resilience.New()
		if err != nil {
			return et.Json{}, err
		}
		s.resilience = resilience
	}

	description := fmt.Sprintf("flow: %s,  %s", s.flow.Name, s.flow.Description)
	attempt, err := s.resilience.LoadInstance(resilience.Params{
		Id:            s.ID,
		Tag:           "workflow",
		Description:   description,
		TotalAttempts: s.flow.TotalAttempts,
		Interval:      s.flow.TimeAttempts,
		Tags:          s.Tags,
		Fn:            s.running,
		FnArgs:        []interface{}{ctx},
	})
	if err != nil {
		return et.Json{}, err
	}

	res, err := attempt.Run()
	if err != nil {
		return et.Json{}, err
	}

	if len(res) == 0 {
		return et.Json{}, errors.New(MSG_RESILIENCE_NO_RESULT)
	}

	result, ok := res[0].(et.Json)
	if !ok {
		return et.Json{}, errors.New(MSG_RESILIENCE_NO_RESULT)
	}

	return result, nil
}

/**
* runError: Runs the step attached to the error port of the current step and returns the original err.
* @param ctx et.Json, err error
* @return et.Json, error
**/
func (s *Instance) runError(ctx et.Json, err error) (et.Json, error) {
	if s.Step == nil {
		return et.Json{}, err
	}

	// The connections name the node by its key in the flow (StepId); its ID can be the catalog step's (error:throw)
	stepId := s.StepId
	if stepId == "" {
		stepId = s.Step.ID
	}
	connection, exists := s.flow.getError(stepId)
	if !exists {
		return et.Json{}, err
	}

	step, exists := s.flow.GetStep(connection.Target.StepId)
	if !exists {
		return et.Json{}, err
	}

	result, errStep := step.Run(s, ctx)
	// The step of the error port leaves the run running: it ends failed with the original error
	if errStep != nil {
		s.setFailed(errStep)
		return et.Json{}, errStep
	}
	s.setFailed(err)

	return result, err
}
