package router

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/logs"
	"github.com/go-chi/chi/v5"
)

type Router interface {
	UseAuthentication(fn func(http.Handler) http.Handler)
	Protect(method, path string, handler func(http.ResponseWriter, *http.Request))
	Public(method, path string, handler func(http.ResponseWriter, *http.Request))
	With(method, path string, middlewares []func(http.Handler) http.Handler, handler func(http.ResponseWriter, *http.Request))
}

const (
	GET         = "GET"
	POST        = "POST"
	PUT         = "PUT"
	PATCH       = "PATCH"
	DELETE      = "DELETE"
	HEAD        = "HEAD"
	OPTIONS     = "OPTIONS"
	HandlerFunc = "HandlerFunc"
)

type TpHeader int

const (
	TpKeepHeader TpHeader = iota
	TpJoinHeader
	TpReplaceHeader
)

/**
* Routes: The routes this service has published to the gateway, by METHOD:path.
**/
type Routes struct {
	Name   string
	Routes map[string]et.Json
}

const (
	// V_1
	APIGATEWAY_SET_ROUTER    = "event:apigateway:set:router"
	APIGATEWAY_REMOVE_ROUTER = "event:apigateway:remove:router"
	APIGATEWAY_RESET_ROUTER  = "event:apigateway:reset:router"
	// V_0
	APIGATEWAY_SET_RESOLVE    = "apigateway/set/resolve"
	APIGATEWAY_DELETE_RESOLVE = "apigateway/delete/resolve"
	APIGATEWAY_RESET          = "apigateway/reset"
)

var (
	router *Routes
	// mu: guards router; PushApiGateway and RemoveApiGateway may run at any time from several goroutines (routes published
	// while the service runs) while eventActionReset walks the routes
	mu sync.RWMutex
)

/**
* initRouter: With mu held; true the first time (the caller marks the dedicated instance after releasing mu:
* markDedicated)
* @param name string
* @return bool
**/
func initRouter(name string) bool {
	if router != nil {
		return false
	}

	router = &Routes{
		Name:   name,
		Routes: map[string]et.Json{},
	}

	// One replica of each package answers a reset (its queue group, resetQueue): with the shared group of event.Stack a
	// reset of every package reached a single service of the whole system, and a dedicated instance (TENANT_ID) has to
	// answer apart from the shared replicas of its package
	queue := resetQueue(name)
	channel := fmt.Sprintf(`%s:%s`, APIGATEWAY_RESET_ROUTER, name)
	event.Queue(channel, queue, eventActionReset)
	event.Queue(APIGATEWAY_RESET_ROUTER, queue, eventActionReset)

	channel = fmt.Sprintf(`%s:%s`, APIGATEWAY_RESET, name)
	event.Queue(channel, queue, eventActionReset)
	event.Queue(APIGATEWAY_RESET, queue, eventActionReset)
	return true
}

/**
* resetQueue: The queue group of the reset channels of a package: event.QUEUE_STACK:<package>, plus :<tenant> in a
* dedicated instance
* @param name string
* @return string
**/
func resetQueue(name string) string {
	queue := event.QUEUE_STACK + ":" + name
	if tenant := TenantId(); tenant != "" {
		queue += ":" + tenant
	}
	return queue
}

/**
* eventActionReset
* @param m event.Message
**/
func eventActionReset(m event.Message) {
	mu.RLock()
	if router == nil {
		mu.RUnlock()
		return
	}
	routes := maps.Clone(router.Routes)
	mu.RUnlock()

	for _, v := range routes {
		logs.Logf("Apigateway", `[RESET] %s:%s`, v.Str("method"), v.Str("path"))
		event.Publish(APIGATEWAY_SET_ROUTER, v)
		event.Publish(APIGATEWAY_SET_RESOLVE, v)
	}
}

/**
* String
* @return string
**/
func (t TpHeader) String() string {
	switch t {
	case TpKeepHeader:
		return "Keep the resolve header"
	case TpJoinHeader:
		return "Join request header with the resolve header"
	case TpReplaceHeader:
		return "Replace resolve header with request header"
	default:
		return "Unknown"
	}
}

/**
* IntToTpHeader
* @param tp int
* @return TpHeader
**/
func IntToTpHeader(tp int) TpHeader {
	switch tp {
	case 1:
		return TpJoinHeader
	case 2:
		return TpReplaceHeader
	default:
		return TpKeepHeader
	}
}

/**
* ToTpHeader
* @param str string
* @return TpHeader
**/
func ToTpHeader(tp int) TpHeader {
	switch tp {
	case 1:
		return TpJoinHeader
	case 2:
		return TpReplaceHeader
	default:
		return TpKeepHeader
	}
}

/**
* PushApiGateway: Publishes a route to the gateway; in a dedicated instance (TENANT_ID, tenant.go) it goes marked with
* its tenant: the gateway sends there only that tenant's requests
* @param method, path, resolve string, header et.Json, tpHeader TpHeader, excludeHeader []string, params, body et.Json, version int, packageName string
**/
func PushApiGateway(method, path, resolve string, tpHeader TpHeader, header et.Json, excludeHeader []string, params, body et.Json, version int, packageName string) {
	mu.Lock()
	created := initRouter(packageName)
	key := fmt.Sprintf("%s:%s", method, path)
	route := et.Json{
		"_id":            key,
		"id":             key,
		"kind":           "api",
		"method":         method,
		"path":           path,
		"resolve":        resolve,
		"tp_header":      tpHeader,
		"header":         header,
		"exclude_header": excludeHeader,
		"params":         params,
		"body":           body,
		"version":        version,
		"package_name":   packageName,
	}
	if tenant := TenantId(); tenant != "" {
		route["tenant"] = tenant
	}
	router.Routes[key] = route
	mu.Unlock()
	if created {
		markDedicated(packageName)
	}

	event.Publish(APIGATEWAY_SET_ROUTER, route)
	event.Publish(APIGATEWAY_SET_RESOLVE, route)
}

