package frontend

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

/**
* upstream: A fake API that records what it receives
**/
type upstream struct {
	mu   sync.Mutex
	last *http.Request
	body string
	srv  *httptest.Server
}

func newUpstream(t *testing.T) *upstream {
	u := &upstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.last = r.Clone(r.Context())
		u.body = string(data)
		u.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/boom"):
			http.Error(w, "panic: secret stack trace", http.StatusInternalServerError)
		case strings.HasSuffix(r.URL.Path, "/missing"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"invoice not found"}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Set-Cookie", "upstream=1")
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *upstream) request() (*http.Request, string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.last, u.body
}

/**
* proxyTest: A server of /app/demo with the proxy to the fake API; change adjusts the proxy
* @param t *testing.T, u *upstream, change func(*Proxy)
* @return http.Handler
**/
func proxyTest(t *testing.T, u *upstream, change func(*Proxy)) http.Handler {
	t.Helper()
	prefix := envPrefix()
	t.Setenv(prefix+"_KEY", "service-key-123")
	p := &Proxy{
		Upstream: u.srv.URL + "/v1",
		KeyEnv:   prefix + "_KEY",
		Origins:  []string{"https://app.example.com"},
		Routes: []Route{
			{Method: "GET", Path: "/invoices/{id}", Group: "search"},
			{Method: "POST", Path: "/payments", Target: "/pay/create", Group: "payment"},
			{Method: "GET", Path: "/boom"},
			{Method: "GET", Path: "/missing"},
		},
		Headers: []Header{{Name: "AppName", Pattern: `^(portal|vista360)$`}},
		Limits: map[string]Limit{
			"search":  {Requests: 100, Window: time.Minute},
			"payment": {Requests: 100, Window: time.Minute},
		},
		PerSecond: 1000,
	}
	if change != nil {
		change(p)
	}
	_, h := newTest(t, Config{EnvPrefix: prefix, Proxy: p})
	return h
}

var browser = map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}

func TestProxyForwards(t *testing.T) {
	u := newUpstream(t)
	h := proxyTest(t, u, nil)

	header := map[string]string{"AppName": "portal", "Authorization": "Bearer stolen", "Cookie": "a=b", "X-Evil": "1", "Accept-Language": "es-CO"}
	rec := get(h, "GET", "/app/demo/api/invoices/F-0001?page=2&q=a%20b", header, "")
	if rec.Code != 200 || rec.Body.String() != `{"ok":true}` {
		t.Fatalf("GET: %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Fatal("Set-Cookie of the upstream reached the browser")
	}

	req, _ := u.request()
	if req.URL.Path != "/v1/invoices/F-0001" || req.URL.RawQuery != "page=2&q=a%20b" {
		t.Fatalf("upstream got %s ? %s", req.URL.Path, req.URL.RawQuery)
	}
	if req.Header.Get("Authorization") != "Bearer service-key-123" {
		t.Fatalf("key %q", req.Header.Get("Authorization"))
	}
	if req.Header.Get("AppName") != "portal" || req.Header.Get("Accept-Language") != "es-CO" {
		t.Fatalf("allowed headers lost: %v", req.Header)
	}
	if req.Header.Get("Cookie") != "" || req.Header.Get("X-Evil") != "" {
		t.Fatalf("headers not in the list forwarded: %v", req.Header)
	}

	rec = get(h, "POST", "/app/demo/api/payments", browser, `{"amount":10}`)
	req, body := u.request()
	if rec.Code != 200 || req.URL.Path != "/v1/pay/create" || body != `{"amount":10}` {
		t.Fatalf("POST: %d %s %q", rec.Code, req.URL.Path, body)
	}
}

func TestProxyRejects(t *testing.T) {
	u := newUpstream(t)
	h := proxyTest(t, u, func(p *Proxy) { p.BodyLimit = 32 })

	cases := []struct {
		name, method, target string
		header               map[string]string
		body                 string
		status               int
	}{
		{"route not in the list", "GET", "/app/demo/api/admin/users", nil, "", 404},
		{"method not in the list", "DELETE", "/app/demo/api/invoices/1", browser, "", 404},
		{"param with ..", "GET", "/app/demo/api/invoices/..%2Fadmin", nil, "", 404},
		{"write without Origin", "POST", "/app/demo/api/payments", map[string]string{"Content-Type": "application/json"}, "{}", 403},
		{"other origin", "POST", "/app/demo/api/payments", map[string]string{"Origin": "https://evil.example", "Content-Type": "application/json"}, "{}", 403},
		{"cross-site fetch", "GET", "/app/demo/api/invoices/1", map[string]string{"Sec-Fetch-Site": "cross-site"}, "", 403},
		{"header value not allowed", "GET", "/app/demo/api/invoices/1", map[string]string{"AppName": "pasarela"}, "", 400},
		{"content type not allowed", "POST", "/app/demo/api/payments", map[string]string{"Origin": "https://app.example.com", "Content-Type": "text/plain"}, "{}", 400},
		{"body too large", "POST", "/app/demo/api/payments", browser, strings.Repeat("x", 64), 413},
		{"query too large", "GET", "/app/demo/api/invoices/1?q=" + strings.Repeat("a", 5000), nil, "", 414},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := get(h, c.method, c.target, c.header, c.body)
			if rec.Code != c.status {
				t.Fatalf("status %d, want %d (%s)", rec.Code, c.status, rec.Body.String())
			}
		})
	}

	rec := get(h, "GET", "/app/demo/api/boom", nil, "")
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "stack") {
		t.Fatalf("upstream 500: %d %q", rec.Code, rec.Body.String())
	}
	rec = get(h, "GET", "/app/demo/api/missing", nil, "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "invoice not found") {
		t.Fatalf("upstream 404: %d %q", rec.Code, rec.Body.String())
	}

	u.srv.Close()
	rec = get(h, "GET", "/app/demo/api/invoices/1", nil, "")
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "127.0.0.1") {
		t.Fatalf("upstream down: %d %q", rec.Code, rec.Body.String())
	}
}

