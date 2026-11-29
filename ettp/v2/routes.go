package ettp

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/jwt"
	"github.com/cgalvisleon/et/middleware"
	"github.com/cgalvisleon/et/response"
	"github.com/cgalvisleon/et/router"
	"github.com/cgalvisleon/et/timezone"
)

/**
* basicRoutes
**/
func (s *Server) basicRoutes() error {
	s.Public(GET, "/version", s.getVersion, s.Name)
	s.Public(GET, "/health", s.getHealth, s.Name)
	s.Public(GET, "/test/{id}/{test}", s.getTest, s.Name)
	s.Private(GET, "/reset", s.reset, s.Name)
	// Develop Token
	production := envar.GetBool("PRODUCTION", true)
	if !production {
		s.Public(GET, "/tokens/develop", s.handlerDevToken, s.Name)
	}
	// Events
	s.Private(POST, "/events", event.HttpEventPublish, s.Name)
	// Routes
	s.Private(GET, "/routes", s.getRouter, s.Name)
	s.Private(POST, "/routes", s.upsetRouter, s.Name)
	s.Private(DELETE, "/routes/{id}", s.deleteRouteById, s.Name)
	// Packages
	s.Private(GET, "/packages", s.getPackages, s.Name)
	s.Private(DELETE, "/packages/{name}", s.deletePackage, s.Name)
	s.Private(DELETE, "/packages/{name}/tenants/{tenant}", s.deletePackageTenant, s.Name)
	// Cache
	s.Private(GET, "/cache", s.listCache, s.Name)
	s.Private(GET, "/cache/{key}", s.getCache, s.Name)
	s.Private(DELETE, "/cache", s.emptyCache, s.Name)
	// Metrics (metrics.go)
	s.Private(GET, "/metrics", s.getMetrics, s.Name)
	s.Private(DELETE, "/metrics", s.resetMetrics, s.Name)

	return nil
}

