package frontend

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/et"
)

const testOrigin = "https://app.example.com"

/**
* fakeAuth: An Authenticator that gives tokens of its own and records the calls
**/
type fakeAuth struct {
	mu        sync.Mutex
	issued    []string
	signouts  []string
	refreshes int
	expiresIn time.Duration // the access token expires this long after it is given (0: never)
}

/**
* give: A new token with a prefix, recorded
* @param prefix string
* @return string
**/
func (a *fakeAuth) give(prefix string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	token := prefix + "." + randomToken(24) + ".sig"
	a.issued = append(a.issued, token)
	return token
}

func (a *fakeAuth) Signin(ctx context.Context, in SigninInput) (Grant, error) {
	if in.Body.Str("password") != "secret-pass" {
		return Grant{}, NewAuthError(http.StatusBadRequest, "invalid credentials")
	}
	if in.Body.Str("username") == "down" {
		return Grant{}, io.ErrUnexpectedEOF
	}
	token := a.give("tmp")
	return Grant{Token: token, Pending: true, ExpiresAt: time.Now().Add(time.Minute),
		Public: et.Json{"user": et.Json{"id": "u1", "username": in.Body.Str("username"), "password": "hash"}, "token": token,
			"tenants": []any{et.Json{"profile_id": "p1", "access_token": token}}}}, nil
}

func (a *fakeAuth) Access(ctx context.Context, token string, in AccessInput) (Grant, error) {
	if !strings.HasPrefix(token, "tmp.") && !strings.HasPrefix(token, "acc.") {
		return Grant{}, NewAuthError(http.StatusUnauthorized, "unauthorized")
	}
	profile := in.Body.Str("profile_id")
	if profile != "p1" {
		return Grant{}, NewAuthError(http.StatusForbidden, "not a member")
	}
	expires := time.Time{}
	if a.expiresIn > 0 {
		expires = time.Now().Add(a.expiresIn)
	}
	return Grant{Token: a.give("acc"), Profile: profile, ExpiresAt: expires, Public: et.Json{"profile_id": profile, "tenant_id": "tenant:default"}}, nil
}

