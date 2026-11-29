package ettp

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

/**
* withTenantHeader: The tenant of a request read from X-Test-Tenant instead of its token, during the test
* @param t *testing.T
**/
func withTenantHeader(t *testing.T) {
	previous := tenantOf
	tenantOf = func(r *http.Request) string { return r.Header.Get("X-Test-Tenant") }
	t.Cleanup(func() { tenantOf = previous })
}

/**
* resolve: The resolver of GET path for the tenant
* @param t *testing.T, s *Server, path, tenant string
* @return *Resolver
**/
func resolve(t *testing.T, s *Server, path, tenant string) *Resolver {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if tenant != "" {
		r.Header.Set("X-Test-Tenant", tenant)
	}
	result, err := s.FindResolver(r)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

/**
* TestTenantRouting: a tenant with its own destination goes there, the others (and a request without a tenant) to the
* shared one; announcing the shared route again keeps the tenant's destination; quitting it routes the tenant back
**/
func TestTenantRouting(t *testing.T) {
	withTenantHeader(t)
	s := newTestServer(t, &Config{})
	path := "/api/eam/{model}/query"
	if _, err := s.SetRouter(GET, path, "http://eam:3512"+path, 2, nil, nil, 1, "eam", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTenantRouter("acme", GET, path, "http://eam-acme:3512"+path, 2, nil, nil, 1, "eam", false); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ tenant, url, chosen string }{
		{"acme", "http://eam-acme:3512/api/eam/assets/query", "acme"},
		{"globex", "http://eam:3512/api/eam/assets/query", ""},
		{"", "http://eam:3512/api/eam/assets/query", ""},
	} {
		got := resolve(t, s, "/api/eam/assets/query", tc.tenant)
		if got.URL != tc.url || got.Tenant != tc.chosen {
			t.Errorf("%q: %s (%q), want %s (%q)", tc.tenant, got.URL, got.Tenant, tc.url, tc.chosen)
		}
	}

	// The shared instance announces the route again (a restart or a reset): the destination of acme stays
	if _, err := s.SetRouter(GET, path, "http://eam2:3512"+path, 2, nil, nil, 1, "eam", false); err != nil {
		t.Fatal(err)
	}
	if got := resolve(t, s, "/api/eam/assets/query", "acme"); got.URL != "http://eam-acme:3512/api/eam/assets/query" {
		t.Errorf("after the shared one again: %s", got.URL)
	}

	if err := s.RemoveTenantRouter("GET:"+path, "acme", false); err != nil {
		t.Fatal(err)
	}
	if got := resolve(t, s, "/api/eam/assets/query", "acme"); got.URL != "http://eam2:3512/api/eam/assets/query" || got.Tenant != "" {
		t.Errorf("after quitting acme: %s (%q)", got.URL, got.Tenant)
	}
}

/**
* TestTenantOnlyRoute: a route only a dedicated instance announced has no shared destination (the others get an empty
* URL: 404) and goes away with its last tenant
**/
func TestTenantOnlyRoute(t *testing.T) {
	withTenantHeader(t)
	s := newTestServer(t, &Config{})
	path := "/api/engine/hooks/orders"
	if _, err := s.SetTenantRouter("acme", POST, path, "http://engine-acme:3508"+path, 2, nil, nil, 1, "engine", false); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest(http.MethodPost, path, nil)
	r.Header.Set("X-Test-Tenant", "globex")
	if got, err := s.FindResolver(r); err != nil || got.URL != "" {
		t.Fatalf("globex: %v %v", got, err)
	}

	if err := s.RemoveTenantRouter("POST:"+path, "acme", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Solvers["POST:"+path]; ok {
		t.Error("the route stayed without destinations")
	}
}

/**
* TestTenantMetrics: the usage of a route counts apart the requests sent to each tenant's destination
**/
func TestTenantMetrics(t *testing.T) {
	m := newMetrics()
	r := httptest.NewRequest(http.MethodGet, "/api/eam/x", nil)
	shared := &Resolver{Path: "/api/eam/x", packageName: "eam"}
	own := &Resolver{Path: "/api/eam/x", packageName: "eam", Tenant: "acme"}
	m.record(shared, r, 200, time.Now(), false)
	m.record(own, r, 200, time.Now(), false)
	m.record(own, r, 200, time.Now(), false)

	usage := m.route(shared, http.MethodGet, false).toJson()
	if usage.Int("requests") != 3 {
		t.Errorf("requests %d, want 3", usage.Int("requests"))
	}
	tenants, _ := usage["tenants"].(map[string]int64)
	if tenants["acme"] != 2 {
		t.Errorf("tenants %v, want acme 2", usage["tenants"])
	}
}

/**
* TestRemoveShared: the shared instance quitting a route keeps the destinations of the tenants; without them the route goes
**/
func TestRemoveShared(t *testing.T) {
	withTenantHeader(t)
	s := newTestServer(t, &Config{})
	path := "/api/engine/hooks/orders"
	s.SetRouter(POST, path, "http://engine:3508"+path, 2, nil, nil, 1, "engine", false)
	s.SetTenantRouter("acme", POST, path, "http://engine-acme:3508"+path, 2, nil, nil, 1, "engine", false)
	if err := s.RemoveSharedRouter("POST:"+path, false); err != nil {
		t.Fatal(err)
	}
	solver, ok := s.Solvers["POST:"+path]
	if !ok || solver.Solver != "" || solver.Tenants["acme"] == "" {
		t.Fatalf("after quitting the shared one: %v", solver)
	}

	s.SetRouter(GET, "/api/eam/x", "http://eam:3512/api/eam/x", 2, nil, nil, 1, "eam", false)
	if err := s.RemoveSharedRouter("GET:/api/eam/x", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Solvers["GET:/api/eam/x"]; ok {
		t.Error("a route without tenants stayed")
	}
}
