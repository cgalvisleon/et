package ettp

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/msg"
	"github.com/cgalvisleon/et/router"
	"github.com/cgalvisleon/et/timezone"
	"github.com/cgalvisleon/et/utility"
	"github.com/dimiro1/banner"
	"github.com/mattn/go-colorable"
)

const (
	Version = "v0.0.2"
	// ApiVersion: the version of the gateway's own routes (setHandler), like the version a service publishes with its routes
	ApiVersion = 1
)

/**
* Invariants of the ettp/v2 server.
*
* Save takes muRoutes itself (read lock): call it after releasing muRoutes, never while holding it.
* New opens the RPC listener (RpcPort) in the constructor, before Start: a port in use fails New.
* Config.IdleTimeout + 300 ms is how long a Resolver stays in Requests after FindResolver.
* Cache and events are not loaded here: call cache.Load() and event.Load() before Start.
**/

/**
* TransportConfig: Settings of the proxy's http.Transport; the timeouts are in seconds and
* zero values keep the net/http defaults.
**/
type TransportConfig struct {
	InsecureSkipVerify  bool `json:"insecure_skip_verify"`
	MaxIdleConns        int  `json:"max_idle_conns"`
	MaxIdleConnsPerHost int  `json:"max_idle_conns_per_host"`
	MaxConnsPerHost     int  `json:"max_conns_per_host"`
	IdleConnTimeout     int  `json:"idle_conn_timeout"`
	TLSHandshakeTimeout int  `json:"tls_handshake_timeout"`
	ForceAttemptHTTP2   bool `json:"force_attempt_http2"`
}

/**
* Config: Settings of New.
**/
type Config struct {
	Port         int              `json:"port"`         // HTTP port
	RpcPort      int              `json:"rpc_port"`     // RPC (pipe) port; 0 = assigned by the OS
	Parent       string           `json:"parent"`       // path prefix of the handlers registered with Public/Private
	ReadTimeout  time.Duration    `json:"read_timeout"` // http.Server.ReadTimeout
	WriteTimeout time.Duration    `json:"write_timeout"`
	IdleTimeout  time.Duration    `json:"idle_timeout"` // http.Server.IdleTimeout; + 300 ms = life of a Resolver in Requests
	Timeout      time.Duration    `json:"timeout"`      // timeout of the proxy http.Client
	AllowOrigin  []string         `json:"allow_origin"` // CORS allowlist; empty = any origin, without credentials
	IsTLS        bool             `json:"is_tls"`       // serve HTTPS with CertFile and KeyFile
	CertFile     string           `json:"cert_file"`
	KeyFile      string           `json:"key_file"`
	Transport    *TransportConfig `json:"transport"` // nil = built-in transport (100 conns, 90 s idle, HTTP/2)
	Debug        bool             `json:"debug"`     // log the route table and the server state
}

/**
* Server: API gateway: routes (Solvers, by METHOD:path) grouped in Packages, resolved per request
* into Requests, served over HTTP and over a gob RPC pipe; routes persist through Save/load.
**/
type Server struct {
	CreatedAt     time.Time                         `json:"created_at"`
	Name          string                            `json:"name"`
	Host          string                            `json:"host"`
	Port          int                               `json:"port"`
	RpcPort       int                               `json:"rpc_port"`
	Addr          string                            `json:"addr"`
	Parent        string                            `json:"parent"`
	Version       string                            `json:"version"`
	Solvers       map[string]*Solver                `json:"solvers"`
	Packages      map[string]*Package               `json:"packages"`
	Requests      map[string]*Resolver              `json:"requests"`
	metrics       *Metrics                          `json:"-"`
	handlers      []handlerRoute                    `json:"-"`
	muHandlers    sync.Mutex                        `json:"-"`
	allowOrigin   []string                          `json:"-"`
	router        map[string]*Router                `json:"-"`
	muRequests    sync.RWMutex                      `json:"-"`
	muRoutes      sync.RWMutex                      `json:"-"`
	mux           *http.ServeMux                    `json:"-"`
	svr           *http.Server                      `json:"-"`
	client        *http.Client                      `json:"-"`
	streamClient  *http.Client                      `json:"-"` // the client of the event streams: without the total Timeout
	pipe          net.Listener                      `json:"-"`
	middlewares   []func(http.Handler) http.Handler `json:"-"`
	authenticator []func(http.Handler) http.Handler `json:"-"`
	readTimeout   time.Duration                     `json:"-"`
	writeTimeout  time.Duration                     `json:"-"`
	idleTimeout   time.Duration                     `json:"-"`
	istls         bool                              `json:"-"`
	certFile      string                            `json:"-"`
	keyFile       string                            `json:"-"`
	debug         bool                              `json:"-"`
	tenanted      atomic.Bool                       `json:"-"` // some route has a tenant's destination (tenant.go): only then the token is read to route
}

