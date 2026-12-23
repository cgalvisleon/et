package frontend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/logs"
)

/**
* Proxy: The restricted BFF: the app calls <Path><Prefix><route> and the server calls <Upstream><target> with the key
* of the service, which never reaches the browser. Only the routes of the list, the allowed headers with valid values,
* a capped body and query, from the allowed origins, within the limits per IP
**/
type Proxy struct {
	Prefix      string           // under the base path (/api)
	Upstream    string           // the API, http(s)://host[/path] (API_URL overrides it)
	UpstreamEnv string           // the variable of the upstream (API_URL)
	KeyEnv      string           // the environment variable of the service key (API_KEY); only from the environment
	KeyHeader   string           // where the key goes (Authorization)
	KeyScheme   string           // its scheme with Authorization (Bearer)
	NoKey       bool             // the upstream takes no key
	Routes      []Route          // the list of method + route (required)
	Headers     []Header         // the request headers forwarded besides Content-Type, Accept and Accept-Language
	Origins     []string         // the origins the browser may call from (ORIGINS, comma separated; required)
	BodyLimit   int64            // bytes of the body (1 MiB)
	QueryLimit  int              // bytes of the query string (4 KiB)
	Timeout     time.Duration    // of the call to the upstream (15 s)
	PerSecond   int              // requests per second of an IP (10; API_LIMIT_RATE_PER_SECOND)
	Limits      map[string]Limit // per group of routes and IP; "" is the default group (300 every 15 minutes)
	TrustedHops int              // proxies of ours that append to X-Forwarded-For (1; TRUSTED_PROXY_HOPS, 0 never reads it)
	Limiter     Limiter          // MemoryLimiter by default; CacheLimiter for several replicas
	Captcha     Captcha          // the verification of the routes with Captcha
}

/**
* Route: A route of the proxy: Path under the prefix with {param} segments, Target the path on the upstream (empty =
* Path), Group the limit it counts against, Captcha a reCAPTCHA token verified on the server first
**/
type Route struct {
	Method  string
	Path    string
	Target  string
	Group   string
	Captcha bool
}

/**
* Header: A request header the proxy forwards, with the pattern its value must match
**/
type Header struct {
	Name    string
	Pattern string
}

/**
* Captcha: reCAPTCHA verified on the server: the token comes in Header and is checked at VerifyURL with the secret of
* SecretEnv; MinScore (v3) above 0 is also checked
**/
type Captcha struct {
	SecretEnv string  // RECAPTCHA_SECRET
	Header    string  // X-Captcha-Token
	VerifyURL string  // https://www.google.com/recaptcha/api/siteverify
	MinScore  float64 // 0 does not check the score
}

// defaultHeaders: the request headers always allowed, with their values
var defaultHeaders = []Header{
	{Name: "Content-Type", Pattern: `(?i)^application/json(;\s*charset=utf-8)?$`},
	{Name: "Accept", Pattern: `^[A-Za-z0-9*/.+, ;=-]{1,256}$`},
	{Name: "Accept-Language", Pattern: `^[A-Za-z0-9*, ;=.-]{1,128}$`},
}

var (
	segmentRx  = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
	paramRx    = regexp.MustCompile(`^\{[A-Za-z][A-Za-z0-9_]*\}$`)
	paramValRx = regexp.MustCompile(`^[A-Za-z0-9._~:@-]{1,128}$`)
	headerRx   = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	forbidden  = map[string]bool{"Authorization": true, "Cookie": true, "Host": true, "Content-Length": true,
		"Transfer-Encoding": true, "Connection": true, "X-Forwarded-For": true, "Proxy-Authorization": true}
	// responseHeaders: the upstream headers that reach the browser (never Set-Cookie)
	responseHeaders = []string{"Content-Type", "Cache-Control", "ETag", "Last-Modified", "Content-Disposition", "Content-Language"}
)

