package ettp

import (
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jwt"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/middleware"
	"github.com/cgalvisleon/et/msg"
	"github.com/cgalvisleon/et/router"
)

/**
* Routing by tenant: a route (METHOD:path) has its default destination (Solver.Solver, the shared instance) and, for the
* tenants with a dedicated instance, their own (Solver.Tenants, announced by a service started with TENANT_ID:
* et/router marks its routes with "tenant"). The gateway reads the tenant of the token (jwt.Validate, the validation of
* middleware.Authentication) only to choose: without a token, with an invalid one or without a destination of its own,
* the request goes to the default one. Authorizing is still the service's job. The destinations of the tenants persist
* with the route (Save) and come back after a reset because the dedicated instances publish their routes again.
**/

// tenantOf: the tenant of the token of a request (tokenTenant); the tests change it
var tenantOf = tokenTenant

/**
* tokenTenant: The tenant of the bearer token of the request; empty without a token or with an invalid one
* @param r *http.Request
* @return string
**/
func tokenTenant(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return ""
	}

	clm, err := jwt.Validate(token)
	if err != nil || clm == nil {
		return ""
	}

	return clm.TenantID
}

/**
* SetTenantRouter: The destination of a tenant on a route (the route of its dedicated instance): if the route does not
* exist yet it is created without a default destination (the shared instance sets it when it announces it) and with the
* header policy of this one
* @param tenant, method, path, resolve string, typeHeader int, header et.Json, excludeHeader []string, version int, packageName string, saved bool
* @return *Solver, error
**/
func (s *Server) SetTenantRouter(tenant, method, path, resolve string, typeHeader int, header et.Json, excludeHeader []string, version int, packageName string, saved bool) (*Solver, error) {
	if tenant == "" || resolve == "" {
		return nil, fmt.Errorf(msg.MSG_RESOLVE_NOT_VALID, resolve)
	}

	key := fmt.Sprintf("%s:%s", method, path)
	s.muRoutes.RLock()
	_, exists := s.Solvers[key]
	s.muRoutes.RUnlock()
	if !exists {
		headerMap := make(map[string]string)
		for k, v := range header {
			headerMap[k] = fmt.Sprintf("%v", v)
		}
		if _, err := s.setSolver(TpApiRest, method, path, "", TpHeader(typeHeader), headerMap, excludeHeader, version, packageName, false); err != nil {
			return nil, err
		}
	}

	s.muRoutes.Lock()
	result, ok := s.Solvers[key]
	if !ok {
		s.muRoutes.Unlock()
		return nil, fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, key)
	}
	tenants := maps.Clone(result.Tenants)
	if tenants == nil {
		tenants = map[string]string{}
	}
	tenants[tenant] = resolve
	result.Tenants = tenants
	s.tenanted.Store(true)
	s.muRoutes.Unlock()

	logs.Logf(s.Name, "Tenant Method:%s Path:%s Tenant:%s Solver:%s PackageName:%s", method, path, tenant, resolve, packageName)
	if saved {
		s.Save()
	}

	return result, nil
}

/**
* RemoveTenantRouter: Quits the destination of a tenant from a route; a route left without any destination is removed
* @param id, tenant string, saved bool
* @return error
**/
func (s *Server) RemoveTenantRouter(id, tenant string, saved bool) error {
	s.muRoutes.Lock()
	solver, ok := s.Solvers[id]
	if !ok {
		s.muRoutes.Unlock()
		return fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, id)
	}

	tenants := maps.Clone(solver.Tenants)
	delete(tenants, tenant)
	solver.Tenants = tenants
	empty := solver.Solver == "" && len(tenants) == 0
	s.muRoutes.Unlock()

	if empty {
		return s.RemoveRouterById(id, saved)
	}

	if saved {
		s.Save()
	}
	return nil
}

/**
* RemoveSharedRouter: Quits the shared destination of a route; a route with destinations of tenants stays with them
* @param id string, saved bool
* @return error
**/
func (s *Server) RemoveSharedRouter(id string, saved bool) error {
	s.muRoutes.Lock()
	solver, ok := s.Solvers[id]
	if !ok {
		s.muRoutes.Unlock()
		return fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, id)
	}
	kept := len(solver.Tenants) > 0
	if kept {
		solver.Solver = ""
	}
	s.muRoutes.Unlock()

	if !kept {
		return s.RemoveRouterById(id, saved)
	}

	if saved {
		s.Save()
	}
	return nil
}

/**
* removeTenant: Quits the destinations of a tenant from every route of a package; the ids it changed
* @param packageName, tenant string
* @return []string, error
**/
func (s *Server) removeTenant(packageName, tenant string) ([]string, error) {
	s.muRoutes.RLock()
	pkg, ok := s.Packages[packageName]
	ids := []string{}
	if ok {
		for id := range pkg.Routes {
			if solver, exists := s.Solvers[id]; exists && solver.Tenants[tenant] != "" {
				ids = append(ids, id)
			}
		}
	}
	s.muRoutes.RUnlock()
	if !ok {
		return nil, fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, packageName)
	}

	for _, id := range ids {
		if err := s.RemoveTenantRouter(id, tenant, false); err != nil {
			return nil, err
		}
	}
	s.Save()
	return ids, nil
}

/**
* deletePackageTenant: DELETE <parent>/packages/{name}/tenants/{tenant}: the tenant no longer has a dedicated instance of
* the package: its requests go back to the shared one (also in the other replicas) and the mark of et/router is removed,
* so the shared instances take it back
* @params w http.ResponseWriter, r *http.Request
**/
func (s *Server) deletePackageTenant(w http.ResponseWriter, r *http.Request) {
	metric := middleware.GetMetrics(r)

	name := r.PathValue("name")
	tenant := r.PathValue("tenant")
	ids, err := s.removeTenant(name, tenant)
	if err != nil {
		metric.HTTPError(w, r, http.StatusNotFound, err.Error())
		return
	}

	if err := router.ReleaseDedicated(name, tenant); err != nil {
		metric.HTTPError(w, r, http.StatusInternalServerError, err.Error())
		return
	}

	// The other replicas quit the same destinations (eventRemoveRouterById with tenant)
	for _, id := range ids {
		s.publishRemove(id, tenant)
	}

	metric.ITEM(w, r, http.StatusOK, et.Item{
		Ok: true,
		Result: et.Json{
			"message": MSG_TENANT_RELEASED,
			"package": name,
			"tenant":  tenant,
			"routes":  len(ids),
		},
	})
}