/**
* New: Builds the server, its proxy client and opens the RPC listener; Start serves it.
* @param name string, cnf *Config
* @return (*Server, error)
**/
func New(name string, cnf *Config) (*Server, error) {
	now := timezone.Now()
	host, _ := os.Hostname()
	result := &Server{
		CreatedAt:     now,
		Name:          name,
		Host:          host,
		Port:          cnf.Port,
		RpcPort:       cnf.RpcPort,
		Addr:          fmt.Sprintf(":%d", cnf.Port),
		Parent:        cnf.Parent,
		Solvers:       make(map[string]*Solver),
		Packages:      make(map[string]*Package),
		router:        make(map[string]*Router),
		Requests:      make(map[string]*Resolver),
		metrics:       newMetrics(),
		Version:       Version,
		allowOrigin:   cnf.AllowOrigin,
		mux:           http.NewServeMux(),
		middlewares:   make([]func(http.Handler) http.Handler, 0),
		authenticator: make([]func(http.Handler) http.Handler, 0),
		readTimeout:   cnf.ReadTimeout,
		writeTimeout:  cnf.WriteTimeout,
		idleTimeout:   cnf.IdleTimeout,
		istls:         cnf.IsTLS,
		certFile:      cnf.CertFile,
		keyFile:       cnf.KeyFile,
		debug:         cnf.Debug,
	}

	result.svr = &http.Server{
		Addr:         result.Addr,
		Handler:      result.httpHandler(),
		ReadTimeout:  cnf.ReadTimeout,
		WriteTimeout: cnf.WriteTimeout,
		IdleTimeout:  cnf.IdleTimeout,
	}

	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: false,
		},
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 100,
		MaxConnsPerHost:     100,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
	}

	if cnf.Transport != nil {
		transport = &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: cnf.Transport.InsecureSkipVerify,
			},
			MaxIdleConns:        cnf.Transport.MaxIdleConns,
			MaxIdleConnsPerHost: cnf.Transport.MaxIdleConnsPerHost,
			MaxConnsPerHost:     cnf.Transport.MaxConnsPerHost,
			IdleConnTimeout:     time.Duration(cnf.Transport.IdleConnTimeout) * time.Second,
			TLSHandshakeTimeout: time.Duration(cnf.Transport.TLSHandshakeTimeout) * time.Second,
			ForceAttemptHTTP2:   cnf.Transport.ForceAttemptHTTP2,
		}
	}

	result.client = &http.Client{
		Timeout:   cnf.Timeout,
		Transport: transport,
	}
	// An event stream lives as long as the browser keeps it: only the headers of its answer have the timeout
	streams := transport.Clone()
	streams.ResponseHeaderTimeout = cnf.Timeout
	result.streamClient = &http.Client{Transport: streams}

	result.mux.HandleFunc("/", result.handler)

	pipe, err := net.Listen("tcp", fmt.Sprintf(":%d", cnf.RpcPort))
	if err != nil {
		return nil, err
	}
	result.pipe = pipe

	return result, nil
}

/**
* ToJson: The state of the server: its routes (solvers), its packages and the requests in flight. Built under the locks
* (the maps are written by the route events) and from the ToJson of each part: a Resolver embeds its *http.Request,
* which json.Marshal rejects (GetBody is a func), so marshaling the maps themselves failed and GET /routes was empty
* @return et.Json
**/
func (s *Server) ToJson() et.Json {
	s.muRoutes.RLock()
	solvers := make(map[string]et.Json, len(s.Solvers))
	for id, solver := range s.Solvers {
		solvers[id] = solver.ToJson()
	}
	packages := make(map[string]et.Json, len(s.Packages))
	for name, pkg := range s.Packages {
		packages[name], _ = pkg.ToJson()
	}
	s.muRoutes.RUnlock()

	s.muRequests.RLock()
	requests := make([]et.Json, 0, len(s.Requests))
	for _, resolver := range s.Requests {
		requests = append(requests, resolver.ToJson())
	}
	s.muRequests.RUnlock()

	return et.Json{
		"created_at": s.CreatedAt,
		"name":       s.Name,
		"host":       s.Host,
		"port":       s.Port,
		"rpc_port":   s.RpcPort,
		"addr":       s.Addr,
		"parent":     s.Parent,
		"version":    s.Version,
		"solvers":    solvers,
		"packages":   packages,
		"requests":   requests,
	}
}

