package jwf

import (
	"encoding/json"
	"errors"
	"maps"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/reg"
	"github.com/cgalvisleon/et/timezone"
)

type Kind string

const (
	KindFunction        Kind = "function"
	KindTrigger         Kind = "trigger"
	KindAction          Kind = "action"
	KindCondition       Kind = "condition"
	KindDelay           Kind = "delay"
	KindBucle           Kind = "bucle"
	KindIAAgent         Kind = "ia_agent"
	LANGUAGE_JAVASCRIPT      = "javascript"
)

var (
	ErrStepNotFound                = errors.New(MSG_STEP_NOT_FOUND)
	ErrrStepNotFound               = ErrStepNotFound // Deprecated: use ErrStepNotFound
	KindList         map[Kind]bool = map[Kind]bool{
		KindFunction:  true,
		KindTrigger:   true,
		KindAction:    true,
		KindCondition: true,
	}

	StepStatusList map[Status]bool = map[Status]bool{
		SYSTEM:   true,
		ACTIVE:   true,
		ARCHIVED: true,
		CANCEL:   true,
	}
)

type Step struct {
	CreatedAt   time.Time           `json:"created_at"`
	UpdatedAt   time.Time           `json:"updated_at"`
	OwnerId     string              `json:"owner_id"`
	ID          string              `json:"id"`
	Kind        Kind                `json:"kind"`
	Tag         string              `json:"tag"`
	Version     string              `json:"version"`
	Status      Status              `json:"status"`
	Title       string              `json:"title"`
	Description string              `json:"description"`
	Definition  []*Script           `json:"definition"`
	Config      et.Json             `json:"config"`
	Params      et.Json             `json:"params"`
	Inputs      int                 `json:"inputs"`
	Outputs     int                 `json:"outputs"`
	Stop        bool                `json:"stop"`
	ctx         et.Json             `json:"-"`
	fn          fnStep              `json:"-"`
	isDebug     bool                `json:"-"`
	isChanged   bool                `json:"-"`
	bindings    map[string]any      `json:"-"`
	onStatus    func(status Status) `json:"-"`
	onChange    func(data et.Json)  `json:"-"`
	onLog       func(line et.Json)  `json:"-"`
}

/**
* newStep
* @param ownerId, id string, kind Kind, tag, version, title string
* @return *Step
**/
func newStep(ownerId, id string, kind Kind, tag, version, title string) *Step {
	if version == "" {
		version = "1.0.0"
	}

	id = reg.GetUUID(id)
	now := timezone.Now()
	result := &Step{
		CreatedAt:   now,
		UpdatedAt:   now,
		OwnerId:     ownerId,
		ID:          id,
		Kind:        kind,
		Tag:         tag,
		Version:     version,
		Status:      ACTIVE,
		Title:       title,
		Description: "",
		Definition:  []*Script{},
		Config:      et.Json{},
		ctx:         et.Json{},
		Params:      et.Json{},
		Inputs:      0,
		Outputs:     1,
		Stop:        false,
		bindings:    make(map[string]any),
	}
	return result
}

/**
* LoadStep: Rebuilds a step from its JSON definition and wires it up (bindings, params and ctx).
* @param def et.Json
* @return *Step, error
**/
func LoadStep(def et.Json) (*Step, error) {
	bt, err := def.ToByte()
	if err != nil {
		return nil, err
	}

	var result *Step
	if err := json.Unmarshal(bt, &result); err != nil {
		return nil, err
	}

	return result.Up(), nil
}

/**
* Up: Restores what json.Unmarshal cannot (onStatus, bindings, params and ctx wrappers). Exported, unlike
* Flow.up, because the consumer rebuilds steps from JSON on its own and has to call it afterwards.
* @return *Step
**/
func (s *Step) Up() *Step {
	if s.onStatus == nil {
		s.onStatus = func(status Status) {}
	}
	s.bindings = Bindings(s.bindings)
	s.wrapperParams()
	s.wrapperCtx()
	return s
}

/**
* ToJson
* @return et.Json
**/
func (s *Step) ToJson() et.Json {
	return et.Json{
		"created_at":  timezone.Format(s.CreatedAt, timezone.RFC3339),
		"updated_at":  timezone.Format(s.UpdatedAt, timezone.RFC3339),
		"owner_id":    s.OwnerId,
		"id":          s.ID,
		"kind":        s.Kind,
		"tag":         s.Tag,
		"version":     s.Version,
		"status":      s.Status,
		"title":       s.Title,
		"description": s.Description,
		"definition":  s.Definition,
		"config":      s.Config,
		"params":      s.Params,
		"inputs":      s.Inputs,
		"outputs":     s.Outputs,
		"stop":        s.Stop,
	}
}