const DefaultVerifyURL = "https://www.google.com/recaptcha/api/siteverify"

/**
* proxyRoute: A route of the list ready to match
**/
type proxyRoute struct {
	Route
	segments []string
	pattern  *regexp.Regexp
}

/**
* compiledProxy: The proxy validated: its routes by method, its headers, its key and its client
**/
type compiledProxy struct {
	Proxy
	routes  map[string][]*proxyRoute
	headers map[string]*regexp.Regexp
	key     string
	secret  string
	client  *http.Client
}

/**
* proxyOf: The proxy with the environment and its defaults, validated: without upstream, key, origins or routes, or
* with a captcha route and no secret, it is an error (the server does not start)
* @param p Proxy, env func(string) string
* @return Proxy, error
**/
func proxyOf(p Proxy, env func(string) string) (Proxy, error) {
	prefix, err := normalizePath(p.Prefix)
	if err != nil {
		return p, err
	}
	if prefix == "" {
		prefix = "/api"
	}
	p.Prefix = prefix

	if p.UpstreamEnv == "" {
		p.UpstreamEnv = env("API_URL")
	}
	p.Upstream = strings.TrimRight(envar.GetStr(p.UpstreamEnv, p.Upstream), "/")
	if p.Upstream == "" {
		return p, fmt.Errorf(MSG_UPSTREAM_REQUIRED, p.UpstreamEnv)
	}
	if u, err := url.Parse(p.Upstream); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.User != nil {
		return p, fmt.Errorf(MSG_UPSTREAM_INVALID, p.Upstream)
	}

	if p.KeyEnv == "" {
		p.KeyEnv = "API_KEY"
	}
	if p.KeyHeader == "" {
		p.KeyHeader = "Authorization"
	}
	if p.KeyScheme == "" && strings.EqualFold(p.KeyHeader, "Authorization") {
		p.KeyScheme = "Bearer"
	}
	if !p.NoKey && os.Getenv(p.KeyEnv) == "" {
		return p, fmt.Errorf(MSG_KEY_REQUIRED, p.KeyEnv)
	}

	if origins := listOf(envar.GetStr(env("ORIGINS"), "")); len(origins) > 0 {
		p.Origins = origins
	}
	if len(p.Origins) == 0 {
		return p, fmt.Errorf(MSG_ORIGINS_REQUIRED, env("ORIGINS"))
	}
	for i, origin := range p.Origins {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return p, fmt.Errorf(MSG_ORIGIN_INVALID, origin)
		}
		p.Origins[i] = u.Scheme + "://" + u.Host
	}

	if len(p.Routes) == 0 {
		return p, fmt.Errorf("%s", MSG_ROUTES_REQUIRED)
	}
	if p.BodyLimit <= 0 {
		p.BodyLimit = 1 << 20
	}
	if p.QueryLimit <= 0 {
		p.QueryLimit = 4 << 10
	}
	if p.Timeout <= 0 {
		p.Timeout = 15 * time.Second
	}
	if p.PerSecond <= 0 {
		p.PerSecond = 10
	}
	p.PerSecond = envar.GetInt(env("API_LIMIT_RATE_PER_SECOND"), p.PerSecond)

	limits := map[string]Limit{"": {Requests: 300, Window: 15 * time.Minute}}
	for group, limit := range p.Limits {
		if limit.Requests <= 0 || limit.Window <= 0 {
			return p, fmt.Errorf(MSG_LIMIT_INVALID, group)
		}
		limits[group] = limit
	}
	p.Limits = limits

	hops := p.TrustedHops
	if hops <= 0 {
		hops = 1
	}
	p.TrustedHops = envar.GetInt(env("TRUSTED_PROXY_HOPS"), hops)
	if p.Limiter == nil {
		p.Limiter = MemoryLimiter()
	}

	if p.Captcha.SecretEnv == "" {
		p.Captcha.SecretEnv = "RECAPTCHA_SECRET"
	}
	if p.Captcha.Header == "" {
		p.Captcha.Header = "X-Captcha-Token"
	}
	if p.Captcha.VerifyURL == "" {
		p.Captcha.VerifyURL = DefaultVerifyURL
	}

	return p, nil
}