/**
* ToString
* @return string
**/
func (s *Server) ToString() string {
	return s.ToJson().ToString()
}

/**
* banner
* @return void
**/
func (s *Server) banner() {
	templ := utility.BannerTitle(s.Name, 4)
	banner.InitString(colorable.NewColorableStdout(), true, true, templ)
	fmt.Println()
}

/**
* httpHandler: The handler of the HTTP server: CORS (Config.AllowOrigin) around the middlewares of Use around the routes
* @return http.Handler
**/
func (s *Server) httpHandler() http.Handler {
	return CorsAllowAll(s.allowOrigin).Handler(s.applyMiddlewares(s.mux, s.middlewares))
}

/**
* initHttpServer: Serves HTTP with the middlewares given to Use until now
* @return error
**/
func (s *Server) initHttpServer() error {
	s.svr.Handler = s.httpHandler()
	go func() {
		if s.istls {
			logs.Logf("Https", `Load server on https://localhost%s`, s.Addr)
			if err := s.svr.ListenAndServeTLS(s.certFile, s.keyFile); err != nil && err != http.ErrServerClosed {
				logs.Fatal(err)
			}
		} else {
			logs.Logf("Http", `Load server on http://localhost%s`, s.Addr)
			if err := s.svr.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				logs.Fatal(err)
			}
		}
	}()

	return nil
}

/**
* setSolver
* @param kind TypeRouter, method, path, solver string, typeHeader TpHeader, header map[string]string, excludeHeader []string, version int, packageName string, saved bool
* @return *Solver, error
**/
func (s *Server) setSolver(kind TypeRouter, method, path, solver string, typeHeader TpHeader, header map[string]string, excludeHeader []string, version int, packageName string, saved bool) (*Solver, error) {
	if !methods[method] {
		return nil, fmt.Errorf(msg.MSG_METHOD_NOT_SUPPORTED, method)
	}

	if !utility.ValidStr(path, 0, []string{""}) {
		return nil, fmt.Errorf(msg.MSG_PATH_INVALID, path)
	}

	log := func(action string) {
		if solver != "" {
			logs.Logf(s.Name, "%s Method:%s Path:%s Solver:%s Version:%d PackageName:%s", action, method, path, solver, version, packageName)
		} else {
			logs.Logf(s.Name, "%s Method:%s Path:%s Version:%d PackageName:%s", action, method, path, version, packageName)
		}
	}

	s.muRoutes.Lock()

	router, ok := s.router[method]
	if !ok {
		router = newRouter(method)
		s.router[method] = router
	}

	pkg, ok := s.Packages[packageName]
	if !ok {
		pkg = newPackage(packageName, s)
	}

	action := "Create"
	key := fmt.Sprintf("%s:%s", method, path)
	_, ok = s.Solvers[key]
	if ok {
		action = "Update"
	}

	result, err := router.set(kind, method, path, solver, typeHeader, header, excludeHeader, version)
	if err != nil {
		s.muRoutes.Unlock()
		return nil, err
	}

	if result.PackageName != packageName {
		old, ok := s.Packages[result.PackageName]
		if ok {
			old.removeSolver(result)
		}
	}

	result = pkg.addSolver(result)
	s.Solvers[key] = result

	s.muRoutes.Unlock()

	log(action)

	if saved {
		s.Save()
	}

	return result, nil
}

/**
* setHandler
* @param method, path string, handlerFn http.HandlerFunc, packageName string
* @return *Solver, error
**/
func (s *Server) setHandler(method, path string, handlerFn http.HandlerFunc, packageName string) (*Solver, error) {
	path = fmt.Sprintf("%s/%s", s.Parent, path)
	path = strings.ReplaceAll(path, "//", "/")
	result, err := s.setSolver(TpHandler, method, path, "", TpKeepHeader, map[string]string{}, []string{}, ApiVersion, packageName, false)
	if err != nil {
		return nil, err
	}

	result.handlerFn = handlerFn

	return result, nil
}

/**
* setRequest
* @param key string, resolver *Resolver
* @return void
**/
func (s *Server) setRequest(key string, resolver *Resolver) {
	s.muRequests.Lock()
	defer s.muRequests.Unlock()

	s.Requests[key] = resolver
}

/**
* deleteRequest
* @param key string
* @return void
**/
func (s *Server) deleteRequest(key string) {
	s.muRequests.Lock()
	defer s.muRequests.Unlock()

	if r, ok := s.Requests[key]; ok && r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	delete(s.Requests, key)
}