/**
* ToString
* @return string
**/
func (s *Step) ToString() string {
	return s.ToJson().ToString()
}

/**
* OnStatus
* @param fn func(status Status)
**/
func (s *Step) OnStatus(fn func(status Status)) {
	s.onStatus = fn
}

/**
* OnChange
* @param fn func(data et.Json) error
**/
func (s *Step) OnChange(fn func(data et.Json)) {
	s.onChange = fn
}

/**
* OnLog: Receives each console line of the step when it runs alone (a Test, without instance): {level, message, at, step_id}
* @param fn func(line et.Json)
**/
func (s *Step) OnLog(fn func(line et.Json)) {
	s.onLog = fn
}

/**
* setStatus
* @param status Status
**/
func (s *Step) setStatus(status Status) {
	if s.onStatus != nil {
		s.onStatus(status)
	}
	if s.onChange != nil {
		s.onChange(s.ToJson())
	}
}

/**
* statusFor: Reports a status of a run of the step: to its instance when it runs in one (the step is shared by every run
* of its flow, so it keeps no callback of a run) or, alone (a Test), to its own hooks
* @param instance *Instance, status Status
**/
func (s *Step) statusFor(instance *Instance, status Status) {
	if instance != nil {
		instance.setStatus(status)
		return
	}
	s.setStatus(status)
}

/**
* failFor: Reports that a run of the step failed, with its error, as statusFor does with a status
* @param instance *Instance, err error
**/
func (s *Step) failFor(instance *Instance, err error) {
	if instance != nil {
		instance.setFailed(err)
		return
	}
	s.setStatus(FAILED)
}

/**
* SetBinding
* @param name string, value interface{}
* @return *Step
**/
func (s *Step) SetBinding(name string, value interface{}) *Step {
	if s.bindings == nil {
		s.bindings = make(map[string]any)
	}
	s.bindings[name] = value
	return s
}

/**
* RunFunction
* @param instance *Instance, ctx et.Json
* @return et.Json, error
**/
func (s *Step) RunFunction(instance *Instance, ctx et.Json) (et.Json, error) {
	if s.fn == nil {
		return et.Json{}, nil
	}
	s.statusFor(instance, RUNNING)
	result, err := s.fn(instance, ctx)
	if err != nil {
		s.failFor(instance, err)
		return et.Json{}, err
	}
	return result, nil
}

/**
* RunScript: Runs the definition with the bindings of the step plus those of the run (its instance: UserId, InstanceId,
* ctx, goTo…), in a map of this run: the step is shared by every run of its flow and is never written here
* @param instance *Instance, ctx et.Json
* @return et.Json, error
**/
func (s *Step) RunScript(instance *Instance, ctx et.Json) (et.Json, error) {
	result := et.Json{}
	s.statusFor(instance, RUNNING)
	bindings := make(map[string]any, len(s.bindings)+16)
	maps.Copy(bindings, s.bindings)
	if instance != nil {
		maps.Copy(bindings, instance.bindings)
	} else if s.onLog != nil {
		bindings["console"] = consoleOf("", func(line et.Json) {
			line["step_id"] = s.ID
			s.onLog(line)
		})
	}
	value, err := RunScripts(s.Definition, ctx, bindings)
	if err != nil {
		s.failFor(instance, err)
		return et.Json{}, err
	}
	if instance != nil {
		result = instance.Ctx
	} else if object, ok := objectOf(value); ok {
		result = object
	}
	return result, nil
}

/**
* objectOf: The value of a script as an object (a JavaScript object exports as map[string]any), and whether it is one
* @param value any
* @return et.Json, bool
**/
func objectOf(value any) (et.Json, bool) {
	switch v := value.(type) {
	case et.Json:
		return v, true
	case map[string]any:
		return et.Json(v), true
	}
	return et.Json{}, false
}

/**
* Run
* @param instance *Instance, ctx et.Json
* @return error
**/
func (s *Step) Run(instance *Instance, ctx et.Json) (et.Json, error) {
	if s.fn != nil {
		return s.RunFunction(instance, ctx)
	}
	return s.RunScript(instance, ctx)
}
