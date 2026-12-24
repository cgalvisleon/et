package frontend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/logs"
	"github.com/nats-io/nats.go"
)

const (
	DefaultHeartbeat   = 20 * time.Second
	DefaultMaxStreams  = 5
	DefaultMaxTotal    = 10000
	DefaultMaxSubjects = 64
	DefaultEventBuffer = 256
	DefaultMaxMessage  = 256 << 10
	eventsRetryMs      = 3000
	eventsWriteWait    = 10 * time.Second
	maxSubjectLength   = 256
	maxSubjectTokens   = 16
)

/**
* Events: The events of the platform for the sessions (Mode session) by Server-Sent Events: the server listens to NATS
* with its own credentials (the browser never gets them) and hands each session only the subjects it may hear: those
* covered by Patterns (fixed, with {placeholders} of the session) or by what Topics gives for the session. Routes under
* <Path><Session.Prefix>: GET /events?subject=… (the stream), POST /events/subscribe and /events/unsubscribe
**/
type Events struct {
	Topics      Topics        // what the project says a session may hear (optional; asked when a stream opens)
	Patterns    []string      // fixed patterns (EVENTS_TOPICS, comma separated), with {key} or {key.sub} of the session
	Broker      Broker        // NATS by default (NATS_HOST, NATS_USER, NATS_PASSWORD: a connection of its own)
	MaxStreams  int           // open streams of one session in this replica (EVENTS_MAX_STREAMS, 5); more is a 429
	MaxTotal    int           // open streams of this replica (EVENTS_MAX_TOTAL, 10000)
	MaxSubjects int           // subjects of one stream (EVENTS_MAX_SUBJECTS, 64)
	Heartbeat   time.Duration // a comment every so often, and the session checked (EVENTS_HEARTBEAT, 20 s)
	Buffer      int           // messages waiting for a slow browser; past it the stream closes (256)
	MaxMessage  int           // bytes of one message; a larger one is dropped (256 KiB)
}

/**
* Topics: What the project implements to say which subjects a session may hear (patterns as in Events.Patterns, without
* placeholders); the token is the one of the session, to ask the platform. An error closes nothing: the stream is not
* opened (502)
**/
type Topics interface {
	Topics(ctx context.Context, token string, in TopicsInput) ([]string, error)
}

/**
* TopicsInput: Who asks: the profile, the device and the IP of the session and what the browser sees of it
**/
type TopicsInput struct {
	Profile string
	Device  string
	IP      string
	Public  et.Json
}

/**
* Broker: Where the events come from: Subscribe a subject (NATS syntax, wildcards included) and get how to cut it;
* Flush waits until the server has the subscriptions; Ready says it is connected
**/
type Broker interface {
	Subscribe(subject string, handler func(subject string, data []byte)) (func(), error)
	Flush() error
	Ready() bool
}