/**
* SetRouter
* @param method, path, resolve string, header et.Json, excludeHeader []string, version int, packageName string, saved bool
* @return *Solver, error
**/
func (s *Server) SetRouter(method, path, resolve string, typeHeader int, header et.Json, excludeHeader []string, version int, packageName string, saved bool) (*Solver, error) {
	headerMap := make(map[string]string)
	for k, v := range header {
		headerMap[k] = fmt.Sprintf("%v", v)
	}

	if !utility.ValidStr(resolve, 0, []string{""}) {
		return nil, fmt.Errorf(msg.MSG_RESOLVE_NOT_VALID, resolve)
	}

	result, err := s.setSolver(TpApiRest, method, path, resolve, TpHeader(typeHeader), headerMap, excludeHeader, version, packageName, saved)
	if err != nil {
		return nil, err
	}

	return result, nil
}

/**
* SetStatic: A route of files of an origin (TpStatic): GET <path> proxied or redirected (mode) to resolve, both ending
* in /* (GET:/plugins/eam/1.0.0/* → http://localhost:5603/plugins/eam/1.0.0/*); fallback is the file a SPA answers
* for a page (a path without an extension that asks for html), empty for none
* @param path, resolve, mode, fallback string, version int, packageName string, saved bool
* @return *Solver, error
**/
func (s *Server) SetStatic(path, resolve, mode, fallback string, version int, packageName string, saved bool) (*Solver, error) {
	suffix := "/" + Wildcard
	if !strings.HasSuffix(path, suffix) || !strings.HasSuffix(resolve, suffix) {
		return nil, fmt.Errorf(MSG_STATIC_NOT_VALID, path, resolve)
	}

	if mode == "" {
		mode = ModeProxy
	}
	if mode != ModeProxy && mode != ModeRedirect {
		return nil, fmt.Errorf(MSG_MODE_NOT_VALID, mode)
	}

	result, err := s.setSolver(TpStatic, GET, path, resolve, TpKeepHeader, map[string]string{}, []string{}, version, packageName, false)
	if err != nil {
		return nil, err
	}

	s.muRoutes.Lock()
	result.Mode = mode
	result.Fallback = fallback
	s.muRoutes.Unlock()

	if saved {
		s.Save()
	}

	return result, nil
}

/**
* handlerRoute: A route served by a handler of the process (Public/Private), kept so clear can mount it again
**/
type handlerRoute struct {
	method, path, packageName string
	handlerFn                 http.HandlerFunc
	private                   bool
}

/**
* mountHandler: Mounts a handler route; a private one with the authenticator
* @param route handlerRoute
* @return *Solver, error
**/
func (s *Server) mountHandler(route handlerRoute) (*Solver, error) {
	result, err := s.setHandler(route.method, route.path, route.handlerFn, route.packageName)
	if err != nil {
		return nil, err
	}

	if route.private && s.authenticator != nil {
		result.middlewares = append(result.middlewares, s.authenticator...)
	}

	return result, nil
}

/**
* addHandler: Mounts a handler route and keeps it: a reset (clear) drops the routes and mounts these again, the
* gateway's own (basicRoutes) and the ones the caller added before Start
* @param route handlerRoute
* @return *Solver, error
**/
func (s *Server) addHandler(route handlerRoute) (*Solver, error) {
	result, err := s.mountHandler(route)
	if err != nil {
		return nil, err
	}

	s.muHandlers.Lock()
	s.handlers = append(s.handlers, route)
	s.muHandlers.Unlock()
	return result, nil
}

/**
* Public
* @param method, path string, handlerFn http.HandlerFunc, packageName string
**/
func (s *Server) Public(method, path string, handlerFn http.HandlerFunc, packageName string) (*Solver, error) {
	return s.addHandler(handlerRoute{method: method, path: path, packageName: packageName, handlerFn: handlerFn})
}

/**
* Private
* @param method, path string, handlerFn http.HandlerFunc, packageName string
**/
func (s *Server) Private(method, path string, handlerFn http.HandlerFunc, packageName string) (*Solver, error) {
	return s.addHandler(handlerRoute{method: method, path: path, packageName: packageName, handlerFn: handlerFn, private: true})
}

/**
* OnMinute: Hands fn what this replica served in each minute when it ends (metrics.go, History); call it before Start
* @param fn func(MinuteUsage)
**/
func (s *Server) OnMinute(fn func(MinuteUsage)) {
	s.metrics.onMinute = fn
	s.metrics.host = s.Host
}

