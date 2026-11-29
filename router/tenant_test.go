package router

import "testing"

/**
* TestPushApiGatewayTenant: in a dedicated instance (TENANT_ID) the published routes carry its tenant, in a shared one
* they do not
**/
func TestPushApiGatewayTenant(t *testing.T) {
	previous := tenantId
	t.Cleanup(func() { tenantId = previous })

	for _, tenant := range []string{"acme", ""} {
		tenantId = func() string { return tenant }
		PushApiGateway(GET, "/api/eam/tenant-test", "http://eam:3512/api/eam/tenant-test", TpReplaceHeader, nil, nil, nil, nil, 1, "eam")
		route := GetRoutes()["GET:/api/eam/tenant-test"]
		if got := route.Str("tenant"); got != tenant {
			t.Errorf("tenant %q, want %q", got, tenant)
		}
	}
	RemoveApiGateway("GET:/api/eam/tenant-test")
}