func (a *fakeAuth) Refresh(ctx context.Context, token string, in AccessInput) (Grant, error) {
	a.mu.Lock()
	a.refreshes++
	a.mu.Unlock()
	return Grant{Token: a.give("acc"), Profile: in.Profile, ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (a *fakeAuth) Signout(ctx context.Context, token string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.signouts = append(a.signouts, token)
	return nil
}

/**
* platform: A fake platform that records the Authorization it receives and answers by path
**/
type platform struct {
	mu   sync.Mutex
	auth []string
	srv  *httptest.Server
}

func newPlatform(t *testing.T) *platform {
	p := &platform{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		p.mu.Lock()
		p.auth = append(p.auth, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/echo"):
			w.Write([]byte(`{"ok":true,"result":{"padding":"` + strings.Repeat("x", 70000) + `","token":"` + token + `"}}`))
		case strings.HasSuffix(r.URL.Path, "/header"):
			w.Header().Set("ETag", `"`+token+`"`)
			w.Header().Set("Authorization", "Bearer "+token)
			w.Write([]byte(`{"ok":true}`))
		case strings.HasSuffix(r.URL.Path, "/revoked"):
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"ok":false,"result":{"message":"unauthorized"}}`))
		default:
			w.Write([]byte(`{"ok":true,"result":{"path":"` + r.URL.Path + `"}}`))
		}
	}))
	t.Cleanup(p.srv.Close)
	return p
}

/**
* last: The last Authorization the platform received
* @return string
**/
func (p *platform) last() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.auth) == 0 {
		return ""
	}
	return p.auth[len(p.auth)-1]
}

/**
* sessionTest: A server of /app/demo in Mode session with the fake Authenticator and the fake platform
* @param t *testing.T, auth *fakeAuth, p *platform, change func(*Session)
* @return http.Handler
**/
func sessionTest(t *testing.T, auth *fakeAuth, p *platform, change func(*Session)) http.Handler {
	t.Helper()
	prefix := envPrefix()
	t.Setenv(prefix+"_SESSION_SECRET", strings.Repeat("k", 40))
	s := &Session{
		Authenticator: auth,
		Store:         MemoryStore(),
		Origins:       []string{testOrigin},
		Proxy: &Proxy{
			Upstream: p.srv.URL + "/api",
			Routes:   []Route{{Method: "GET", Path: "/{svc}/version", Public: true}, {Method: "*", Path: "/{svc}/*"}},
			Deny:     []string{"/{svc}/auth/*"},
			Limits:   map[string]Limit{},
		},
	}
	if change != nil {
		change(s)
	}
	_, h := newTest(t, Config{EnvPrefix: prefix, Mode: ModeSession, Session: s})
	return h
}

/**
* client: A browser of the tests: it keeps the cookie and the CSRF token and records everything it received
**/
type client struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
	csrf   string
	seen   strings.Builder
}

/**
* do: A request with the cookie, the Origin of the app and, if set, the CSRF token; it keeps the cookie it gets
* @param method, path, body string, header map[string]string
* @return *httptest.ResponseRecorder
**/
func (c *client) do(method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("Content-Type", "application/json")
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	if c.csrf != "" {
		req.Header.Set(CSRFHeader, c.csrf)
	}
	for k, v := range header {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	for name, values := range rec.Header() {
		c.seen.WriteString(name + ": " + strings.Join(values, ",") + "\n")
	}
	c.seen.Write(rec.Body.Bytes())
	for _, ck := range rec.Result().Cookies() {
		if ck.MaxAge < 0 || ck.Value == "" {
			c.cookie = nil
		} else {
			c.cookie = ck
		}
	}
	var answer struct {
		Result struct {
			CSRF string `json:"csrf"`
		} `json:"result"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &answer) == nil && answer.Result.CSRF != "" {
		c.csrf = answer.Result.CSRF
	}
	return rec
}

/**
* noTokens: None of the tokens the Authenticator gave reached the browser
* @param t *testing.T, c *client, auth *fakeAuth
**/
func noTokens(t *testing.T, c *client, auth *fakeAuth) {
	t.Helper()
	auth.mu.Lock()
	defer auth.mu.Unlock()
	seen := c.seen.String()
	for _, token := range auth.issued {
		if strings.Contains(seen, token) {
			t.Fatalf("the browser received the token %s", token)
		}
	}
	if strings.Contains(strings.ToLower(seen), "authorization") {
		t.Fatalf("the browser received an Authorization header: %s", seen)
	}
}

func TestSessionFlow(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	c := &client{t: t, h: sessionTest(t, auth, p, nil)}

	if rec := c.do("GET", "/app/demo/auth/session", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"authenticated":false`) {
		t.Fatalf("session before signin: %d %s", rec.Code, rec.Body)
	}
	// A public route goes without a session nor a token; any other needs the session
	if rec := c.do("GET", "/app/demo/api/ilumina/version", "", nil); rec.Code != 200 || !strings.HasSuffix(p.last(), "GET /api/ilumina/version ") {
		t.Fatalf("public route: %d · %q", rec.Code, p.last())
	}
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
		t.Fatalf("without a session: %d", rec.Code)
	}
	if rec := c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"bad"}`, nil); rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid credentials") || c.cookie != nil {
		t.Fatalf("bad signin: %d %s", rec.Code, rec.Body)
	}
	if rec := c.do("POST", "/app/demo/auth/signin", `{"username":"down","password":"secret-pass"}`, nil); rec.Code != 502 || strings.Contains(rec.Body.String(), "EOF") {
		t.Fatalf("platform error: %d %s", rec.Code, rec.Body)
	}

	rec := c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"pending":true`) || !strings.Contains(rec.Body.String(), `"username":"ana"`) {
		t.Fatalf("signin: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "hash") || strings.Contains(rec.Body.String(), "access_token") {
		t.Fatalf("signin shows a secret: %s", rec.Body)
	}
	ck := c.cookie
	if ck == nil || ck.Name != "__Secure-sid" || !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/app/demo" {
		t.Fatalf("cookie: %+v", ck)
	}
	if c.csrf == "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("csrf %q, cache %q", c.csrf, rec.Header().Get("Cache-Control"))
	}

	// Pending: the proxy carries the temporary token (GET /profile)
	if rec := c.do("GET", "/app/demo/api/ilumina/profile", "", nil); rec.Code != 200 || !strings.Contains(p.last(), "GET /api/ilumina/profile Bearer tmp.") {
		t.Fatalf("profile: %d %s · %s", rec.Code, rec.Body, p.last())
	}

	// Access: without CSRF 403; with it a new session (the old cookie no longer works)
	pending, pendingCSRF := c.cookie, c.csrf
	c.csrf = ""
	if rec := c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil); rec.Code != 403 {
		t.Fatalf("access without csrf: %d", rec.Code)
	}
	c.csrf = pendingCSRF
	if rec := c.do("POST", "/app/demo/auth/access", `{"profile_id":"p9"}`, nil); rec.Code != 403 || !strings.Contains(rec.Body.String(), "not a member") {
		t.Fatalf("access to another profile: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"pending":false`) || !strings.Contains(rec.Body.String(), `"username":"ana"`) || !strings.Contains(rec.Body.String(), `"tenant_id":"tenant:default"`) {
		t.Fatalf("access: %d %s", rec.Code, rec.Body)
	}
	if c.cookie == nil || c.cookie.Value == pending.Value || c.csrf == pendingCSRF {
		t.Fatalf("the session id and the csrf must change on access")
	}
	old := &client{t: t, h: c.h, cookie: pending, csrf: pendingCSRF}
	if rec := old.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
		t.Fatalf("the cookie of before still works: %d", rec.Code)
	}

	// A read and a write through the proxy with the access token
	if rec := c.do("GET", "/app/demo/api/ilumina/users/u1?x=1", "", nil); rec.Code != 200 || !strings.Contains(p.last(), "GET /api/ilumina/users/u1 Bearer acc.") {
		t.Fatalf("read: %d · %s", rec.Code, p.last())
	}
	csrf := c.csrf
	c.csrf = ""
	if rec := c.do("POST", "/app/demo/api/ilumina/users/query", `{}`, nil); rec.Code != 403 {
		t.Fatalf("write without csrf: %d", rec.Code)
	}
	c.csrf = csrf
	if rec := c.do("POST", "/app/demo/api/ilumina/users/query", `{}`, nil); rec.Code != 200 || !strings.Contains(p.last(), "POST /api/ilumina/users/query Bearer acc.") {
		t.Fatalf("write: %d · %s", rec.Code, p.last())
	}
	// The browser cannot bring its own Authorization: the one of the session wins
	if rec := c.do("GET", "/app/demo/api/ilumina/me", "", map[string]string{"Authorization": "Bearer forged"}); rec.Code != 200 || strings.Contains(p.last(), "forged") {
		t.Fatalf("forged authorization: %s", p.last())
	}
	// The platform's own auth routes are not reachable through the proxy
	if rec := c.do("POST", "/app/demo/api/ilumina/auth/access", `{"profile_id":"p1"}`, nil); rec.Code != 404 {
		t.Fatalf("auth through the proxy: %d", rec.Code)
	}
	if rec := c.do("GET", "/app/demo/api/ilumina/auth/events", "", nil); rec.Code != 404 {
		t.Fatalf("events through the proxy: %d", rec.Code)
	}

	// Signout: the platform invalidates the token, the cookie goes and the proxy answers 401
	accessToken := strings.TrimPrefix(strings.SplitN(p.last(), " ", 3)[2], "Bearer ")
	if rec := c.do("POST", "/app/demo/auth/signout", "", nil); rec.Code != 200 || c.cookie != nil {
		t.Fatalf("signout: %d %v", rec.Code, c.cookie)
	}
	if len(auth.signouts) != 1 || auth.signouts[0] != accessToken {
		t.Fatalf("signout in the platform: %v", auth.signouts)
	}
	c.cookie = old.cookie
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
		t.Fatalf("after signout: %d", rec.Code)
	}

	noTokens(t, c, auth)
	noTokens(t, old, auth)
}