/**
* getVersion
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) getVersion(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	company := envar.GetStr("COMPANY", "")
	web := envar.GetStr("WEB", "")
	help := envar.GetStr("HELP", "")
	result := et.Json{
		"created_at": timezone.Format(s.CreatedAt, timezone.RFC3339),
		"version":    s.Version,
		"service":    s.Name,
		"host":       s.Host,
		"company":    company,
		"web":        web,
		"help":       help,
	}

	metric.JSON(w, r, http.StatusOK, result)
}

/**
* getHealth: 200 when the cache and the events are connected (the gateway routes and syncs its replicas with them), 503
* if not; for the health checks of Docker or Kubernetes
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) getHealth(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	cacheOk := cache.HealthCheck()
	eventsOk := event.HealthCheck()
	status := http.StatusOK
	if !cacheOk || !eventsOk {
		status = http.StatusServiceUnavailable
	}

	metric.JSON(w, r, status, et.Json{
		"ok":      status == http.StatusOK,
		"service": s.Name,
		"version": s.Version,
		"cache":   cacheOk,
		"events":  eventsOk,
	})
}

/**
* getTest
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) getTest(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)
	id := r.PathValue("id")
	test := r.PathValue("test")

	result := et.Json{
		"created_at": s.CreatedAt.Format("02/01/2006 3:04:05 PM"),
		"id":         id,
		"test":       test,
	}

	metric.JSON(w, r, http.StatusOK, result)
}

/**
* handlerDevToken
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) handlerDevToken(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	production := envar.GetBool("PRODUCTION", true)
	if production {
		return
	}

	body, err := response.GetBody(r)
	if err != nil {
		return
	}

	app := "develop"
	device := "apirest"
	userId := "dev:user"
	name := "Test User"
	duration := 1 * time.Hour
	tenantId := body.Str("tenant_id")

	token := ""

	if tenantId == "" {
		token, err = jwt.NewToken(app, device, userId, name, et.Json{}, duration)
		if err != nil {
			event.ErrorMessage(tenantId, err.Error(), "handlerDevToken", "NewToken")
			return
		}
	} else {
		roleId := body.Str("role_id")

		token, err = jwt.NewAuthorization(app, device, userId, name, tenantId, roleId, duration)
		if err != nil {
			event.ErrorMessage(tenantId, err.Error(), "handlerDevToken", "NewAuthorization")
			return
		}
	}

	_, err = jwt.Validate(token)
	if err != nil {
		event.ErrorMessage(tenantId, err.Error(), "handlerDevToken", "Validate")
		return
	}

	metric.JSON(w, r, http.StatusOK, et.Json{
		"token": token,
	})
}

/**
* getRouter
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) getRouter(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	values := r.URL.Query()
	id := values.Get("id")
	if len(id) != 0 {
		s.muRoutes.RLock()
		result, ok := s.Solvers[id]
		s.muRoutes.RUnlock()
		if !ok {
			metric.HTTPError(w, r, http.StatusNotFound, MSG_ROUTE_NOT_FOUND)
			return
		}

		metric.JSON(w, r, http.StatusOK, result.ToJson())
		return
	}

	name := values.Get("name")
	if len(name) != 0 {
		s.muRoutes.RLock()
		result, ok := s.Packages[name]
		s.muRoutes.RUnlock()
		if !ok {
			metric.HTTPError(w, r, http.StatusNotFound, MSG_ROUTE_NOT_FOUND)
			return
		}

		json, err := result.ToJson()
		if err != nil {
			metric.HTTPError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
		metric.JSON(w, r, http.StatusOK, json)
		return
	}

	json := s.ToJson()
	metric.JSON(w, r, http.StatusOK, json)
}

/**
* upsetRouter
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) upsetRouter(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	succeeded := et.Items{Result: []et.Json{}}
	var failed []et.Json
	body, err := response.GetArray(r)
	if err != nil {
		metric.HTTPError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	n := len(body)
	for i := 0; i < n; i++ {
		item := body[i]
		method := item.Str("method")
		path := item.Str("path")
		resolve := item.Str("resolve")
		header := item.Json("header")
		tpHeader := item.Int("tp_header")
		excludeHeader := item.ArrayStr("exclude_header")
		version := item.Int("version")
		packageName := item.Str("package_name")
		var router *Solver
		var err error
		if tenant := item.Str("tenant"); tenant != "" {
			router, err = s.SetTenantRouter(tenant, method, path, resolve, tpHeader, header, excludeHeader, version, packageName, true)
		} else {
			router, err = s.SetRouter(method, path, resolve, tpHeader, header, excludeHeader, version, packageName, true)
		}
		if err != nil {
			failed = append(failed, et.Json{
				"method": method,
				"path":   path,
				"error":  err.Error(),
			})
			continue
		}

		succeeded.Add(router.ToJson())
	}

	if len(failed) > 0 {
		metric.JSON(w, r, http.StatusMultiStatus, et.Json{
			"succeeded": succeeded,
			"failed":    failed,
		})
		return
	}

	metric.ITEMS(w, r, http.StatusOK, succeeded)
}

/**
* deleteRouteById: DELETE <parent>/routes/{id}; with ?tenant=, only that tenant's destination
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) deleteRouteById(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	id := r.PathValue("id")
	tenant := r.URL.Query().Get("tenant")
	var err error
	if tenant != "" {
		err = s.RemoveTenantRouter(id, tenant, true)
	} else {
		err = s.RemoveRouterById(id, true)
	}
	if err != nil {
		metric.HTTPError(w, r, http.StatusNotFound, err.Error())
		return
	}

	s.publishRemove(id, tenant)

	metric.ITEM(w, r, http.StatusOK, et.Item{
		Ok: true,
		Result: et.Json{
			"message": MSG_ROUTE_DELETE,
		}})
}

/**
* publishRemove: Tells the other replicas that the route (or, with tenant, its destination) was removed
* @param id, tenant string
**/
func (s *Server) publishRemove(id, tenant string) {
	rt := et.Json{"id": id}
	if tenant != "" {
		rt["tenant"] = tenant
	}
	event.Publish(router.APIGATEWAY_REMOVE_ROUTER, rt)
	event.Publish(router.APIGATEWAY_DELETE_RESOLVE, rt)
}