func TestProxyLimits(t *testing.T) {
	u := newUpstream(t)
	h := proxyTest(t, u, func(p *Proxy) {
		p.Limits["search"] = Limit{Requests: 2, Window: time.Minute}
	})

	ask := func(ip, xff string) int {
		req := httptest.NewRequest("GET", "/app/demo/api/invoices/1", nil)
		req.RemoteAddr = ip + ":5000"
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// Behind the gateway (a private peer) the IP is the last of X-Forwarded-For: the client's forged one does not count
	if ask("10.0.0.5", "1.1.1.1, 203.0.113.7") != 200 || ask("10.0.0.5", "9.9.9.9, 203.0.113.7") != 200 {
		t.Fatal("first two requests")
	}
	if code := ask("10.0.0.5", "8.8.8.8, 203.0.113.7"); code != http.StatusTooManyRequests {
		t.Fatalf("third request of the same IP: %d", code)
	}
	if code := ask("10.0.0.5", "203.0.113.8"); code != 200 {
		t.Fatalf("another IP: %d", code)
	}
	// The payments group has its own count
	if rec := get(h, "POST", "/app/demo/api/payments", browser, "{}"); rec.Code != 200 {
		t.Fatalf("other group: %d", rec.Code)
	}
}

func TestRemoteAddr(t *testing.T) {
	cases := []struct {
		peer, xff string
		hops      int
		want      string
	}{
		{"203.0.113.1:1", "1.2.3.4", 1, "203.0.113.1"},
		{"10.0.0.1:1", "1.2.3.4, 5.6.7.8", 1, "5.6.7.8"},
		{"10.0.0.1:1", "1.2.3.4, 5.6.7.8", 2, "1.2.3.4"},
		{"10.0.0.1:1", "5.6.7.8", 2, "10.0.0.1"},
		{"10.0.0.1:1", "5.6.7.8", 0, "10.0.0.1"},
		{"127.0.0.1:1", "not-an-ip", 1, "127.0.0.1"},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = c.peer
		req.Header.Set("X-Forwarded-For", c.xff)
		if got := remoteAddr(req, c.hops); got != c.want {
			t.Fatalf("%s %q hops %d: %s, want %s", c.peer, c.xff, c.hops, got, c.want)
		}
	}
}

func TestProxyCaptcha(t *testing.T) {
	verify := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		ok := r.Form.Get("secret") == "captcha-secret" && r.Form.Get("response") == "good"
		json.NewEncoder(w).Encode(map[string]any{"success": ok, "score": 0.9})
	}))
	defer verify.Close()

	u := newUpstream(t)
	secret := envPrefix() + "_RECAPTCHA"
	t.Setenv(secret, "captcha-secret")
	h := proxyTest(t, u, func(p *Proxy) {
		p.Routes[1].Captcha = true
		p.Captcha = Captcha{SecretEnv: secret, VerifyURL: verify.URL, MinScore: 0.5}
	})

	with := func(token string) int {
		header := map[string]string{"Origin": "https://app.example.com", "Content-Type": "application/json"}
		if token != "" {
			header["X-Captcha-Token"] = token
		}
		return get(h, "POST", "/app/demo/api/payments", header, "{}").Code
	}
	if code := with(""); code != http.StatusForbidden {
		t.Fatalf("without token: %d", code)
	}
	if code := with("bad"); code != http.StatusForbidden {
		t.Fatalf("bad token: %d", code)
	}
	if code := with("good"); code != 200 {
		t.Fatalf("good token: %d", code)
	}
	if req, _ := u.request(); req.Header.Get("X-Captcha-Token") != "" {
		t.Fatal("the captcha token reached the upstream")
	}
}