func TestSessionOrigin(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	h := sessionTest(t, auth, p, nil)
	c := &client{t: t, h: h}
	signin := `{"username":"ana","password":"secret-pass"}`

	for name, header := range map[string]map[string]string{
		"another origin": {"Origin": "https://evil.example.com"},
		"no origin":      {"Origin": ""},
		"cross-site":     {"Sec-Fetch-Site": "cross-site"},
	} {
		if rec := c.do("POST", "/app/demo/auth/signin", signin, header); rec.Code != 403 || c.cookie != nil {
			t.Fatalf("signin %s: %d", name, rec.Code)
		}
	}
	if rec := c.do("POST", "/app/demo/auth/signin", signin, map[string]string{"Content-Type": "text/plain"}); rec.Code != 400 {
		t.Fatalf("signin as a form: %d", rec.Code)
	}

	c.do("POST", "/app/demo/auth/signin", signin, nil)
	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)
	if rec := c.do("POST", "/app/demo/api/ilumina/users/query", `{}`, map[string]string{"Origin": "https://evil.example.com"}); rec.Code != 403 {
		t.Fatalf("write from another origin: %d", rec.Code)
	}
	if rec := c.do("DELETE", "/app/demo/api/ilumina/users/u1", "", map[string]string{"Origin": ""}); rec.Code != 403 {
		t.Fatalf("write without origin: %d", rec.Code)
	}
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", map[string]string{"Origin": ""}); rec.Code != 200 {
		t.Fatalf("read without origin (same-origin GET): %d", rec.Code)
	}
	if rec := c.do("POST", "/app/demo/auth/signout", "", map[string]string{"Origin": "https://evil.example.com"}); rec.Code != 403 || c.cookie == nil {
		t.Fatalf("signout from another origin: %d", rec.Code)
	}
}

