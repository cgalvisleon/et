package frontend

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
)

var prefixes atomic.Int64

/**
* envPrefix: A prefix of its own for each test (envar keeps the first value it reads of a variable)
* @return string
**/
func envPrefix() string {
	return fmt.Sprintf("FTEST%d", prefixes.Add(1))
}

const page = `<!doctype html><html><head><script type="module" src="/app/demo/assets/index-AbCdEf12.js"></script></head><body><div id="root"></div></body></html>`

/**
* distOf: A build of /app/demo/: the page, a hashed script, a Module Federation manifest, a public file and a hidden one
* @return fstest.MapFS
**/
func distOf() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                {Data: []byte(page)},
		"assets/index-AbCdEf12.js":  {Data: []byte(strings.Repeat("console.log('demo');\n", 200))},
		"assets/style-Zz99Yy88.css": {Data: []byte("body{}")},
		"mf-manifest.json":          {Data: []byte(`{"name":"host"}`)},
		"favicon.svg":               {Data: []byte("<svg></svg>")},
		".gitkeep":                  {Data: []byte("")},
	}
}

/**
* newTest: A server of /app/demo without gateway
* @param t *testing.T, cfg Config
* @return *Server, http.Handler
**/
func newTest(t *testing.T, cfg Config) (*Server, http.Handler) {
	t.Helper()
	if cfg.Name == "" {
		cfg.Name = "demo-web"
	}
	if cfg.Path == "" {
		cfg.Path = "/app/demo"
	}
	if cfg.Dist == nil {
		cfg.Dist = distOf()
	}
	if cfg.EnvPrefix == "" {
		cfg.EnvPrefix = envPrefix()
	}
	cfg.NoGateway = true
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	return srv, srv.Handler()
}

/**
* get: A request to the handler
* @param h http.Handler, method, target string, header map[string]string, body string
* @return *httptest.ResponseRecorder
**/
func get(h http.Handler, method, target string, header map[string]string, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStatic(t *testing.T) {
	_, h := newTest(t, Config{})

	cases := []struct {
		name, target, accept string
		status               int
		cache, contains      string
	}{
		{"page", "/app/demo/", "", 200, CacheNoCache, `id="root"`},
		{"page without slash", "/app/demo", "", 200, CacheNoCache, `id="root"`},
		{"route of the SPA", "/app/demo/desk/users", "text/html", 200, CacheNoCache, `id="root"`},
		{"hashed script", "/app/demo/assets/index-AbCdEf12.js", "", 200, CacheImmutable, "console.log"},
		{"entry", "/app/demo/mf-manifest.json", "", 200, CacheNoCache, `"host"`},
		{"public file", "/app/demo/favicon.svg", "", 200, CacheNoCache, "<svg>"},
		{"missing script is not the page", "/app/demo/assets/missing-AbCdEf12.js", "", 404, "no-store", "not found"},
		{"hidden file", "/app/demo/.gitkeep", "", 404, "no-store", "not found"},
		{"dot dot is cleaned by the mux", "/app/demo/../x/index.html", "", 301, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := get(h, "GET", c.target, map[string]string{"Accept": c.accept}, "")
			// el ServeMux redirige la ruta limpia con 301 hasta Go 1.25 y con 307 desde Go 1.26
			redirect := c.status == http.StatusMovedPermanently && rec.Code == http.StatusTemporaryRedirect
			if rec.Code != c.status && !redirect {
				t.Fatalf("status %d, want %d", rec.Code, c.status)
			}
			if got := rec.Header().Get("Cache-Control"); got != c.cache {
				t.Fatalf("Cache-Control %q, want %q", got, c.cache)
			}
			if !strings.Contains(rec.Body.String(), c.contains) {
				t.Fatalf("body %q without %q", rec.Body.String(), c.contains)
			}
		})
	}

	if rec := get(h, "GET", "/", nil, ""); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/app/demo/" {
		t.Fatalf("root: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := get(h, "POST", "/app/demo/", nil, "x"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rec.Code)
	}
	if rec := get(h, "GET", "/other/", nil, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("outside the path: %d", rec.Code)
	}
}

func TestStaticValidators(t *testing.T) {
	_, h := newTest(t, Config{})

	rec := get(h, "GET", "/app/demo/index.html", nil, "")
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	if rec := get(h, "GET", "/app/demo/index.html", map[string]string{"If-None-Match": etag}, ""); rec.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match: %d", rec.Code)
	}

	rec = get(h, "GET", "/app/demo/assets/index-AbCdEf12.js", map[string]string{"Accept-Encoding": "br, gzip;q=0.8"}, "")
	if rec.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("gzip: %v", rec.Header())
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(zr)
	if !strings.HasPrefix(string(data), "console.log") {
		t.Fatalf("gzip body %q", data[:20])
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("Content-Type %q", ct)
	}

	rec = get(h, "GET", "/app/demo/assets/index-AbCdEf12.js", map[string]string{"Accept-Encoding": "gzip;q=0"}, "")
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatal("gzip with q=0")
	}
}

func TestSecurityHeaders(t *testing.T) {
	_, h := newTest(t, Config{Security: Security{CSPExtra: map[string][]string{"connect-src": {"wss://nats.example.com"}}}})

	rec := get(h, "GET", "/app/demo/", map[string]string{"Origin": "https://evil.example"}, "")
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self';", "connect-src 'self' wss://nats.example.com", "frame-ancestors 'self'", "object-src 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP %q without %q", csp, want)
		}
	}
	for name, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "SAMEORIGIN",
		"Referrer-Policy":        DefaultReferrerPolicy,
		"Permissions-Policy":     DefaultPermissionsPolicy,
	} {
		if got := rec.Header().Get(name); got != want {
			t.Fatalf("%s %q, want %q", name, got, want)
		}
	}
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("HSTS over http")
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS header")
	}

	rec = get(h, "GET", "/app/demo/", map[string]string{"X-Forwarded-Proto": "https"}, "")
	if !strings.HasPrefix(rec.Header().Get("Strict-Transport-Security"), "max-age=31536000") {
		t.Fatalf("HSTS %q", rec.Header().Get("Strict-Transport-Security"))
	}

	if rec := get(h, "OPTIONS", "/app/demo/", map[string]string{"Origin": "https://evil.example", "Access-Control-Request-Method": "GET"}, ""); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("preflight answered with CORS")
	}
}