/**
* getPackages
* @params w http.ResponseWriter, r *http.Request
**/
func (s *Server) getPackages(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	queryParams := r.URL.Query()
	name := queryParams.Get("name")
	if len(name) == 0 {
		result := et.Items{Result: []et.Json{}}
		s.muRoutes.RLock()
		for _, pkg := range s.Packages {
			json, err := pkg.ToJson()
			if err != nil {
				continue
			}
			result.Add(json)
		}
		s.muRoutes.RUnlock()

		metric.ITEMS(w, r, http.StatusOK, result)
		return
	}

	s.muRoutes.RLock()
	result, ok := s.Packages[name]
	s.muRoutes.RUnlock()
	if !ok {
		metric.HTTPError(w, r, http.StatusNotFound, MSG_ROUTE_NOT_FOUND)
		return
	}

	json, err := result.ToJson()
	if err != nil {
		metric.HTTPError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	metric.JSON(w, r, http.StatusOK, json)
}

/**
* deletePackage
* @params w http.ResponseWriter, r *http.Request
**/
func (s *Server) deletePackage(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	name := r.PathValue("name")

	s.muRoutes.Lock()
	result, ok := s.Packages[name]
	if !ok {
		s.muRoutes.Unlock()
		metric.HTTPError(w, r, http.StatusNotFound, MSG_ROUTE_NOT_FOUND)
		return
	}
	for id := range result.Routes {
		if solver, ok := s.Solvers[id]; ok {
			if router, ok := s.router[solver.Method]; ok {
				router.delete(solver.Path)
			}
		}
		delete(s.Solvers, id)
	}
	delete(s.Packages, name)
	s.muRoutes.Unlock()

	s.Save()

	metric.ITEM(w, r, http.StatusOK, et.Item{
		Ok: true,
		Result: et.Json{
			"message": MSG_PACKAGE_DELETE,
		},
	})
}

/**
* reset
* @params w http.ResponseWriter
* @params r *http.Request
*
 */
func (s *Server) reset(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	s.Reset()

	for _, pk := range s.Packages {
		channel := fmt.Sprintf(`%s:%s`, router.APIGATEWAY_RESET_ROUTER, pk.Name)
		event.Publish(channel, et.Json{})
		channel = fmt.Sprintf(`%s:%s`, router.APIGATEWAY_RESET, pk.Name)
		event.Publish(channel, et.Json{})
	}

	metric.ITEM(w, r, http.StatusOK, et.Item{
		Ok: true,
		Result: et.Json{
			"message": MSG_RESET_ROUTES,
		},
	})
}

/**
* handlerCache
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) listCache(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	queryParams := r.URL.Query()
	search := queryParams.Get("search")
	page, err := strconv.Atoi(queryParams.Get("page"))
	if err != nil {
		page = 1
	}
	rows, err := strconv.Atoi(queryParams.Get("rows"))
	if err != nil {
		rows = 30
	}

	result, err := cache.AllCache(search, page, rows)
	if err != nil {
		metric.HTTPError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	metric.JSON(w, r, http.StatusOK, result)
}

/**
* emptyCache
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) emptyCache(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	queryParams := r.URL.Query()
	match := queryParams.Get("match")
	err := cache.Empty(match)
	if err != nil {
		metric.HTTPError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	metric.JSON(w, r, http.StatusOK, et.Json{"message": "Cache empty"})
}

/**
* getCache
* @params w http.ResponseWriter
* @params r *http.Request
**/
func (s *Server) getCache(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	key := r.PathValue("key")
	result, exists, err := cache.Get(key, "")
	if err != nil {
		metric.HTTPError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	metric.JSON(w, r, http.StatusOK, et.Item{
		Ok: exists,
		Result: et.Json{
			"key":   key,
			"value": result,
		},
	})
}

/**
* getMetrics: The usage of the gateway in this replica (metrics.go), with the host and the version
* @params w http.ResponseWriter, r *http.Request
**/
func (s *Server) getMetrics(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	result := s.metrics.ToJson()
	result["service"] = s.Name
	result["host"] = s.Host
	result["version"] = s.Version
	metric.JSON(w, r, http.StatusOK, result)
}

/**
* resetMetrics: Starts the usage of this replica over
* @params w http.ResponseWriter, r *http.Request
**/
func (s *Server) resetMetrics(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	s.metrics.Reset()
	metric.JSON(w, r, http.StatusOK, et.Json{"message": MSG_METRICS_RESET})
}