func TestSessionExpiry(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	signin := `{"username":"ana","password":"secret-pass"}`

	// Pending: without choosing a profile it ends after PendingTTL
	h := sessionTest(t, auth, p, func(s *Session) { s.PendingTTL = 150 * time.Millisecond })
	c := &client{t: t, h: h}
	c.do("POST", "/app/demo/auth/signin", signin, nil)
	time.Sleep(250 * time.Millisecond)
	if rec := c.do("GET", "/app/demo/auth/session", "", nil); !strings.Contains(rec.Body.String(), `"authenticated":false`) {
		t.Fatalf("pending session after its TTL: %s", rec.Body)
	}

	// Idle: renewed while used, it ends when unused
	h = sessionTest(t, auth, p, func(s *Session) { s.Idle = 400 * time.Millisecond; s.MaxAge = time.Hour })
	c = &client{t: t, h: h}
	c.do("POST", "/app/demo/auth/signin", signin, nil)
	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)
	for i := 0; i < 4; i++ {
		time.Sleep(200 * time.Millisecond)
		if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 200 {
			t.Fatalf("sliding renewal %d: %d", i, rec.Code)
		}
	}
	time.Sleep(600 * time.Millisecond)
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
		t.Fatalf("idle session: %d", rec.Code)
	}

	// MaxAge: it ends even while used
	h = sessionTest(t, auth, p, func(s *Session) { s.Idle = 300 * time.Millisecond; s.MaxAge = 500 * time.Millisecond })
	c = &client{t: t, h: h}
	c.do("POST", "/app/demo/auth/signin", signin, nil)
	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)
	for i := 0; i < 2; i++ {
		time.Sleep(200 * time.Millisecond)
		c.do("GET", "/app/demo/api/ilumina/users", "", nil)
	}
	time.Sleep(200 * time.Millisecond)
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
		t.Fatalf("session past MaxAge: %d", rec.Code)
	}
}

func TestSessionRefresh(t *testing.T) {
	auth, p := &fakeAuth{expiresIn: time.Minute}, newPlatform(t)
	c := &client{t: t, h: sessionTest(t, auth, p, nil)}
	c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil)
	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)
	first := auth.issued[len(auth.issued)-1]
	c.do("GET", "/app/demo/api/ilumina/users", "", nil)
	if auth.refreshes != 1 || strings.Contains(p.last(), first) || !strings.Contains(p.last(), "Bearer acc.") {
		t.Fatalf("refresh: %d · %s", auth.refreshes, p.last())
	}
	c.do("GET", "/app/demo/api/ilumina/users", "", nil)
	if auth.refreshes != 1 {
		t.Fatalf("a renewed token is renewed again: %d", auth.refreshes)
	}
	noTokens(t, c, auth)
}

func TestSessionUpstream401(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	c := &client{t: t, h: sessionTest(t, auth, p, nil)}
	c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil)
	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)
	saved := c.cookie
	if rec := c.do("GET", "/app/demo/api/ilumina/revoked", "", nil); rec.Code != 401 || c.cookie != saved {
		t.Fatalf("revoked: %d %v", rec.Code, c.cookie)
	}
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
		t.Fatalf("the session survived a 401 of the platform: %d", rec.Code)
	}
}

