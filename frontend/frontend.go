package frontend

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/response"
	"github.com/cgalvisleon/et/router"
)

const packageName = "Frontend"

/**
* Server: Serves a built SPA under its base path with the security headers, /healthz and /readyz, the restricted BFF
* proxy if configured, and registers its routes in the apigateway of et (ettp/v2) over NATS
**/
type Server struct {
	cfg       Config
	assets    map[string]*asset
	proxy     *compiledProxy
	sessions  *sessions      // phase 2 (Mode session): the BFF routes and the session of the cookie
	platform  *compiledProxy // the proxy of the session to the platform, with the token of the session
	handles   []handle
	http      *http.Server
	routes    []string
	started   atomic.Bool
	ready     atomic.Bool
	closeOnce sync.Once
	stop      chan os.Signal
	mu        sync.Mutex
}

/**
* handle: A route of the process mounted with Handle (the BFF of phase 2: session, signin…)
**/
type handle struct {
	method, path string
	handler      http.HandlerFunc
}

/**
* New: The frontend server with its configuration resolved (flags, environment, defaults) and validated; a missing or
* invalid value is an error and nothing starts. It does not listen nor register until Start
* @param cfg Config
* @return *Server, error
**/
func New(cfg Config) (*Server, error) {
	cfg, err := resolve(cfg)
	if err != nil {
		return nil, err
	}

	assets, err := indexAssets(cfg.Dist)
	if err != nil {
		return nil, err
	}

	result := &Server{
		cfg:    cfg,
		assets: assets,
		stop:   make(chan os.Signal, 1),
	}

	if cfg.Proxy != nil {
		result.proxy, err = compileProxy(*cfg.Proxy)
		if err != nil {
			return nil, err
		}
	}

	if cfg.Session != nil {
		result.sessions = newSessions(*cfg.Session, cfg.Name, cfg.Path)
		if cfg.Session.Proxy != nil {
			result.platform, err = compileProxy(*cfg.Session.Proxy)
			if err != nil {
				return nil, err
			}
			result.platform.sessions = result.sessions
		}
	}

	return result, nil
}

/**
* Config: The configuration resolved (without secrets: the key and the captcha secret live only in the environment)
* @return Config
**/
func (s *Server) Config() Config {
	return s.cfg
}

/**
* Origin: Where the gateway reaches the app: HOST:PORT plus the base path
* @return string
**/
func (s *Server) Origin() string {
	return fmt.Sprintf("%s:%d%s", s.cfg.Host, s.cfg.Port, s.cfg.Path)
}

/**
* Handle: Mounts a handler of the process at <Path><path> (method GET, POST, PUT, PATCH or DELETE) and publishes it to
* the gateway with Start; for the routes of the BFF that are not the proxy (phase 2). Before Start
* @param method, path string, handler http.HandlerFunc
* @return error
**/
func (s *Server) Handle(method, path string, handler http.HandlerFunc) error {
	if s.started.Load() {
		return errors.New(MSG_HANDLE_AFTER_START)
	}

	route, err := compileRoute(Route{Method: method, Path: path})
	if err != nil || handler == nil || s.underProxy(route.Path) || strings.Contains(route.Path, "*") {
		return fmt.Errorf(MSG_HANDLE_INVALID, method, path)
	}

	s.mu.Lock()
	s.handles = append(s.handles, handle{method: route.Method, path: route.Path, handler: handler})
	s.mu.Unlock()
	return nil
}

/**
* underProxy: The path is under the prefix of the proxy
* @param path string
* @return bool
**/
func (s *Server) underProxy(path string) bool {
	under := func(prefix string) bool {
		return path == prefix || strings.HasPrefix(path, prefix+"/")
	}

	switch {
	case s.proxy != nil && under(s.proxy.Prefix):
		return true
	case s.platform != nil && under(s.platform.Prefix):
		return true
	case s.sessions != nil && under(s.sessions.Prefix):
		return true
	}

	return false
}