var (
	// literalRx: a literal token of a subject (no $: the system subjects of NATS)
	literalRx = regexp.MustCompile(`^[A-Za-z0-9_:@=+-]{1,128}$`)
	// idRx: what a token pattern prefix* takes after its prefix (no :, so ask:* does not cover ask:result:x)
	idRx          = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	placeholderRx = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*)\}`)
)

/**
* eventsOf: The events with the environment and their defaults, validated: an invalid pattern stops the start
* @param e Events, env func(string) string
* @return Events, error
**/
func eventsOf(e Events, env func(string) string) (Events, error) {
	if patterns := listOf(envar.GetStr(env("EVENTS_TOPICS"), "")); len(patterns) > 0 {
		e.Patterns = patterns
	}
	for _, pattern := range e.Patterns {
		if _, err := patternOf(placeholderRx.ReplaceAllString(pattern, "x")); err != nil {
			return e, fmt.Errorf(MSG_EVENTS_PATTERN, pattern)
		}
	}

	or := func(name string, value, def int) int {
		if value <= 0 {
			value = def
		}
		return envar.GetInt(env(name), value)
	}
	e.MaxStreams = or("EVENTS_MAX_STREAMS", e.MaxStreams, DefaultMaxStreams)
	e.MaxTotal = or("EVENTS_MAX_TOTAL", e.MaxTotal, DefaultMaxTotal)
	e.MaxSubjects = or("EVENTS_MAX_SUBJECTS", e.MaxSubjects, DefaultMaxSubjects)
	if e.Heartbeat <= 0 {
		e.Heartbeat = DefaultHeartbeat
	}
	e.Heartbeat = envar.GetDuration(env("EVENTS_HEARTBEAT"), e.Heartbeat)
	if e.Buffer <= 0 {
		e.Buffer = DefaultEventBuffer
	}
	if e.MaxMessage <= 0 {
		e.MaxMessage = DefaultMaxMessage
	}
	if e.MaxStreams <= 0 || e.MaxTotal <= 0 || e.MaxSubjects <= 0 || e.Heartbeat < time.Second {
		return e, errors.New(MSG_EVENTS_LIMITS)
	}

	return e, nil
}

/**
* tokensOf: The tokens of a subject: not empty, at most 256 bytes and 16 tokens, none empty
* @param value string
* @return []string, bool
**/
func tokensOf(value string) ([]string, bool) {
	if value == "" || len(value) > maxSubjectLength {
		return nil, false
	}
	tokens := strings.Split(value, ".")
	if len(tokens) > maxSubjectTokens {
		return nil, false
	}

	return tokens, true
}

/**
* subjectOf: A subject the browser asks: literal tokens, * for one token and > only at the end
* @param value string
* @return []string, error
**/
func subjectOf(value string) ([]string, error) {
	tokens, ok := tokensOf(value)
	if !ok {
		return nil, errors.New("subject")
	}
	for i, token := range tokens {
		switch {
		case token == "*":
		case token == ">" && i == len(tokens)-1:
		case literalRx.MatchString(token):
		default:
			return nil, errors.New("subject")
		}
	}

	return tokens, nil
}

/**
* patternOf: A pattern of the server: the tokens of a subject plus prefix* (the prefix and one id, as log:* for log:<id>)
* @param value string
* @return []string, error
**/
func patternOf(value string) ([]string, error) {
	tokens, ok := tokensOf(value)
	if !ok {
		return nil, errors.New("pattern")
	}
	for i, token := range tokens {
		switch {
		case token == "*":
		case token == ">" && i == len(tokens)-1:
		case literalRx.MatchString(token):
		case strings.HasSuffix(token, "*") && literalRx.MatchString(token[:len(token)-1]):
		default:
			return nil, errors.New("pattern")
		}
	}

	return tokens, nil
}

/**
* covers: The pattern covers every subject the asked one can match (a literal is covered by itself, *, a prefix* that
* takes it or >; an asked * only by * or >; an asked > only by >)
* @param pattern, subject []string
* @return bool
**/
func covers(pattern, subject []string) bool {
	for i, p := range pattern {
		if p == ">" {
			return len(subject) > i
		}
		if i >= len(subject) {
			return false
		}
		s := subject[i]
		switch {
		case s == ">":
			return false
		case p == "*":
		case s == "*":
			return false
		case strings.HasSuffix(p, "*"):
			prefix := p[:len(p)-1]
			if !strings.HasPrefix(s, prefix) || !idRx.MatchString(s[len(prefix):]) {
				return false
			}
		case p != s:
			return false
		}
	}

	return len(subject) == len(pattern)
}

/**
* lookup: The text of a key of the session (user.id: nested) or empty
* @param data et.Json, path string
* @return string
**/
func lookup(data et.Json, path string) string {
	var current any = data
	for _, key := range strings.Split(path, ".") {
		switch v := current.(type) {
		case et.Json:
			current = v[key]
		case map[string]any:
			current = v[key]
		default:
			return ""
		}
	}

	switch v := current.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64, int, int64, bool:
		return fmt.Sprint(v)
	}

	return ""
}

/**
* fill: A pattern with its {placeholders} taken from the session; one without its value, or with a value that is not a
* literal token, is dropped (false)
* @param pattern string, data et.Json
* @return string, bool
**/
func fill(pattern string, data et.Json) (string, bool) {
	ok := true
	result := placeholderRx.ReplaceAllStringFunc(pattern, func(match string) string {
		value := lookup(data, match[1:len(match)-1])
		if !literalRx.MatchString(value) {
			ok = false
		}
		return value
	})

	return result, ok
}

/**
* hub: The open streams of this replica, by session
**/
type hub struct {
	Events
	mu      sync.Mutex
	streams map[string]map[string]*stream
	total   int
	conn    *event.Conn // the NATS connection of the default broker, closed with the server
}

/**
* stream: An open stream: its subscriptions, what the session may hear, the token it must never carry and its queue
**/
type stream struct {
	id      string
	session string
	allowed [][]string
	out     chan []byte
	done    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	subs    map[string]func()
	token   string
	reason  string
	max     int
}

/**
* newHub: The streams of a resolved configuration
* @param e Events
* @return *hub
**/
func newHub(e Events) *hub {
	return &hub{Events: e, streams: map[string]map[string]*stream{}}
}

/**
* open: A new stream of a session, within the limits (false: too many)
* @param session, token string, allowed [][]string
* @return *stream, bool
**/
func (h *hub) open(session, token string, allowed [][]string) (*stream, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.total >= h.MaxTotal || len(h.streams[session]) >= h.MaxStreams {
		return nil, false
	}

	st := &stream{
		id:      randomToken(16),
		session: session,
		allowed: allowed,
		out:     make(chan []byte, h.Buffer),
		done:    make(chan struct{}),
		subs:    map[string]func(){},
		token:   token,
		max:     h.MaxMessage,
	}
	if h.streams[session] == nil {
		h.streams[session] = map[string]*stream{}
	}
	h.streams[session][st.id] = st
	h.total++
	return st, true
}

/**
* get: The open stream of a session by its id
* @param session, id string
* @return *stream
**/
func (h *hub) get(session, id string) *stream {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.streams[session][id]
}

/**
* release: Forgets a stream that ended and cuts its subscriptions
* @param st *stream
**/
func (h *hub) release(st *stream) {
	st.stop("")
	st.unsubscribeAll()
	h.mu.Lock()
	defer h.mu.Unlock()
	if list := h.streams[st.session]; list != nil && list[st.id] == st {
		delete(list, st.id)
		h.total--
		if len(list) == 0 {
			delete(h.streams, st.session)
		}
	}
}

/**
* closeSession: Ends the streams of a session (signout, access, a new signin)
* @param session string
**/
func (h *hub) closeSession(session string) {
	h.mu.Lock()
	list := []*stream{}
	for _, st := range h.streams[session] {
		list = append(list, st)
	}
	h.mu.Unlock()
	for _, st := range list {
		st.stop("session")
	}
}

/**
* closeAll: Ends every stream (the server closes)
**/
func (h *hub) closeAll() {
	h.mu.Lock()
	all := []*stream{}
	for _, list := range h.streams {
		for _, st := range list {
			all = append(all, st)
		}
	}
	h.mu.Unlock()
	for _, st := range all {
		st.stop("shutdown")
	}
}

/**
* stop: Ends the stream once with a reason (session, overflow, shutdown)
* @param reason string
**/
func (st *stream) stop(reason string) {
	st.once.Do(func() {
		st.mu.Lock()
		st.reason = reason
		st.mu.Unlock()
		close(st.done)
	})
}

/**
* setToken: The token of the session the messages must not carry (renewed)
* @param token string
**/
func (st *stream) setToken(token string) {
	st.mu.Lock()
	st.token = token
	st.mu.Unlock()
}

/**
* allows: The asked subject is covered by a pattern of the session
* @param tokens []string
* @return bool
**/
func (st *stream) allows(tokens []string) bool {
	for _, pattern := range st.allowed {
		if covers(pattern, tokens) {
			return true
		}
	}

	return false
}

/**
* deliver: Queues a message for the browser: {sub, subject, data} on one data line (JSON compacted, or the text); one
* too large or with the token of the session is dropped; a full queue closes the stream (the browser reconnects)
* @param sub, subject string, data []byte
**/
func (st *stream) deliver(sub, subject string, data []byte) {
	if len(data) > st.max {
		logs.Logf(packageName, "events: a message of %d bytes dropped", len(data))
		return
	}
	st.mu.Lock()
	token := st.token
	st.mu.Unlock()
	if token != "" && bytes.Contains(data, []byte(token)) {
		logs.Logf(packageName, "events: a message with the token of the session dropped")
		return
	}

	var payload json.RawMessage
	compact := &bytes.Buffer{}
	if json.Valid(data) && json.Compact(compact, data) == nil {
		payload = compact.Bytes()
	} else {
		payload, _ = json.Marshal(string(data))
	}
	frame, err := json.Marshal(struct {
		Sub     string          `json:"sub"`
		Subject string          `json:"subject"`
		Data    json.RawMessage `json:"data"`
	}{sub, subject, payload})
	if err != nil {
		return
	}

	select {
	case <-st.done:
	case st.out <- append(append([]byte("data: "), frame...), '\n', '\n'):
	default:
		st.stop("overflow")
	}
}

/**
* subscribe: Subscribes the asked subjects the session may hear (those it already has, again, nothing) and says which
* were accepted and which rejected; a broker error rejects the subject
* @param broker Broker, subjects []string, max int
* @return []string, []string
**/
func (st *stream) subscribe(broker Broker, subjects []string, max int) ([]string, []string) {
	accepted, rejected := []string{}, []string{}
	for _, subject := range subjects {
		tokens, err := subjectOf(subject)
		if err != nil || !st.allows(tokens) {
			rejected = append(rejected, subject)
			continue
		}

		st.mu.Lock()
		_, has := st.subs[subject]
		full := len(st.subs) >= max
		st.mu.Unlock()
		if has {
			accepted = append(accepted, subject)
			continue
		}
		if full {
			rejected = append(rejected, subject)
			continue
		}

		sub := subject
		cancel, err := broker.Subscribe(sub, func(from string, data []byte) { st.deliver(sub, from, data) })
		if err != nil {
			rejected = append(rejected, subject)
			continue
		}
		st.mu.Lock()
		st.subs[sub] = cancel
		st.mu.Unlock()
		accepted = append(accepted, subject)
	}
	if len(accepted) > 0 {
		_ = broker.Flush()
	}

	return accepted, rejected
}

/**
* unsubscribe: Cuts the subscriptions of some subjects
* @param subjects []string
**/
func (st *stream) unsubscribe(subjects []string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, subject := range subjects {
		if cancel, ok := st.subs[subject]; ok {
			cancel()
			delete(st.subs, subject)
		}
	}
}

/**
* unsubscribeAll: Cuts every subscription of the stream
**/
func (st *stream) unsubscribeAll() {
	st.mu.Lock()
	defer st.mu.Unlock()
	for subject, cancel := range st.subs {
		cancel()
		delete(st.subs, subject)
	}
}

/**
* allowedFor: The patterns a session may hear: the fixed ones filled with the session and those of Topics
* @param ctx context.Context, rec *record, ip string
* @return [][]string, error
**/
func (m *sessions) allowedFor(ctx context.Context, rec *record, ip string) ([][]string, error) {
	data := et.Json{}
	for k, v := range rec.Public {
		data[k] = v
	}
	if rec.Profile != "" {
		data["profile_id"] = rec.Profile
	}

	result := [][]string{}
	for _, pattern := range m.hub.Patterns {
		filled, ok := fill(pattern, data)
		if !ok {
			continue
		}
		if tokens, err := patternOf(filled); err == nil {
			result = append(result, tokens)
		}
	}

	if m.hub.Topics != nil {
		topics, err := m.hub.Topics.Topics(ctx, rec.Token, TopicsInput{Profile: rec.Profile, Device: rec.Device, IP: ip, Public: publicOf(data, nil)})
		if err != nil {
			return nil, err
		}
		for _, topic := range topics {
			tokens, err := patternOf(strings.TrimSpace(topic))
			if err != nil {
				logs.Logf(packageName, "events: an invalid topic of the project dropped")
				continue
			}
			result = append(result, tokens)
		}
	}

	return result, nil
}

/**
* streamEvents: GET <prefix>/events?subject=…: the stream of a session with a profile (pending: 403); it subscribes the
* asked subjects the session may hear (one invalid or not covered goes to rejected), sends ready {stream, subjects,
* rejected, heartbeat}, then the messages and a
* comment every Heartbeat (when the session is checked: gone or expired, the stream ends with end {reason})
* @param w http.ResponseWriter, r *http.Request
**/
func (m *sessions) streamEvents(w http.ResponseWriter, r *http.Request) {
	id, rec, ok := m.guard(w, r)
	if !ok {
		return
	}
	if rec.Pending {
		answer(w, r, http.StatusForbidden, et.Json{"message": MSG_FORBIDDEN})
		return
	}
	flusher, canFlush := w.(http.Flusher)
	broker := m.hub.Broker
	if !canFlush || broker == nil || !broker.Ready() {
		logs.Logf(packageName, "events → 503 (broker)")
		answer(w, r, http.StatusServiceUnavailable, et.Json{"message": MSG_UNAVAILABLE})
		return
	}

	subjects := r.URL.Query()["subject"]
	if len(subjects) > m.hub.MaxSubjects {
		answer(w, r, http.StatusBadRequest, et.Json{"message": MSG_BAD_REQUEST})
		return
	}

	ip := remoteAddr(r, m.TrustedHops)
	allowed, err := m.allowedFor(r.Context(), rec, ip)
	if err != nil {
		authFail(w, r, "events", err)
		return
	}
	st, ok := m.hub.open(id, rec.Token, allowed)
	if !ok {
		logs.Logf(packageName, "events → 429 (streams)")
		answer(w, r, http.StatusTooManyRequests, et.Json{"message": MSG_TOO_MANY_REQUESTS})
		return
	}
	defer m.hub.release(st)
	accepted, rejected := st.subscribe(broker, subjects, m.hub.MaxSubjects)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	write := func(data []byte) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(eventsWriteWait))
		if _, err := w.Write(data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	ready, _ := json.Marshal(et.Json{"stream": st.id, "subjects": accepted, "rejected": rejected, "heartbeat": int(m.hub.Heartbeat.Seconds())})
	if !write([]byte(fmt.Sprintf("retry: %d\nevent: ready\ndata: %s\n\n", eventsRetryMs, ready))) {
		return
	}
	logs.Logf(packageName, "events: stream opened (%d subjects, %d rejected)", len(accepted), len(rejected))

	ticker := time.NewTicker(m.hub.Heartbeat)
	defer ticker.Stop()
	end := func(reason string) {
		data, _ := json.Marshal(et.Json{"reason": reason})
		write([]byte("event: end\ndata: " + string(data) + "\n\n"))
		logs.Logf(packageName, "events: stream ended (%s)", reason)
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-st.done:
			st.mu.Lock()
			reason := st.reason
			st.mu.Unlock()
			end(reason)
			return
		case frame := <-st.out:
			if !write(frame) {
				return
			}
		case <-ticker.C:
			current := m.load(r.Context(), id)
			if current == nil || current.Pending {
				end("session")
				return
			}
			st.setToken(current.Token)
			if !write([]byte(": ping\n\n")) {
				return
			}
		}
	}
}

/**
* changeEvents: POST <prefix>/events/subscribe|unsubscribe {stream, subjects}: changes the subjects of an open stream
* of the session in this replica (another replica: 404, the browser opens the stream again with all its subjects)
* @param subscribe bool
* @return http.HandlerFunc
**/
func (m *sessions) changeEvents(subscribe bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, rec, ok := m.guard(w, r)
		if !ok {
			return
		}
		if rec.Pending {
			answer(w, r, http.StatusForbidden, et.Json{"message": MSG_FORBIDDEN})
			return
		}
		body, ok := bodyOf(w, r)
		if !ok {
			answer(w, r, http.StatusBadRequest, et.Json{"message": MSG_BAD_REQUEST})
			return
		}
		subjects := []string{}
		for _, item := range body.Array("subjects") {
			value, isText := item.(string)
			if !isText {
				answer(w, r, http.StatusBadRequest, et.Json{"message": MSG_BAD_REQUEST})
				return
			}
			subjects = append(subjects, value)
		}
		if len(subjects) == 0 || len(subjects) > m.hub.MaxSubjects {
			answer(w, r, http.StatusBadRequest, et.Json{"message": MSG_BAD_REQUEST})
			return
		}

		st := m.hub.get(id, body.Str("stream"))
		if st == nil {
			answer(w, r, http.StatusNotFound, et.Json{"message": MSG_NOT_FOUND})
			return
		}
		if !subscribe {
			st.unsubscribe(subjects)
			answer(w, r, http.StatusOK, et.Json{"subjects": subjects})
			return
		}

		accepted, rejected := st.subscribe(m.hub.Broker, subjects, m.hub.MaxSubjects)
		answer(w, r, http.StatusOK, et.Json{"subjects": accepted, "rejected": rejected})
	}
}

/**
* natsBroker: The broker on a NATS connection of et/event
**/
type natsBroker struct {
	conn *event.Conn
}

/**
* NATSBroker: A broker on a NATS connection of the caller (event.LoadTo); the server opens its own from NATS_HOST,
* NATS_USER and NATS_PASSWORD when Events.Broker is nil
* @param conn *event.Conn
* @return Broker
**/
func NATSBroker(conn *event.Conn) Broker {
	return natsBroker{conn: conn}
}

/**
* Subscribe: A NATS subscription that hands each message (its subject and its bytes)
* @param subject string, handler func(subject string, data []byte)
* @return func(), error
**/
func (b natsBroker) Subscribe(subject string, handler func(subject string, data []byte)) (func(), error) {
	sub, err := b.conn.Conn.Subscribe(subject, func(m *nats.Msg) { handler(m.Subject, m.Data) })
	if err != nil {
		return nil, err
	}

	return func() { _ = sub.Unsubscribe() }, nil
}

/**
* Flush: Waits until the NATS server has the subscriptions (2 s at most)
* @return error
**/
func (b natsBroker) Flush() error {
	return b.conn.Conn.FlushTimeout(2 * time.Second)
}

/**
* Ready: The connection is up
* @return bool
**/
func (b natsBroker) Ready() bool {
	return b.conn != nil && b.conn.Conn != nil && b.conn.Conn.IsConnected()
}

/**
* loadBroker: The default broker of the events: a NATS connection of its own from NATS_HOST, NATS_USER and NATS_PASSWORD
* @return error
**/
func (h *hub) loadBroker() error {
	if h.Broker != nil {
		return nil
	}

	conn, err := event.LoadTo(event.Params{
		Host:     envar.GetStr("NATS_HOST", ""),
		User:     envar.GetStr("NATS_USER", ""),
		Password: envar.GetStr("NATS_PASSWORD", ""),
	})
	if err != nil {
		return fmt.Errorf(MSG_EVENTS_NATS, err.Error())
	}
	h.conn = conn
	h.Broker = NATSBroker(conn)
	return nil
}