/**
* compileProxy: The routes, headers and secrets of a resolved proxy, ready to serve
* @param p Proxy
* @return *compiledProxy, error
**/
func compileProxy(p Proxy) (*compiledProxy, error) {
	result := &compiledProxy{
		Proxy:   p,
		routes:  map[string][]*proxyRoute{},
		headers: map[string]*regexp.Regexp{},
		client: &http.Client{
			Timeout: p.Timeout,
			Transport: &http.Transport{
				Proxy:                 nil,
				DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				TLSHandshakeTimeout:   5 * time.Second,
				ResponseHeaderTimeout: p.Timeout,
				IdleConnTimeout:       90 * time.Second,
				MaxIdleConnsPerHost:   32,
			},
			// The upstream answers; a redirect is not followed (it would carry the key to another place)
			CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse },
		},
	}

	for _, h := range append(append([]Header{}, defaultHeaders...), p.Headers...) {
		name := http.CanonicalHeaderKey(strings.TrimSpace(h.Name))
		if !headerRx.MatchString(name) || forbidden[name] || strings.EqualFold(name, p.KeyHeader) || strings.EqualFold(name, p.Captcha.Header) {
			return nil, fmt.Errorf(MSG_HEADER_INVALID, h.Name)
		}
		rx, err := regexp.Compile(h.Pattern)
		if err != nil || h.Pattern == "" {
			return nil, fmt.Errorf(MSG_HEADER_INVALID, h.Name)
		}
		result.headers[name] = rx
	}

	captcha := false
	seen := map[string]bool{}
	for _, route := range p.Routes {
		compiled, err := compileRoute(route)
		if err != nil {
			return nil, err
		}
		if _, ok := p.Limits[compiled.Group]; !ok {
			return nil, fmt.Errorf(MSG_GROUP_UNDEFINED, compiled.Method, compiled.Path, compiled.Group)
		}
		key := compiled.Method + " " + compiled.pattern.String()
		if seen[key] {
			return nil, fmt.Errorf(MSG_ROUTE_DUPLICATED, compiled.Method, compiled.Path)
		}
		seen[key] = true
		captcha = captcha || compiled.Captcha
		result.routes[compiled.Method] = append(result.routes[compiled.Method], compiled)
	}

	if !p.NoKey {
		result.key = os.Getenv(p.KeyEnv)
	}
	if captcha {
		result.secret = os.Getenv(p.Captcha.SecretEnv)
		if result.secret == "" {
			for _, route := range p.Routes {
				if route.Captcha {
					return nil, fmt.Errorf(MSG_CAPTCHA_REQUIRED, route.Method, route.Path, p.Captcha.SecretEnv)
				}
			}
		}
	}

	return result, nil
}

/**
* compileRoute: A route of the list validated: a known method, literal or {param} segments and a target with the same
* params
* @param route Route
* @return *proxyRoute, error
**/
func compileRoute(route Route) (*proxyRoute, error) {
	route.Method = strings.ToUpper(strings.TrimSpace(route.Method))
	switch route.Method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return nil, fmt.Errorf(MSG_ROUTE_INVALID, route.Method, route.Path)
	}

	segments, params, err := segmentsOf(route.Path)
	if err != nil || len(segments) == 0 {
		return nil, fmt.Errorf(MSG_ROUTE_INVALID, route.Method, route.Path)
	}
	if route.Target == "" {
		route.Target = route.Path
	}
	_, targetParams, err := segmentsOf(route.Target)
	if err != nil || len(targetParams) != len(params) {
		return nil, fmt.Errorf(MSG_ROUTE_INVALID, route.Method, route.Path)
	}
	for name := range targetParams {
		if !params[name] {
			return nil, fmt.Errorf(MSG_ROUTE_INVALID, route.Method, route.Path)
		}
	}

	parts := make([]string, len(segments))
	for i, segment := range segments {
		if paramRx.MatchString(segment) {
			parts[i] = "[^/]+"
		} else {
			parts[i] = regexp.QuoteMeta(segment)
		}
	}

	return &proxyRoute{
		Route:    route,
		segments: segments,
		pattern:  regexp.MustCompile("^/" + strings.Join(parts, "/") + "$"),
	}, nil
}