func TestSecurityEnv(t *testing.T) {
	prefix := envPrefix()
	t.Setenv(prefix+"_CSP_EXTRA", "img-src https://tiles.example.com; connect-src ws://localhost:9222")
	t.Setenv(prefix+"_HSTS_MAX_AGE", "-1")
	_, h := newTest(t, Config{EnvPrefix: prefix, Security: Security{FrameAncestors: []string{"'none'"}}})

	rec := get(h, "GET", "/app/demo/", map[string]string{"X-Forwarded-Proto": "https"}, "")
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "img-src 'self' data: blob: https://tiles.example.com") || !strings.Contains(csp, "connect-src 'self' ws://localhost:9222") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("CSP %q", csp)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("Strict-Transport-Security") != "" {
		t.Fatalf("headers %v", rec.Header())
	}

	bad := envPrefix()
	t.Setenv(bad+"_CSP_EXTRA", "script-src 'self' https://x;evil")
	if _, err := New(Config{Name: "x", Path: "/app/demo", Dist: distOf(), NoGateway: true, EnvPrefix: bad}); err == nil {
		t.Fatal("invalid CSP_EXTRA accepted")
	}
}

func TestConfig(t *testing.T) {
	base := func() Config {
		return Config{Name: "demo-web", Path: "/app/demo", Dist: distOf(), NoGateway: true, EnvPrefix: envPrefix()}
	}

	bad := map[string]func(*Config){
		"no name":          func(c *Config) { c.Name = "" },
		"no dist":          func(c *Config) { c.Dist = nil },
		"no index":         func(c *Config) { c.Dist = fstest.MapFS{"a.js": {Data: []byte("x")}} },
		"path with ..":     func(c *Config) { c.Path = "/app/../x" },
		"path with space":  func(c *Config) { c.Path = "/app/a b" },
		"build of another": func(c *Config) { c.Path = "/app/other" },
		"bad host":         func(c *Config) { c.Host = "localhost:80/x" },
		"proxy without upstream": func(c *Config) {
			c.Proxy = &Proxy{Routes: []Route{{Method: "GET", Path: "/a"}}, NoKey: true, Origins: []string{"https://app.example.com"}}
		},
	}
	for name, change := range bad {
		t.Run(name, func(t *testing.T) {
			cfg := base()
			change(&cfg)
			if _, err := New(cfg); err == nil {
				t.Fatal("accepted")
			}
		})
	}

	prefix := envPrefix()
	t.Setenv(prefix+"_PORT", "3999")
	t.Setenv(prefix+"_HOST", "http://demo-web/")
	cfg := base()
	cfg.EnvPrefix = prefix
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := srv.Origin(); got != "http://demo-web:3999/app/demo" {
		t.Fatalf("origin %q", got)
	}

	root := base()
	root.Path = "/"
	root.Dist = fstest.MapFS{"index.html": {Data: []byte(`<script src="/assets/a-12345678.js"></script>`)}, "assets/a-12345678.js": {Data: []byte("x")}}
	srv, err = New(root)
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(srv.Handler(), "GET", "/assets/a-12345678.js", nil, ""); rec.Code != 200 {
		t.Fatalf("root app: %d", rec.Code)
	}
}

func TestHealth(t *testing.T) {
	srv, h := newTest(t, Config{})
	if rec := get(h, "GET", "/healthz", nil, ""); rec.Code != 200 {
		t.Fatalf("healthz %d", rec.Code)
	}
	if rec := get(h, "GET", "/readyz", nil, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz before Listen %d", rec.Code)
	}

	srv.ready.Store(true)
	if rec := get(h, "GET", "/readyz", nil, ""); rec.Code != 200 {
		t.Fatalf("readyz %d", rec.Code)
	}
	srv.Close()
	if rec := get(h, "GET", "/readyz", nil, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz after Close %d", rec.Code)
	}
}

func TestHandle(t *testing.T) {
	srv, err := New(Config{Name: "demo-web", Path: "/app/demo", Dist: distOf(), NoGateway: true, EnvPrefix: envPrefix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Handle("POST", "/session/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("session " + r.PathValue("id")))
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Handle("TRACE", "/x", func(w http.ResponseWriter, r *http.Request) {}); err == nil {
		t.Fatal("TRACE accepted")
	}

	rec := get(srv.Handler(), "POST", "/app/demo/session/abc", nil, "")
	if rec.Code != 200 || rec.Body.String() != "session abc" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("handle: %d %q", rec.Code, rec.Body.String())
	}
}

func TestListenAndClose(t *testing.T) {
	srv, err := New(Config{Name: "demo-web", Path: "/app/demo", Port: 39871, Dist: distOf(), NoGateway: true, EnvPrefix: envPrefix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Skipf("port 39871 not free: %v", err)
	}
	res, err := http.Get("http://localhost:39871/readyz")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("readyz: %v %v", err, res)
	}
	res.Body.Close()
	srv.Close()
	if _, err := http.Get("http://localhost:39871/readyz"); err == nil {
		t.Fatal("still listening after Close")
	}
}
