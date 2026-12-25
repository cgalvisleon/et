package frontend

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cgalvisleon/et/event"
)

/**
* memBroker: A broker in memory with the matching of NATS (*, >) for the tests
**/
type memBroker struct {
	mu   sync.Mutex
	subs map[int]memSub
	next int
	down bool
}

type memSub struct {
	tokens  []string
	handler func(string, []byte)
}

func newMemBroker() *memBroker {
	return &memBroker{subs: map[int]memSub{}}
}

func (b *memBroker) Subscribe(subject string, handler func(string, []byte)) (func(), error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	id := b.next
	b.subs[id] = memSub{tokens: strings.Split(subject, "."), handler: handler}
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}, nil
}

func (b *memBroker) Flush() error { return nil }

func (b *memBroker) Ready() bool { return !b.down }

/**
* count: The open subscriptions
* @return int
**/
func (b *memBroker) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

/**
* publish: Hands a message to every subscription that matches it (NATS rules)
* @param subject string, data []byte
**/
func (b *memBroker) publish(subject string, data []byte) {
	tokens := strings.Split(subject, ".")
	b.mu.Lock()
	list := []memSub{}
	for _, sub := range b.subs {
		if natsMatch(sub.tokens, tokens) {
			list = append(list, sub)
		}
	}
	b.mu.Unlock()
	for _, sub := range list {
		sub.handler(subject, data)
	}
}

/**
* natsMatch: A subscription of NATS takes a subject
* @param sub, subject []string
* @return bool
**/
func natsMatch(sub, subject []string) bool {
	for i, token := range sub {
		if token == ">" {
			return len(subject) > i
		}
		if i >= len(subject) || (token != "*" && token != subject[i]) {
			return false
		}
	}
	return len(sub) == len(subject)
}

/**
* topicsOf: A Topics of the tests: the user u1 also hears its own subject; an error for the user down
**/
type topicsOf struct{ fail bool }

func (t topicsOf) Topics(ctx context.Context, token string, in TopicsInput) ([]string, error) {
	if t.fail {
		return nil, errors.New("platform down")
	}
	if !strings.HasPrefix(token, "acc.") || in.Profile != "p1" {
		return nil, errors.New("no token")
	}
	return []string{"own." + in.Profile + ".>", "bad..topic"}, nil
}

/**
* eventsTest: A server in Mode session with events on a memory broker, served over a real listener (streaming)
* @param t *testing.T, broker *memBroker, change func(*Events)
* @return *httptest.Server, *fakeAuth
**/
func eventsTest(t *testing.T, broker *memBroker, change func(*Events)) (*httptest.Server, http.Handler, *fakeAuth) {
	t.Helper()
	auth, p := &fakeAuth{}, newPlatform(t)
	h := sessionTest(t, auth, p, func(s *Session) {
		s.Events = &Events{
			Broker:    broker,
			Topics:    topicsOf{},
			Patterns:  []string{"cstudio.cstudio.*.*", "log:*", "user.{user.id}.*", "tenant.{tenant_id}.>", "missing.{nope}"},
			Heartbeat: time.Second,
		}
		if change != nil {
			change(s.Events)
		}
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, h, auth
}

/**
* signedIn: A browser with a session that chose the profile p1
* @param t *testing.T, h http.Handler
* @return *client
**/
func signedIn(t *testing.T, h http.Handler) *client {
	c := &client{t: t, h: h}
	if rec := c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil); rec.Code != 200 {
		t.Fatalf("signin: %d", rec.Code)
	}
	if rec := c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil); rec.Code != 200 {
		t.Fatalf("access: %d", rec.Code)
	}
	return c
}

/**
* sse: An open event stream read by events (name and data)
**/
type sse struct {
	res    *http.Response
	events chan [2]string
	raw    strings.Builder
	mu     sync.Mutex
}

/**
* openStream: Opens GET /app/demo/auth/events with the cookie of the browser and the subjects
* @param t *testing.T, srv *httptest.Server, c *client, subjects ...string
* @return *sse, int
**/
func openStream(t *testing.T, srv *httptest.Server, c *client, subjects ...string) (*sse, int) {
	t.Helper()
	query := ""
	for i, subject := range subjects {
		if i == 0 {
			query = "?"
		} else {
			query += "&"
		}
		query += "subject=" + subject
	}
	req, _ := http.NewRequest("GET", srv.URL+"/app/demo/auth/events"+query, nil)
	req.Header.Set("Accept", "text/event-stream")
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, res.StatusCode
	}
	s := &sse{res: res, events: make(chan [2]string, 64)}
	t.Cleanup(func() { res.Body.Close() })
	go func() {
		defer close(s.events)
		scanner := bufio.NewScanner(res.Body)
		name, data := "message", ""
		for scanner.Scan() {
			line := scanner.Text()
			s.mu.Lock()
			s.raw.WriteString(line + "\n")
			s.mu.Unlock()
			switch {
			case line == "":
				if data != "" {
					s.events <- [2]string{name, data}
				}
				name, data = "message", ""
			case strings.HasPrefix(line, "event: "):
				name = line[7:]
			case strings.HasPrefix(line, "data: "):
				data = line[6:]
			}
		}
	}()
	return s, 200
}