/**
* Handler: The whole HTTP handler (security headers, health, the handlers, the proxy and the files), for Start or for
* a test
* @return http.Handler
**/
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)

	s.mu.Lock()
	for _, h := range s.handles {
		mux.HandleFunc(h.method+" "+s.cfg.Path+h.path, h.handler)
	}
	s.mu.Unlock()

	for _, proxy := range []*compiledProxy{s.proxy, s.platform} {
		if proxy == nil {
			continue
		}
		prefix := s.cfg.Path + proxy.Prefix
		mux.HandleFunc(prefix+"/", func(w http.ResponseWriter, r *http.Request) {
			proxy.serve(w, r, strings.TrimPrefix(r.URL.Path, prefix))
		})
	}

	if s.sessions != nil {
		s.sessions.mount(mux, s.cfg.Path)
	}

	base := s.cfg.Path + "/"
	mux.HandleFunc(base, s.serveStatic)
	if s.cfg.Path != "" {
		mux.HandleFunc(s.cfg.Path, s.serveStatic)
		// The root of the process (a probe or a person without the path): to the app
		mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, base, http.StatusFound)
		})
	}

	return secure(s.cfg.Security)(mux)
}

/**
* healthz: The process is alive
* @param w http.ResponseWriter, r *http.Request
**/
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", CacheNoCache)
	response.JSON(w, r, http.StatusOK, et.Json{"status": "ok"})
}

/**
* readyz: The app takes traffic: started, not closing and, with the gateway, NATS connected
* @param w http.ResponseWriter, r *http.Request
**/
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", CacheNoCache)
	ready := s.ready.Load() && (s.cfg.NoGateway || event.HealthCheck()) && (s.sessions == nil || !usesCache(s.sessions.Store) || cache.HealthCheck())
	if ready && s.sessions != nil && s.sessions.hub != nil {
		ready = s.sessions.hub.Broker != nil && s.sessions.hub.Broker.Ready()
	}
	if !ready {
		response.JSON(w, r, http.StatusServiceUnavailable, et.Json{"status": "unavailable"})
		return
	}

	response.JSON(w, r, http.StatusOK, et.Json{"status": "ready"})
}

/**
* Listen: Starts listening and registers the routes in the gateway (without NoGateway it connects to NATS first: an
* error stops it); it does not block. Start is Listen plus the wait for SIGINT/SIGTERM
* @return error
**/
func (s *Server) Listen() error {
	if !s.started.CompareAndSwap(false, true) {
		return nil
	}

	if !s.cfg.NoGateway {
		if err := event.Load(); err != nil {
			return fmt.Errorf(MSG_GATEWAY, err.Error())
		}
	}

	if s.sessions != nil && usesCache(s.sessions.Store) {
		// In memory each replica would have its own sessions
		if strings.TrimSpace(envar.GetStr("REDIS_HOST", "")) == "" {
			return fmt.Errorf(MSG_SESSION_STORE, fmt.Sprintf(cache.MSG_ATRIB_REQUIRED, "host"))
		}
		if err := cache.Load(); err != nil {
			return fmt.Errorf(MSG_SESSION_STORE, err.Error())
		}
	}

	if s.sessions != nil && s.sessions.hub != nil {
		if err := s.sessions.hub.loadBroker(); err != nil {
			return err
		}
	}

	t := s.cfg.Timeouts
	s.http = &http.Server{
		Addr:              fmt.Sprintf(":%d", s.cfg.Port),
		Handler:           s.Handler(),
		ReadHeaderTimeout: t.ReadHeader,
		ReadTimeout:       t.Read,
		WriteTimeout:      t.Write,
		IdleTimeout:       t.Idle,
		MaxHeaderBytes:    t.MaxHeaderBytes,
	}

	errs := make(chan error, 1)
	go func() {
		if err := s.http.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errs <- err
		}
	}()

	// A port in use fails at once: wait a moment for it before announcing the routes
	select {
	case err := <-errs:
		return err
	case <-time.After(200 * time.Millisecond):
	}

	s.register()
	s.ready.Store(true)
	logs.Logf(packageName, "%s on http://localhost:%d%s/ (gateway origin %s)", s.cfg.Name, s.cfg.Port, s.cfg.Path, s.Origin())
	return nil
}

