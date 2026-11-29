package router

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/jrpc"
	"github.com/cgalvisleon/et/logs"
)

/**
* Dedicated instances (routing by tenant, ettp/v2): a process started with TENANT_ID is the dedicated instance of that
* tenant for its package. Its routes are announced to the gateway marked with the tenant ("tenant" in the route), so the
* gateway sends the requests whose token carries that tenant to it and the rest to the shared instance (the route
* without a tenant). The first route it publishes also registers it in the cache (hash apigateway:dedicated:<package>,
* tenant → since) and publishes APIGATEWAY_SET_DEDICATED, so the shared instances of the package leave that tenant to
* it (Dedicated, OnDedicated). The mark stays while the instance is down (scaled to zero): ReleaseDedicated (the
* gateway's DELETE <parent>/packages/{name}/tenants/{tenant}) removes it.
**/

// APIGATEWAY_SET_DEDICATED: a tenant got (dedicated true) or lost (false) a dedicated instance of a package:
// {package_name, tenant_id, dedicated}
const APIGATEWAY_SET_DEDICATED = "event:apigateway:set:dedicated"

// tenantId: the TENANT_ID of the environment, read once
var tenantId = sync.OnceValue(func() string {
	return strings.TrimSpace(envar.GetStr("TENANT_ID", ""))
})

/**
* TenantId: The tenant this process serves alone (TENANT_ID of the environment); empty for a shared instance
* @return string
**/
func TenantId() string {
	return tenantId()
}

/**
* ServiceName: The package whose routes this process publishes (the name of its first route); empty before any
* @return string
**/
func ServiceName() string {
	mu.RLock()
	defer mu.RUnlock()

	if router == nil {
		return ""
	}
	return router.Name
}

/**
* dedicatedKey: The cache hash of the dedicated tenants of a package
* @param packageName string
* @return string
**/
func dedicatedKey(packageName string) string {
	return "apigateway:dedicated:" + packageName
}

/**
* markDedicated: Registers this process as the dedicated instance of its tenant for the package (TENANT_ID); nothing in
* a shared instance. A failure only goes to the log: the routes are announced anyway
* @param packageName string
**/
func markDedicated(packageName string) {
	tenant := TenantId()
	if tenant == "" || packageName == "" {
		return
	}

	if err := cache.CollectionPut(dedicatedKey(packageName), tenant, time.Now().UTC().Format(time.RFC3339)); err != nil {
		logs.Alert(err)
	}
	event.Publish(APIGATEWAY_SET_DEDICATED, et.Json{"package_name": packageName, "tenant_id": tenant, "dedicated": true})
}

/**
* Dedicated: The tenants with a dedicated instance of the package, sorted
* @param packageName string
* @return []string, error
**/
func Dedicated(packageName string) ([]string, error) {
	items, err := cache.CollectionGet(dedicatedKey(packageName))
	if err != nil {
		return []string{}, err
	}

	result := make([]string, 0, len(items))
	for tenant := range items {
		result = append(result, tenant)
	}
	slices.Sort(result)
	return result, nil
}

/**
* ReleaseDedicated: The tenant no longer has a dedicated instance of the package: removes the mark (also its RPC address,
* jrpc.Release) and tells the shared instances (they take the tenant back)
* @param packageName, tenant string
* @return error
**/
func ReleaseDedicated(packageName, tenant string) error {
	if err := cache.CollectionDelete(dedicatedKey(packageName), tenant); err != nil {
		return err
	}
	if err := jrpc.Release(packageName, tenant); err != nil {
		return err
	}

	return event.Publish(APIGATEWAY_SET_DEDICATED, et.Json{"package_name": packageName, "tenant_id": tenant, "dedicated": false})
}

/**
* OnDedicated: Runs fn each time a tenant gets or loses a dedicated instance of a package (APIGATEWAY_SET_DEDICATED);
* under its own key, once per process. Without events it does nothing
* @param fn func(packageName, tenant string, dedicated bool)
* @return error
**/
func OnDedicated(fn func(packageName, tenant string, dedicated bool)) error {
	if !event.IsLoad() {
		return nil
	}

	return event.SubscribeWith("router:dedicated", APIGATEWAY_SET_DEDICATED, func(m event.Message) {
		fn(m.Data.Str("package_name"), m.Data.Str("tenant_id"), m.Data.Bool("dedicated"))
	})
}
