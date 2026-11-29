package jrpc

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/logs"
)

/**
* RPC by tenant (routing by tenant, like ettp/v2 for HTTP): the dedicated instance of a tenant (router.MountRpc with
* TENANT_ID) announces its RPC address in the cache hash jrpc:dedicated:<package> (tenant → host:port). A call whose
* args carry a tenant_id goes to the dedicated instance of that tenant for the package that serves the method
* (Solver.Package); without one, to the solver (the shared instance). If the dedicated instance does not answer (down,
* scaled to zero: RPC does not wake it) the call goes to the shared one. The mark stays until Release (the gateway's
* DELETE <parent>/packages/{name}/tenants/{tenant} through router.ReleaseDedicated).
**/

// tenant: the tenant this process announced as its own (Announce); empty in a shared instance. Guarded by mu
var tenant string

// findDedicated: the RPC address of the dedicated instance of a tenant for a package; the tests replace it
var findDedicated = func(packageName, tenantId string) (string, bool) {
	if !cache.IsLoad() {
		return "", false
	}

	address, ok, err := cache.CollectionFind(dedicatedKey(packageName), tenantId)
	if err != nil {
		logs.Alert(err)
		return "", false
	}
	return address, ok && address != ""
}

/**
* dedicatedKey: The cache hash of the RPC addresses of the dedicated instances of a package
* @param packageName string
* @return string
**/
func dedicatedKey(packageName string) string {
	return "jrpc:dedicated:" + packageName
}

/**
* hostOf: The host of an address without its scheme (HOST is the http://name of the service; net/rpc dials name)
* @param host string
* @return string
**/
func hostOf(host string) string {
	if _, rest, found := strings.Cut(host, "://"); found {
		host = rest
	}
	return strings.TrimSuffix(host, "/")
}

/**
* Announce: This process is the dedicated instance of tenantId for its package (mounted with Mount): its RPC address goes
* to the cache (jrpc:dedicated:<package>) so the calls with that tenant_id come here, and Methods lists the tenant
* @param tenantId string
* @return error
**/
func Announce(tenantId string) error {
	mu.Lock()
	current := pkg
	if current != nil {
		tenant = tenantId
	}
	mu.Unlock()

	if current == nil {
		return ErrorPackageNotMounted
	}

	address := fmt.Sprintf("%s:%d", current.Host, current.Port)
	return cache.CollectionPut(dedicatedKey(current.Name), tenantId, address)
}

/**
* Release: The tenant no longer has a dedicated instance of the package: its calls go to the shared one
* @param packageName, tenantId string
* @return error
**/
func Release(packageName, tenantId string) error {
	return cache.CollectionDelete(dedicatedKey(packageName), tenantId)
}

/**
* tenantOf: The tenant_id of the args of a call (an et.Json or a map); empty for other args
* @param args any
* @return string
**/
func tenantOf(args any) string {
	switch value := args.(type) {
	case et.Json:
		return value.Str("tenant_id")
	case map[string]any:
		return et.Json(value).Str("tenant_id")
	case *et.Json:
		if value != nil {
			return value.Str("tenant_id")
		}
	}
	return ""
}

/**
* addressOf: Splits host:port
* @param address string
* @return string, int, error
**/
func addressOf(address string) (string, int, error) {
	index := strings.LastIndex(address, ":")
	if index < 0 {
		return "", 0, fmt.Errorf("invalid rpc address %q", address)
	}

	port, err := strconv.Atoi(address[index+1:])
	if err != nil {
		return "", 0, fmt.Errorf("invalid rpc address %q", address)
	}
	return address[:index], port, nil
}

/**
* callTo: Calls the method where it is served for the tenant of args: the dedicated instance of the tenant when it has
* one and answers, else the solver's (the shared instance)
* @param method string, args any, reply any
* @return error
**/
func callTo(method string, args any, reply any) error {
	solver, err := GetSolver(method)
	if err != nil {
		return err
	}

	if tenantId := tenantOf(args); tenantId != "" && solver.Package != "" {
		if address, ok := findDedicated(solver.Package, tenantId); ok {
			host, port, err := addressOf(address)
			if err != nil {
				return err
			}

			err = call(host, port, method, args, reply)
			if !errors.Is(err, ErrorRpcNotConnected) {
				return err
			}
			logs.Logf("Rpc", "the dedicated instance of %s for %s (%s) does not answer: %s goes to the shared one", solver.Package, tenantId, address, method)
		}
	}

	return call(solver.Host, solver.Port, method, args, reply)
}