// TestSessionStaleRequest: a request sent before an access and answered after it never touches the new cookie
func TestSessionStaleRequest(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	c := &client{t: t, h: sessionTest(t, auth, p, func(s *Session) { s.Idle = 200 * time.Millisecond; s.MaxAge = time.Hour })}
	c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil)
	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)
	stale := c.cookie

	// The renewal of the store does not rewrite the cookie
	time.Sleep(100 * time.Millisecond)
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 200 || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("renewal: %d %v", rec.Code, rec.Result().Cookies())
	}

	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)
	fresh := c.cookie
	if fresh.Value == stale.Value || fresh.MaxAge < 3500 {
		t.Fatalf("cookie of the access: %+v", fresh)
	}
	for _, path := range []string{"/app/demo/auth/session", "/app/demo/api/ilumina/users"} {
		c.cookie = stale
		if rec := c.do("GET", path, "", nil); len(rec.Result().Cookies()) != 0 {
			t.Fatalf("%s wrote the cookie: %v", path, rec.Result().Cookies())
		}
	}
	c.cookie = fresh
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 200 {
		t.Fatalf("the new session: %d", rec.Code)
	}
	if c.do("POST", "/app/demo/auth/signout", "", nil); c.cookie != nil {
		t.Fatalf("signout keeps the cookie")
	}
}

func TestSessionNoTokenInAnswers(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	h := sessionTest(t, auth, p, nil)
	c := &client{t: t, h: h}
	c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil)
	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)

	// A header with the token is dropped
	if rec := c.do("GET", "/app/demo/api/ilumina/header", "", nil); rec.Code != 200 || rec.Header().Get("ETag") != "" {
		t.Fatalf("header: %d %v", rec.Code, rec.Header())
	}

	// A body with the token is cut before the token goes out (a real server: the handler aborts)
	srv := httptest.NewServer(h)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/app/demo/api/ilumina/echo", nil)
	req.Header.Set("Origin", testOrigin)
	req.AddCookie(c.cookie)
	res, err := http.DefaultClient.Do(req)
	if err == nil {
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		c.seen.Write(data)
		if strings.Contains(string(data), `"token"`) && strings.Contains(string(data), "acc.") {
			t.Fatalf("the body reached the browser with the token")
		}
	}
	noTokens(t, c, auth)
}

func TestSessionCookie(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	prefix := envPrefix()
	t.Setenv(prefix+"_SESSION_SECRET", strings.Repeat("a", 40))
	store := MemoryStore()
	build := func() http.Handler {
		_, h := newTest(t, Config{EnvPrefix: prefix, Mode: ModeSession, Session: &Session{Authenticator: auth, Store: store, Origins: []string{testOrigin},
			Proxy: &Proxy{Upstream: p.srv.URL, Routes: []Route{{Method: "*", Path: "/{svc}/*"}}}}})
		return h
	}
	c := &client{t: t, h: build()}
	c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil)
	c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil)

	// A changed signature or id is not a session
	good := c.cookie.Value
	id, sig, _ := strings.Cut(good, ".")
	for _, value := range []string{id + ".x" + sig[1:], "A" + id[1:] + "." + sig, id, ""} {
		c.cookie.Value = value
		if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
			t.Fatalf("tampered cookie %q: %d", value, rec.Code)
		}
		c.cookie = &http.Cookie{Name: "__Secure-sid"}
	}

	// A rotation: the new secret signs, the previous one still reads
	t.Setenv(prefix+"_SESSION_SECRET_PREVIOUS", strings.Repeat("a", 40))
	t.Setenv(prefix+"_SESSION_SECRET", strings.Repeat("b", 40))
	c.h = build()
	c.cookie.Value = good
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 200 {
		t.Fatalf("previous secret: %d", rec.Code)
	}
	os.Unsetenv(prefix + "_SESSION_SECRET_PREVIOUS")
	c.h = build()
	c.cookie.Value = good
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
		t.Fatalf("a retired secret still reads: %d", rec.Code)
	}

	// The store holds the session encrypted: no token in it
	ms := store.(*memoryStore)
	ms.mu.Lock()
	for key, item := range ms.items {
		for _, token := range auth.issued {
			if strings.Contains(item.value, token) || strings.Contains(key, id) {
				t.Fatalf("the store shows the token or the id")
			}
		}
	}
	ms.mu.Unlock()
}