/**
* Start: Listen and block until SIGINT/SIGTERM; then Close
* @return error
**/
func (s *Server) Start() error {
	signal.Notify(s.stop, os.Interrupt, syscall.SIGTERM)
	if err := s.Listen(); err != nil {
		return err
	}

	<-s.stop
	s.Close()
	return nil
}

/**
* Close: The orderly shutdown, once: readyz answers 503, the routes leave the gateway (unless KeepOnClose), it waits
* ShutdownDelay and then the HTTP server ends the requests in flight (up to Timeouts.Shutdown)
**/
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		logs.Log(packageName, "Shutting down...")
		signal.Stop(s.stop)
		s.ready.Store(false)
		s.unregister()
		if s.sessions != nil && s.sessions.hub != nil {
			// The streams never end on their own: they close first (the browser reconnects to another replica)
			s.sessions.hub.closeAll()
		}
		if s.cfg.ShutdownDelay > 0 {
			time.Sleep(s.cfg.ShutdownDelay)
		}

		if s.http != nil {
			ctx, cancel := context.WithTimeout(context.Background(), s.cfg.Timeouts.Shutdown)
			defer cancel()
			if err := s.http.Shutdown(ctx); err != nil {
				logs.Logf(packageName, "Http shutdown: %s", err)
			}
		}
		if s.sessions != nil && s.sessions.hub != nil && s.sessions.hub.conn != nil {
			s.sessions.hub.conn.Close()
		}
	})
}

/**
* register: Publishes to the gateway the files (static route in proxy mode with the page of the SPA as fallback), the
* routes of the proxy and those of Handle; et's router keeps them and publishes them again when the gateway restarts
* (eventActionReset)
**/
func (s *Server) register() {
	if s.cfg.NoGateway {
		return
	}

	origin := s.Origin()
	ids := []string{router.PushStatic(s.cfg.Path, origin, router.ModeProxy, s.cfg.Fallback, s.cfg.Version, s.cfg.Name)}
	api := func(method, path string) {
		full := s.cfg.Path + path
		router.PushApiGateway(method, full, s.cfg.Host+fmt.Sprintf(":%d", s.cfg.Port)+full, router.TpReplaceHeader, et.Json{}, []string{}, et.Json{}, et.Json{}, s.cfg.Version, s.cfg.Name)
		ids = append(ids, method+":"+full)
	}

	for _, proxy := range []*compiledProxy{s.proxy, s.platform} {
		if proxy == nil {
			continue
		}
		for method, routes := range proxy.routes {
			for _, route := range routes {
				api(method, proxy.Prefix+route.Path)
			}
		}
	}

	if s.sessions != nil {
		for _, route := range s.sessions.routes() {
			api(route[0], route[1])
		}
	}

	s.mu.Lock()
	for _, h := range s.handles {
		api(h.method, h.path)
	}
	s.mu.Unlock()

	s.routes = ids
	logs.Logf(packageName, "Gateway: %d routes published (%s/*)", len(ids), s.cfg.Path)
}

/**
* unregister: Quits the routes from the gateway, unless KeepOnClose (several replicas behind one Service: the last
* one to close would leave the others without route)
**/
func (s *Server) unregister() {
	if s.cfg.NoGateway || s.cfg.KeepOnClose {
		return
	}

	for _, id := range s.routes {
		router.RemoveApiGateway(id)
	}
	if len(s.routes) > 0 {
		logs.Logf(packageName, "Gateway: %d routes removed", len(s.routes))
	}
	s.routes = nil
}

/**
* httpError: A generic JSON error ({message}) without cache
* @param w http.ResponseWriter, r *http.Request, status int, message string
**/
func httpError(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Cache-Control", "no-store")
	response.HTTPError(w, r, status, message)
}

/**
* usesCache: The session store is the one of et/cache (Listen loads it and readyz checks it)
* @param store SessionStore
* @return bool
**/
func usesCache(store SessionStore) bool {
	_, ok := store.(cacheStore)
	return ok
}

/**
* Mode: The auth mode resolved: token or session
* @return string
**/
func (s *Server) Mode() string {
	return s.cfg.Mode
}