/**
* Use
* @param middlewares ...func(http.Handler) http.Handler
**/
func (s *Server) Use(middlewares ...func(http.Handler) http.Handler) {
	s.middlewares = append(s.middlewares, middlewares...)
}

/**
* UseAuthentication
* @param middleware func(http.HandlerFunc) http.HandlerFunc
* @return *Server
**/
func (s *Server) UseAuthentication(middleware func(http.Handler) http.Handler) *Server {
	if s.authenticator == nil {
		s.authenticator = make([]func(http.Handler) http.Handler, 0)
	}
	s.authenticator = append(s.authenticator, middleware)
	return s
}

/**
* RemoveRouterById
* @param id string
* @return error
**/
func (s *Server) RemoveRouterById(id string, save bool) error {
	s.muRoutes.Lock()
	solver, ok := s.Solvers[id]
	if !ok {
		s.muRoutes.Unlock()
		return fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, id)
	}
	delete(s.Solvers, id)
	if router, ok := s.router[solver.Method]; ok {
		router.delete(solver.Path)
	}
	s.muRoutes.Unlock()

	if save {
		s.Save()
	}

	return nil
}

/**
* FindResolver
* @param r *http.Request
* @return *Request, error
**/
func (s *Server) FindResolver(r *http.Request) (*Resolver, error) {
	method := r.Method

	// The tenant of the token, before the lock (it reads the cache), only if some route has a tenant's destination
	tenant := ""
	if s.tenanted.Load() {
		tenant = tenantOf(r)
	}

	s.muRoutes.RLock()
	router, ok := s.router[method]
	if !ok {
		s.muRoutes.RUnlock()
		return nil, errors.New(MSG_ROUTER_NOT_FOUND)
	}

	result, err := router.findResolver(r, tenant)
	s.muRoutes.RUnlock()
	if err != nil {
		return nil, err
	}

	if duration := s.idleTimeout + 300*time.Millisecond; duration > 0 {
		result.timer = time.AfterFunc(duration, func() {
			s.deleteRequest(result.ID)
		})
	}

	s.setRequest(result.ID, result)

	return result, nil
}

/**
* Start
* @return error
**/
func (s *Server) Start() {
	if err := s.load(); err != nil {
		logs.Fatal(err)
	}
	if err := s.basicRoutes(); err != nil {
		logs.Fatal(err)
	}
	if err := s.initEvents(); err != nil {
		logs.Fatal(err)
	}
	if err := s.initHttpServer(); err != nil {
		logs.Fatal(err)
	}
	s.Refresh()
	s.metrics.start()
	s.startPipe()
	s.banner()

	if s.debug {
		logs.Log("Start:", s.ToString())
	}

	utility.AppWait()

	s.Close()
}

/**
* Close
* @return error
**/
func (s *Server) Close() {
	s.metrics.stop()
	if s.svr != nil {
		s.svr.Close()

		if s.istls {
			logs.Log("Https", "Shutting down server...")
		} else {
			logs.Log("Http", "Shutting down server...")
		}
	}
}

/**
* clear: Leaves only the routes served by handlers of the process (basicRoutes and the ones of the caller)
**/
func (s *Server) clear() {
	s.muRoutes.Lock()
	s.router = make(map[string]*Router)
	s.Solvers = make(map[string]*Solver)
	s.Packages = make(map[string]*Package)
	s.tenanted.Store(false)
	s.muRoutes.Unlock()

	s.muHandlers.Lock()
	handlers := slices.Clone(s.handlers)
	s.muHandlers.Unlock()
	for _, route := range handlers {
		if _, err := s.mountHandler(route); err != nil {
			logs.Fatal(err)
		}
	}
}

/**
* Reset: Drops every route and asks the services to publish theirs again (the reset event of et/router); the other
* replicas also clear theirs (eventReset) and receive them again
**/
func (s *Server) Reset() {
	s.clear()

	event.Publish(router.APIGATEWAY_RESET_ROUTER, et.Json{})
	event.Publish(router.APIGATEWAY_RESET, et.Json{})
}

/**
* Refresh: Asks the services to publish their routes again without dropping the ones it has (Start calls it): a service
* that started before the gateway, or published while it was down, is routed without restarting it. The routes that no
* service publishes again stay (the saved ones and the ones of POST /routes); GET /reset drops them. The other replicas
* ignore it (keep) and get the routes too
**/
func (s *Server) Refresh() {
	event.Publish(router.APIGATEWAY_RESET_ROUTER, et.Json{"keep": true})
}