/**
* next: The next event within a wait (empty name: none or the stream closed)
* @param wait time.Duration
* @return string, string
**/
func (s *sse) next(wait time.Duration) (string, string) {
	select {
	case e, ok := <-s.events:
		if !ok {
			return "", ""
		}
		return e[0], e[1]
	case <-time.After(wait):
		return "", ""
	}
}

func TestEventsStream(t *testing.T) {
	broker := newMemBroker()
	srv, h, auth := eventsTest(t, broker, nil)

	// Without a session 401; a pending session 403
	if _, code := openStream(t, srv, &client{t: t, h: h}); code != 401 {
		t.Fatalf("without a session: %d", code)
	}
	pending := &client{t: t, h: h}
	pending.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil)
	if _, code := openStream(t, srv, pending); code != 403 {
		t.Fatalf("pending: %d", code)
	}

	c := signedIn(t, h)
	s, code := openStream(t, srv, c, "cstudio.cstudio.users.*", "log:0193abcd-ef", "user.u1.inbox", "own.p1.x.y", "tenant.tenant:default.a.b",
		">", "cstudio.>", "log:*", "ask:result:x", "user.u2.inbox", "_INBOX.x", "missing.x", "a..b")
	if code != 200 {
		t.Fatalf("open: %d", code)
	}
	name, data := s.next(2 * time.Second)
	var ready struct {
		Stream   string   `json:"stream"`
		Subjects []string `json:"subjects"`
		Rejected []string `json:"rejected"`
	}
	if name != "ready" || json.Unmarshal([]byte(data), &ready) != nil {
		t.Fatalf("ready: %s %s", name, data)
	}
	if strings.Join(ready.Subjects, " ") != "cstudio.cstudio.users.* log:0193abcd-ef user.u1.inbox own.p1.x.y tenant.tenant:default.a.b" {
		t.Errorf("accepted %v", ready.Subjects)
	}
	if strings.Join(ready.Rejected, " ") != "> cstudio.> log:* ask:result:x user.u2.inbox _INBOX.x missing.x a..b" {
		t.Errorf("rejected %v", ready.Rejected)
	}
	if s.res.Header.Get("Content-Type") != "text/event-stream; charset=utf-8" || s.res.Header.Get("X-Accel-Buffering") != "no" || s.res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("headers %v", s.res.Header)
	}

	// A change arrives with the subject it was subscribed by; a subject not subscribed, no
	broker.publish("cstudio.cstudio.users.u9", []byte("{\n \"action\": \"create\"\n}"))
	broker.publish("cstudio.cstudio.roles.r1", []byte(`{"action":"create"}`))
	broker.publish("log:0193abcd-ef", []byte("plain text"))
	name, data = s.next(2 * time.Second)
	if name != "message" || data != `{"sub":"cstudio.cstudio.users.*","subject":"cstudio.cstudio.users.u9","data":{"action":"create"}}` {
		t.Fatalf("change: %s %s", name, data)
	}
	if name, data = s.next(2 * time.Second); data != `{"sub":"log:0193abcd-ef","subject":"log:0193abcd-ef","data":"plain text"}` {
		t.Fatalf("log: %s %s", name, data)
	}

	// A message with the token of the session never goes out
	auth.mu.Lock()
	token := auth.issued[len(auth.issued)-1]
	auth.mu.Unlock()
	broker.publish("user.u1.inbox", []byte(`{"leak":"`+token+`"}`))
	broker.publish("user.u1.inbox", []byte(`{"ok":1}`))
	if _, data = s.next(2 * time.Second); data != `{"sub":"user.u1.inbox","subject":"user.u1.inbox","data":{"ok":1}}` {
		t.Fatalf("after the token: %s", data)
	}

	// Subscribe and unsubscribe on the stream (CSRF required, only what the session may hear)
	if rec := c.do("POST", "/app/demo/auth/events/subscribe", `{"stream":"`+ready.Stream+`","subjects":["cstudio.cstudio.roles.r1","secret.x"]}`, nil); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"subjects":["cstudio.cstudio.roles.r1"]`) || !strings.Contains(rec.Body.String(), `"rejected":["secret.x"]`) {
		t.Fatalf("subscribe: %d %s", rec.Code, rec.Body)
	}
	csrf := c.csrf
	c.csrf = ""
	if rec := c.do("POST", "/app/demo/auth/events/subscribe", `{"stream":"`+ready.Stream+`","subjects":["log:x1"]}`, nil); rec.Code != 403 {
		t.Fatalf("subscribe without csrf: %d", rec.Code)
	}
	c.csrf = csrf
	if rec := c.do("POST", "/app/demo/auth/events/subscribe", `{"stream":"other","subjects":["log:x1"]}`, nil); rec.Code != 404 {
		t.Fatalf("subscribe to another stream: %d", rec.Code)
	}
	broker.publish("cstudio.cstudio.roles.r1", []byte(`{"n":2}`))
	if _, data = s.next(2 * time.Second); !strings.Contains(data, `"sub":"cstudio.cstudio.roles.r1"`) {
		t.Fatalf("subscribed later: %s", data)
	}
	if rec := c.do("POST", "/app/demo/auth/events/unsubscribe", `{"stream":"`+ready.Stream+`","subjects":["cstudio.cstudio.roles.r1"]}`, nil); rec.Code != 200 {
		t.Fatalf("unsubscribe: %d", rec.Code)
	}
	broker.publish("cstudio.cstudio.roles.r1", []byte(`{"n":3}`))
	broker.publish("user.u1.inbox", []byte(`{"n":4}`))
	if _, data = s.next(2 * time.Second); !strings.Contains(data, `{"n":4}`) {
		t.Fatalf("after unsubscribe: %s", data)
	}

	// A heartbeat comes as a comment
	time.Sleep(1200 * time.Millisecond)
	s.mu.Lock()
	raw := s.raw.String()
	s.mu.Unlock()
	if !strings.Contains(raw, ": ping") || !strings.HasPrefix(raw, "retry: 3000\n") {
		t.Errorf("heartbeat / retry: %q", raw)
	}

	// Another session of the same browser hears only its own subscriptions
	other := signedIn(t, h)
	o, _ := openStream(t, srv, other, "log:other1")
	o.next(2 * time.Second)
	broker.publish("user.u1.inbox", []byte(`{"n":5}`))
	if name, _ := o.next(300 * time.Millisecond); name != "" {
		t.Errorf("the other session received %s", name)
	}
	s.next(2 * time.Second)

	// Signout ends the stream at once (end {reason: session}) and drops its subscriptions
	before := broker.count()
	if rec := c.do("POST", "/app/demo/auth/signout", "", nil); rec.Code != 200 {
		t.Fatalf("signout: %d", rec.Code)
	}
	if name, data = s.next(2 * time.Second); name != "end" || data != `{"reason":"session"}` {
		t.Fatalf("end: %s %s", name, data)
	}
	if name, _ = s.next(2 * time.Second); name != "" {
		t.Fatalf("the stream is still open")
	}
	deadline := time.Now().Add(2 * time.Second)
	for broker.count() >= before && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if broker.count() != 1 {
		t.Errorf("subscriptions left: %d (want only the other session's)", broker.count())
	}

	s.mu.Lock()
	raw = s.raw.String()
	s.mu.Unlock()
	auth.mu.Lock()
	for _, issued := range auth.issued {
		if strings.Contains(raw, issued) {
			t.Fatalf("the stream carried a token")
		}
	}
	auth.mu.Unlock()
}

func TestEventsLimits(t *testing.T) {
	broker := newMemBroker()
	srv, h, _ := eventsTest(t, broker, func(e *Events) { e.MaxStreams = 2; e.Buffer = 2 })
	c := signedIn(t, h)
	a, _ := openStream(t, srv, c, "log:a1")
	a.next(time.Second)
	b, _ := openStream(t, srv, c, "log:b1")
	b.next(time.Second)
	if _, code := openStream(t, srv, c, "log:c1"); code != 429 {
		t.Fatalf("a third stream: %d", code)
	}

	// A slow browser: the queue fills and the stream closes (overflow); the browser reconnects
	for i := 0; i < 2000; i++ {
		broker.publish("log:a1", []byte(`{"padding":"`+strings.Repeat("x", 4000)+`"}`))
	}
	ended := false
	for i := 0; i < 3000; i++ {
		name, data := a.next(2 * time.Second)
		if name == "" {
			break
		}
		if name == "end" && data == `{"reason":"overflow"}` {
			ended = true
			break
		}
	}
	if !ended {
		t.Error("the slow stream did not end with overflow")
	}

	// The broker is down: no stream (503)
	broker.down = true
	if _, code := openStream(t, srv, signedIn(t, h)); code != 503 {
		t.Errorf("broker down: %d", code)
	}
}

func TestEventsSessionGone(t *testing.T) {
	// Another replica ends the session (signout there, or it expired): the heartbeat of this one ends the stream
	broker := newMemBroker()
	var store SessionStore
	auth, p := &fakeAuth{}, newPlatform(t)
	h := sessionTest(t, auth, p, func(s *Session) {
		store = s.Store
		s.Events = &Events{Broker: broker, Patterns: []string{"log:*"}, Heartbeat: time.Second}
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	st, code := openStream(t, srv, signedIn(t, h), "log:a1")
	if code != 200 {
		t.Fatalf("open: %d", code)
	}
	st.next(time.Second)
	mem := store.(*memoryStore)
	mem.mu.Lock()
	mem.items = map[string]memoryItem{}
	mem.mu.Unlock()
	if name, data := st.next(3 * time.Second); name != "end" || data != `{"reason":"session"}` {
		t.Fatalf("end: %s %s", name, data)
	}
}

func TestEventsTopicsError(t *testing.T) {
	broker := newMemBroker()
	srv, h, _ := eventsTest(t, broker, func(e *Events) { e.Topics = topicsOf{fail: true} })
	if _, code := openStream(t, srv, signedIn(t, h), "log:a1"); code != 502 {
		t.Fatalf("topics error: %d", code)
	}
}

func TestEventsConfig(t *testing.T) {
	env := envOf("")
	if _, err := eventsOf(Events{Patterns: []string{"a.>.b"}}, env); err == nil {
		t.Error("> in the middle")
	}
	if _, err := eventsOf(Events{Patterns: []string{"$SYS.>"}}, env); err == nil {
		t.Error("a system subject")
	}
	if e, err := eventsOf(Events{Patterns: []string{"user.{user.id}.*", "log:*"}}, env); err != nil || e.MaxStreams != DefaultMaxStreams || e.Heartbeat != DefaultHeartbeat {
		t.Errorf("defaults: %v %+v", err, e)
	}

	for _, tc := range []struct {
		pattern, subject string
		want             bool
	}{
		{"a.*", "a.b", true}, {"a.*", "a.*", true}, {"a.*", "a.>", false}, {"a.*", "a.b.c", false},
		{"a.>", "a.b.c", true}, {"a.>", "a.>", true}, {"a.>", "a", false},
		{"log:*", "log:abc", true}, {"log:*", "log:", false}, {"log:*", "log:a:b", false}, {"log:*", "log:*", false},
		{"a.b", "a.b", true}, {"a.b", "a.*", false},
	} {
		p, _ := patternOf(tc.pattern)
		s, err := subjectOf(tc.subject)
		if err != nil {
			if tc.want {
				t.Errorf("%s: %v", tc.subject, err)
			}
			continue
		}
		if covers(p, s) != tc.want {
			t.Errorf("%s covers %s: want %v", tc.pattern, tc.subject, tc.want)
		}
	}

	// Without Events no route is mounted
	h := sessionTest(t, &fakeAuth{}, newPlatform(t), nil)
	if rec := get(h, "GET", "/app/demo/auth/events", nil, ""); strings.Contains(rec.Header().Get("Content-Type"), "event-stream") || rec.Code == 401 {
		t.Errorf("events without Events: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
}

/**
* TestEventsNATS: The default broker against a real NATS (FRONTEND_TEST_NATS=nats://user:pass@host:port)
**/
func TestEventsNATS(t *testing.T) {
	address := os.Getenv("FRONTEND_TEST_NATS")
	if address == "" {
		t.Skip("FRONTEND_TEST_NATS not set")
	}
	conn, err := event.LoadTo(event.Params{Host: address})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	broker := NATSBroker(conn)
	if !broker.Ready() {
		t.Fatal("not connected")
	}

	auth, p := &fakeAuth{}, newPlatform(t)
	h := sessionTest(t, auth, p, func(s *Session) {
		s.Events = &Events{Broker: broker, Patterns: []string{"cstudio.cstudio.*.*"}}
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := signedIn(t, h)
	s, code := openStream(t, srv, c, "cstudio.cstudio.users.*")
	if code != 200 {
		t.Fatalf("open: %d", code)
	}
	s.next(2 * time.Second)
	if err := conn.Conn.Publish("cstudio.cstudio.users.u1", []byte(`{"action":"update"}`)); err != nil {
		t.Fatal(err)
	}
	if _, data := s.next(3 * time.Second); data != `{"sub":"cstudio.cstudio.users.*","subject":"cstudio.cstudio.users.u1","data":{"action":"update"}}` {
		t.Fatalf("nats: %q", data)
	}
}