/**
* segmentsOf: The segments of a route path and its {param} names; a segment that is neither literal nor a param is an
* error
* @param value string
* @return []string, map[string]bool, error
**/
func segmentsOf(value string) ([]string, map[string]bool, error) {
	if !strings.HasPrefix(value, "/") {
		return nil, nil, errors.New("route without /")
	}

	params := map[string]bool{}
	segments := strings.Split(strings.Trim(value, "/"), "/")
	if len(segments) == 1 && segments[0] == "" {
		return []string{}, params, nil
	}
	for _, segment := range segments {
		switch {
		case paramRx.MatchString(segment):
			name := segment[1 : len(segment)-1]
			if params[name] {
				return nil, nil, errors.New("repeated param")
			}
			params[name] = true
		case segment == "." || segment == ".." || !segmentRx.MatchString(segment):
			return nil, nil, errors.New("invalid segment")
		}
	}

	return segments, params, nil
}

/**
* match: The route of the list for a method and a path under the prefix, with its params (validated)
* @param method, rest string
* @return *proxyRoute, map[string]string
**/
func (p *compiledProxy) match(method, rest string) (*proxyRoute, map[string]string) {
	for _, route := range p.routes[method] {
		if !route.pattern.MatchString(rest) {
			continue
		}

		values := strings.Split(strings.Trim(rest, "/"), "/")
		params := map[string]string{}
		ok := true
		for i, segment := range route.segments {
			if !paramRx.MatchString(segment) {
				continue
			}
			value, err := url.PathUnescape(values[i])
			if err != nil || value == "." || value == ".." || !paramValRx.MatchString(value) {
				ok = false
				break
			}
			params[segment] = value
		}
		if ok {
			return route, params
		}
	}

	return nil, nil
}

/**
* originOk: The browser calls from an allowed origin: an Origin of the list when it sends one (always for a method that
* writes) and never a cross-site fetch (Sec-Fetch-Site)
* @param r *http.Request
* @return bool
**/
func (p *compiledProxy) originOk(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}

	origin := r.Header.Get("Origin")
	if origin == "" {
		return r.Method == http.MethodGet
	}

	return contains(p.Origins, origin)
}