func TestSigninLimits(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	h := sessionTest(t, auth, p, func(s *Session) {
		s.SigninLimit = Limit{Requests: 3, Window: time.Minute}
		s.AccountLimit = Limit{Requests: 2, Window: time.Minute}
	})
	c := &client{t: t, h: h}
	codes := []int{}
	for i := 0; i < 3; i++ {
		codes = append(codes, c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"bad"}`, nil).Code)
	}
	if codes[0] != 400 || codes[1] != 400 || codes[2] != 429 {
		t.Fatalf("account limit: %v", codes)
	}
	if rec := c.do("POST", "/app/demo/auth/signin", `{"username":"luis","password":"bad"}`, nil); rec.Code != 429 {
		t.Fatalf("ip limit: %d", rec.Code)
	}
	other := &client{t: t, h: h}
	req := httptest.NewRequest("POST", "/app/demo/auth/signin", strings.NewReader(`{"username":"luis","password":"secret-pass"}`))
	req.RemoteAddr = "203.0.113.9:4000"
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	other.h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("another ip: %d", rec.Code)
	}
}

func TestSessionConfig(t *testing.T) {
	auth, p := &fakeAuth{}, newPlatform(t)
	base := func() *Session {
		return &Session{Authenticator: auth, Store: MemoryStore(), Origins: []string{testOrigin}}
	}
	try := func(cfg Config, secret string) error {
		cfg.Name, cfg.Path, cfg.Dist, cfg.NoGateway = "demo-web", "/app/demo", distOf(), true
		if cfg.EnvPrefix == "" {
			cfg.EnvPrefix = envPrefix()
		}
		if secret != "" {
			t.Setenv(cfg.EnvPrefix+"_SESSION_SECRET", secret)
		}
		_, err := New(cfg)
		return err
	}

	long := strings.Repeat("s", 40)
	cases := map[string]struct {
		cfg    Config
		secret string
	}{
		"session without Session":   {Config{Mode: ModeSession}, long},
		"unknown mode":              {Config{Mode: "cookie", Session: base()}, long},
		"without secret":            {Config{Mode: ModeSession, Session: base()}, ""},
		"short secret":              {Config{Mode: ModeSession, Session: base()}, "short"},
		"without Authenticator":     {Config{Mode: ModeSession, Session: &Session{Origins: []string{testOrigin}}}, long},
		"without origins":           {Config{Mode: ModeSession, Session: &Session{Authenticator: auth}}, long},
		"invalid cookie":            {Config{Mode: ModeSession, Session: &Session{Authenticator: auth, Origins: []string{testOrigin}, Cookie: "__Host-x"}}, long},
		"proxy without upstream":    {Config{Mode: ModeSession, Session: &Session{Authenticator: auth, Origins: []string{testOrigin}, Proxy: &Proxy{Routes: []Route{{Method: "GET", Path: "/a"}}}}}, long},
		"overlapping prefixes":      {Config{Mode: ModeSession, Session: &Session{Authenticator: auth, Origins: []string{testOrigin}, Prefix: "/api", Proxy: &Proxy{Upstream: p.srv.URL, Routes: []Route{{Method: "GET", Path: "/a"}}}}}, long},
		"wildcard not last":         {Config{Mode: ModeSession, Session: &Session{Authenticator: auth, Origins: []string{testOrigin}, Proxy: &Proxy{Upstream: p.srv.URL, Routes: []Route{{Method: "GET", Path: "/*/a"}}}}}, long},
		"wildcard only in the path": {Config{Mode: ModeSession, Session: &Session{Authenticator: auth, Origins: []string{testOrigin}, Proxy: &Proxy{Upstream: p.srv.URL, Routes: []Route{{Method: "GET", Path: "/a/*", Target: "/a"}}}}}, long},
	}
	for name, c := range cases {
		if err := try(c.cfg, c.secret); err == nil {
			t.Fatalf("%s: New must fail", name)
		}
	}

	// AUTH_MODE turns the session on; the default (token) leaves phase 1 as it was, without the session routes
	prefix := envPrefix()
	t.Setenv(prefix+"_AUTH_MODE", "session")
	if err := try(Config{EnvPrefix: prefix, Session: base()}, long); err != nil {
		t.Fatalf("AUTH_MODE session: %v", err)
	}
	srv, h := newTest(t, Config{Session: base()})
	if srv.Mode() != ModeToken {
		t.Fatalf("default mode: %s", srv.Mode())
	}
	rec := get(h, "POST", "/app/demo/auth/signin", map[string]string{"Origin": testOrigin, "Content-Type": "application/json"}, `{"username":"ana","password":"secret-pass"}`)
	if rec.Code != http.StatusMethodNotAllowed && rec.Code != 404 {
		t.Fatalf("token mode mounts the session: %d", rec.Code)
	}
	if rec := get(h, "GET", "/app/demo/auth/session", nil, ""); !strings.Contains(rec.Body.String(), "<div id=\"root\">") {
		t.Fatalf("token mode: /auth/session must be the SPA: %s", rec.Body)
	}
	if len(auth.issued) != 0 {
		t.Fatalf("token mode called the Authenticator")
	}
}

func TestProxyWildcard(t *testing.T) {
	u := newUpstream(t)
	h := proxyTest(t, u, func(p *Proxy) {
		p.Routes = append(p.Routes, Route{Method: "*", Path: "/files/{bucket}/*", Target: "/storage/{bucket}/*"})
		p.Deny = []string{"/files/{bucket}/private/*"}
	})
	header := map[string]string{"Origin": "https://app.example.com"}
	rec := get(h, "PUT", "/app/demo/api/files/b1/a/b-c.txt?v=2", header, "")
	if r, _ := u.request(); rec.Code != 200 || r.URL.Path != "/v1/storage/b1/a/b-c.txt" || r.URL.RawQuery != "v=2" {
		t.Fatalf("wildcard: %d %v", rec.Code, r)
	}
	for _, path := range []string{"/app/demo/api/files/b1/private/x", "/app/demo/api/files/b1/a%20b", "/app/demo/api/files/b1/a%3Cb"} {
		if rec := get(h, "GET", path, header, ""); rec.Code != 404 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
	}
	// A path with .. never reaches the upstream (the mux cleans it with a redirect)
	if rec := get(h, "GET", "/app/demo/api/files/b1/%2e%2e/x", header, ""); rec.Code == 200 {
		t.Fatalf("dot dot: %d", rec.Code)
	}
}

/**
* TestSessionRedis: The session store over Redis (et/cache) when FRONTEND_TEST_REDIS gives its host (REDIS_HOST is read
* by cache.Load); skipped otherwise
**/
func TestSessionRedis(t *testing.T) {
	host := os.Getenv("FRONTEND_TEST_REDIS")
	if host == "" {
		t.Skip("FRONTEND_TEST_REDIS not set")
	}
	t.Setenv("REDIS_HOST", host)
	t.Setenv("REDIS_PASSWORD", os.Getenv("FRONTEND_TEST_REDIS_PASSWORD"))
	if err := cache.Load(); err != nil {
		t.Fatalf("cache.Load: %v", err)
	}
	defer cache.Close()

	auth, p := &fakeAuth{}, newPlatform(t)
	c := &client{t: t, h: sessionTest(t, auth, p, func(s *Session) { s.Store = CacheStore(); s.Idle = time.Second; s.MaxAge = time.Hour })}
	c.do("POST", "/app/demo/auth/signin", `{"username":"ana","password":"secret-pass"}`, nil)
	if rec := c.do("POST", "/app/demo/auth/access", `{"profile_id":"p1"}`, nil); rec.Code != 200 {
		t.Fatalf("access over redis: %d %s", rec.Code, rec.Body)
	}
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 200 || !strings.Contains(p.last(), "Bearer acc.") {
		t.Fatalf("proxy over redis: %d", rec.Code)
	}
	if !CacheStore().Lock(context.Background(), "frontend:test", time.Second) || CacheStore().Lock(context.Background(), "frontend:test", time.Second) {
		t.Fatalf("lock over redis")
	}
	time.Sleep(1500 * time.Millisecond)
	if rec := c.do("GET", "/app/demo/api/ilumina/users", "", nil); rec.Code != 401 {
		t.Fatalf("redis TTL: %d", rec.Code)
	}
	noTokens(t, c, auth)
}