// The modes of a static route (PushStatic): the gateway copies the files (proxy) or redirects to the origin (redirect)
const (
	ModeProxy    = "proxy"
	ModeRedirect = "redirect"
)

/**
* StaticId: The id in the gateway of the static route of a prefix (GET:<path>/*), for RemoveApiGateway
* @param path string
* @return string
**/
func StaticId(path string) string {
	return fmt.Sprintf("%s:%s/*", GET, strings.TrimSuffix(path, "/"))
}

/**
* PushStatic: Publishes to the gateway the files of an origin under a prefix (ettp/v2 TpStatic): GET <path>/* resolves
* to <origin>/<rest>, copied (proxy) or answered with a 302 (redirect; the entry files —index.html, mf-manifest.json,
* remoteEntry.js— are always copied); fallback is the file of a SPA for its pages (index.html), empty for none. Like
* PushApiGateway, it is kept and published again when the gateway resets
* @param path, origin, mode, fallback string, version int, packageName string
* @return string
**/
func PushStatic(path, origin, mode, fallback string, version int, packageName string) string {
	prefix := strings.TrimSuffix(path, "/")
	resolve := strings.TrimSuffix(origin, "/") + "/*"
	id := StaticId(prefix)
	mu.Lock()
	created := initRouter(packageName)
	route := et.Json{
		"_id":          id,
		"id":           id,
		"kind":         "static",
		"method":       GET,
		"path":         prefix + "/*",
		"resolve":      resolve,
		"mode":         mode,
		"fallback":     fallback,
		"version":      version,
		"package_name": packageName,
	}
	router.Routes[id] = route
	mu.Unlock()
	if created {
		markDedicated(packageName)
	}

	event.Publish(APIGATEWAY_SET_ROUTER, route)
	return id
}

/**
* RemoveApiGateway: Quits the route from the gateway; in a dedicated instance only its tenant's destination
* @param id string
**/
func RemoveApiGateway(id string) {
	mu.Lock()
	if router == nil {
		mu.Unlock()
		return
	}

	delete(router.Routes, id)
	mu.Unlock()
	data := et.Json{"id": id}
	if tenant := TenantId(); tenant != "" {
		data["tenant"] = tenant
	}
	event.Publish(APIGATEWAY_REMOVE_ROUTER, data)
	event.Publish(APIGATEWAY_DELETE_RESOLVE, data)
}

/**
* GetRoutes: A copy of the routes published to the gateway
* @return map[string]et.Json
**/
func GetRoutes() map[string]et.Json {
	mu.RLock()
	defer mu.RUnlock()

	if router == nil {
		return map[string]et.Json{}
	}

	return maps.Clone(router.Routes)
}

/**
* pushApiGateway: Publishes a Route to the gateway with Host+Path as resolve and TpReplaceHeader.
* @param route Route
**/
func pushApiGateway(route Route) {
	resolve := route.Host + route.Path
	PushApiGateway(route.Method, route.Path, resolve, TpReplaceHeader, route.Header, route.ExcludeHeader, route.Params, route.Body, route.Version, route.PackageName)
}

/**
* Route: A route to mount (Publish, With) and publish to the gateway.
**/
type Route struct {
	Method        string
	Path          string
	Host          string
	Handler       http.HandlerFunc
	Header        et.Json
	ExcludeHeader []string
	Params        et.Json
	Body          et.Json
	Version       int
	PackageName   string
}

/**
* Publish
* @param r *chi.Mux, method string, path string, h http.HandlerFunc, packageName string, packagePath string, host string
* @return *chi.Mux
**/
func Publish(r *chi.Mux, route Route) *chi.Mux {
	switch route.Method {
	case "GET":
		r.Get(route.Path, route.Handler)
	case "POST":
		r.Post(route.Path, route.Handler)
	case "PUT":
		r.Put(route.Path, route.Handler)
	case "PATCH":
		r.Patch(route.Path, route.Handler)
	case "DELETE":
		r.Delete(route.Path, route.Handler)
	case "HEAD":
		r.Head(route.Path, route.Handler)
	case "OPTIONS":
		r.Options(route.Path, route.Handler)
	case "HandlerFunc":
		r.HandleFunc(route.Path, route.Handler)
	}

	pushApiGateway(route)
	return r
}

/**
* With
* @param r *chi.Mux, method string, path string, middlewares []func(http.Handler) http.Handler, h http.HandlerFunc, packageName string, packagePath string, host string
* @return *chi.Mux
**/
func With(r *chi.Mux, route Route, middlewares []func(http.Handler) http.Handler) *chi.Mux {
	switch route.Method {
	case "GET":
		r.With(middlewares...).Get(route.Path, route.Handler)
	case "POST":
		r.With(middlewares...).Post(route.Path, route.Handler)
	case "PUT":
		r.With(middlewares...).Put(route.Path, route.Handler)
	case "PATCH":
		r.With(middlewares...).Patch(route.Path, route.Handler)
	case "DELETE":
		r.With(middlewares...).Delete(route.Path, route.Handler)
	case "HEAD":
		r.With(middlewares...).Head(route.Path, route.Handler)
	case "OPTIONS":
		r.With(middlewares...).Options(route.Path, route.Handler)
	case "HandlerFunc":
		r.With(middlewares...).HandleFunc(route.Path, route.Handler)
	}

	pushApiGateway(route)
	return r
}