/**
* serve: The proxy of a request under the prefix: route of the list, origin, limits, headers, captcha, body and query
* checked here; the upstream gets only what passed plus the key. Errors are generic; the log has the route, the
* status and the reason, never the headers, the key or the token
* @param w http.ResponseWriter, r *http.Request, rest string
**/
func (p *compiledProxy) serve(w http.ResponseWriter, r *http.Request, rest string) {
	start := time.Now()
	route, params := p.match(r.Method, rest)
	if route == nil {
		httpError(w, r, http.StatusNotFound, MSG_NOT_FOUND)
		return
	}

	fail := func(status int, message, reason string) {
		logs.Logf("Frontend", "%s %s → %d (%s)", r.Method, route.Path, status, reason)
		httpError(w, r, status, message)
	}

	if !p.originOk(r) {
		fail(http.StatusForbidden, MSG_FORBIDDEN, "origin")
		return
	}

	ip := remoteAddr(r, p.TrustedHops)
	if !p.Limiter.Allow("second:"+ip, p.PerSecond, time.Second) {
		fail(http.StatusTooManyRequests, MSG_TOO_MANY_REQUESTS, "per second")
		return
	}
	limit := p.Limits[route.Group]
	if !p.Limiter.Allow("group:"+route.Group+":"+ip, limit.Requests, limit.Window) {
		fail(http.StatusTooManyRequests, MSG_TOO_MANY_REQUESTS, "group "+route.Group)
		return
	}

	if len(r.URL.RawQuery) > p.QueryLimit {
		fail(http.StatusRequestURITooLong, MSG_BAD_REQUEST, "query")
		return
	}

	header := http.Header{}
	for name, rx := range p.headers {
		values := r.Header.Values(name)
		if len(values) == 0 {
			continue
		}
		if len(values) > 1 || !rx.MatchString(values[0]) {
			fail(http.StatusBadRequest, MSG_BAD_REQUEST, "header "+name)
			return
		}
		header.Set(name, values[0])
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, p.BodyLimit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(http.StatusRequestEntityTooLarge, MSG_TOO_LARGE, "body")
			return
		}
		fail(http.StatusBadRequest, MSG_BAD_REQUEST, "body")
		return
	}

	if route.Captcha {
		if err := p.verifyCaptcha(r.Context(), r.Header.Get(p.Captcha.Header), ip); err != nil {
			fail(http.StatusForbidden, MSG_FORBIDDEN, "captcha: "+err.Error())
			return
		}
	}

	target := route.Target
	for name, value := range params {
		target = strings.Replace(target, name, url.PathEscape(value), 1)
	}
	address := p.Upstream + target
	if r.URL.RawQuery != "" {
		address += "?" + r.URL.RawQuery
	}

	ctx, cancel := context.WithTimeout(r.Context(), p.Timeout)
	defer cancel()
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, address, reader)
	if err != nil {
		fail(http.StatusBadGateway, MSG_BAD_GATEWAY, "request")
		return
	}
	req.Header = header
	req.Header.Set("X-Forwarded-For", ip)
	if p.key != "" {
		value := p.key
		if p.KeyScheme != "" {
			value = p.KeyScheme + " " + p.key
		}
		req.Header.Set(p.KeyHeader, value)
	}

	res, err := p.client.Do(req)
	if err != nil {
		fail(http.StatusBadGateway, MSG_BAD_GATEWAY, "upstream unreachable")
		return
	}
	defer res.Body.Close()

	if res.StatusCode >= 500 {
		fail(http.StatusBadGateway, MSG_BAD_GATEWAY, fmt.Sprintf("upstream %d", res.StatusCode))
		return
	}

	for _, name := range responseHeaders {
		if value := res.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(res.StatusCode)
	if _, err := io.Copy(w, res.Body); err != nil {
		logs.Logf("Frontend", "%s %s → copy failed", r.Method, route.Path)
		return
	}
	logs.Logf("Frontend", "%s %s → %d %v", r.Method, route.Path, res.StatusCode, time.Since(start).Round(time.Millisecond))
}

/**
* verifyCaptcha: Checks a reCAPTCHA token with its secret on the verification URL (success and, with MinScore, the
* score); the error says why, for the log
* @param ctx context.Context, token, ip string
* @return error
**/
func (p *compiledProxy) verifyCaptcha(ctx context.Context, token, ip string) error {
	if token == "" || len(token) > 4096 {
		return errors.New("token")
	}

	form := url.Values{"secret": {p.secret}, "response": {token}, "remoteip": {ip}}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Captcha.VerifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	res, err := p.client.Do(req)
	if err != nil {
		return errors.New("unreachable")
	}
	defer res.Body.Close()

	var result struct {
		Success bool    `json:"success"`
		Score   float64 `json:"score"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&result); err != nil {
		return errors.New("answer")
	}
	if !result.Success {
		return errors.New("rejected")
	}
	if p.Captcha.MinScore > 0 && result.Score < p.Captcha.MinScore {
		return errors.New("score")
	}

	return nil
}