func TestProxyConfig(t *testing.T) {
	u := newUpstream(t)
	bad := map[string]func(*Proxy){
		"no key in the environment": func(p *Proxy) { p.KeyEnv = "FRONTEND_TEST_NO_SUCH_KEY" },
		"no origins":                func(p *Proxy) { p.Origins = nil },
		"no routes":                 func(p *Proxy) { p.Routes = nil },
		"bad upstream":              func(p *Proxy) { p.Upstream = "ftp://x" },
		"route with ..":             func(p *Proxy) { p.Routes = []Route{{Method: "GET", Path: "/a/../b"}} },
		"unknown method":            func(p *Proxy) { p.Routes = []Route{{Method: "TRACE", Path: "/a"}} },
		"target with other params":  func(p *Proxy) { p.Routes = []Route{{Method: "GET", Path: "/a/{id}", Target: "/b/{other}"}} },
		"group without limit":       func(p *Proxy) { p.Routes = []Route{{Method: "GET", Path: "/a", Group: "nope"}} },
		"repeated route":            func(p *Proxy) { p.Routes = []Route{{Method: "GET", Path: "/a"}, {Method: "GET", Path: "/a"}} },
		"header Authorization":      func(p *Proxy) { p.Headers = []Header{{Name: "Authorization", Pattern: ".*"}} },
		"captcha without secret": func(p *Proxy) {
			p.Routes[0].Captcha = true
			p.Captcha.SecretEnv = "FRONTEND_TEST_NO_SUCH_SECRET"
		},
	}
	for name, change := range bad {
		t.Run(name, func(t *testing.T) {
			prefix := envPrefix()
			t.Setenv(prefix+"_KEY", "k")
			p := &Proxy{Upstream: u.srv.URL, KeyEnv: prefix + "_KEY", Origins: []string{"https://app.example.com"}, Routes: []Route{{Method: "GET", Path: "/a"}}}
			change(p)
			if _, err := New(Config{Name: "demo-web", Path: "/app/demo", Dist: distOf(), NoGateway: true, EnvPrefix: prefix, Proxy: p}); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

/**
* TestProxyDenyEncoding: Deny holds however the path is encoded; a normal encoded id still passes
* @param t *testing.T
**/
func TestProxyDenyEncoding(t *testing.T) {
	get := func(path string) (int, *http.Request) {
		u := newUpstream(t)
		h := proxyTest(t, u, func(p *Proxy) {
			p.Routes = append(p.Routes, Route{Method: "GET", Path: "/svc/*"}, Route{Method: "GET", Path: "/{a}/{b}/{c}"})
			p.Deny = []string{"/{svc}/auth/*"}
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/app/demo/api"+path, nil))
		last, _ := u.request()
		return w.Code, last
	}

	for _, path := range []string{
		"/svc/auth/events", "/svc/%61uth/events", "/svc/%2561uth/events", "/svc/%252561uth/events", "/svc/auth%2Fevents",
		"/svc/auth%252Fevents", "/svc/x/%252e%252e/auth/events", "/svc//auth/events", "/%2573vc/auth/events", "/other/%2561uth/events",
	} {
		if code, last := get(path); last != nil || code == http.StatusOK {
			t.Errorf("%s: status %d, forwarded %v", path, code, last != nil)
		}
	}

	code, last := get("/svc/users/user%3Aadmin")
	if code != http.StatusOK || last == nil || last.URL.Path != "/v1/svc/users/user:admin" {
		t.Errorf("an encoded id: status %d", code)
	}
}
