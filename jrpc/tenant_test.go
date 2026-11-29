package jrpc

import (
	"fmt"
	"net"
	"net/rpc"
	"testing"

	"github.com/cgalvisleon/et/et"
)

// Instance answers who served the call (the shared or a dedicated instance of a tenant)
type Instance struct{ name string }

func (s *Instance) Who(args et.Json, reply *et.Json) error {
	*reply = et.Json{"served_by": s.name, "tenant_id": args.Str("tenant_id")}
	return nil
}

// serveInstance: an RPC server of its own (not the package one) with the method Instance.Who answered as name
func serveInstance(t *testing.T, name string) int {
	t.Helper()
	server := rpc.NewServer()
	if err := server.Register(&Instance{name: name}); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go server.Accept(l)
	return l.Addr().(*net.TCPAddr).Port
}

// TestCallByTenant: a call with the tenant_id of a tenant with a dedicated instance goes to it; another tenant, no
// tenant or a solver without package go to the shared one; a dedicated instance that does not answer falls back to it
func TestCallByTenant(t *testing.T) {
	savedPkg, savedFind := pkg, findDedicated
	pkg = nil
	defer func() { pkg = savedPkg; findDedicated = savedFind; SetResolver(nil) }()

	shared := serveInstance(t, "shared")
	dedicated := serveInstance(t, "dedicated")
	closed := freePort(t)

	withPackage := true
	SetResolver(func(method string) (*Solver, error) {
		solver := &Solver{Host: "127.0.0.1", Port: shared}
		if withPackage {
			solver.Package = "eam"
		}
		return solver, nil
	})
	findDedicated = func(packageName, tenantId string) (string, bool) {
		switch {
		case packageName == "eam" && tenantId == "tenant:acme":
			return fmt.Sprintf("127.0.0.1:%d", dedicated), true
		case packageName == "eam" && tenantId == "tenant:down":
			return fmt.Sprintf("127.0.0.1:%d", closed), true
		}
		return "", false
	}

	cases := []struct {
		name string
		args et.Json
		want string
	}{
		{"dedicated tenant", et.Json{"tenant_id": "tenant:acme"}, "dedicated"},
		{"tenant without dedicated", et.Json{"tenant_id": "tenant:other"}, "shared"},
		{"no tenant", et.Json{}, "shared"},
		{"dedicated down", et.Json{"tenant_id": "tenant:down"}, "shared"},
	}
	for _, tc := range cases {
		reply, err := CallJson("Instance.Who", tc.args)
		if err != nil || reply.Str("served_by") != tc.want {
			t.Fatalf("%s: CallJson = %v, %v; want %s", tc.name, reply, err, tc.want)
		}
	}

	withPackage = false
	if reply, err := CallJson("Instance.Who", et.Json{"tenant_id": "tenant:acme"}); err != nil || reply.Str("served_by") != "shared" {
		t.Fatalf("without package: CallJson = %v, %v", reply, err)
	}
}

// TestHostOf: the announced RPC host has no scheme (HOST is http://name)
func TestHostOf(t *testing.T) {
	for in, want := range map[string]string{"http://core-studio-eam": "core-studio-eam", "localhost": "localhost", "https://eam/": "eam"} {
		if got := hostOf(in); got != want {
			t.Fatalf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
	if p := newPackage("eam", "http://eam", 4512); p.Add("Eam.New", nil, nil).Package != "eam" || p.Host != "eam" {
		t.Fatalf("package = %+v", p)
	}
}

// TestMethodsTenant: a dedicated instance lists its tenant in its methods
func TestMethodsTenant(t *testing.T) {
	savedPkg := pkg
	pkg = newPackage("eam", "eam-host", 4512)
	tenant = "tenant:acme"
	defer func() { pkg = savedPkg; tenant = "" }()

	pkg.Add("Eam.New", []string{"et.Json"}, []string{"error"})
	if methods := Methods(); len(methods) != 1 || methods[0].Str("tenant") != "tenant:acme" {
		t.Fatalf("Methods = %v", methods)
	}
}

// TestTenantOf: the tenant_id of the args of a call
func TestTenantOf(t *testing.T) {
	if tenantOf(et.Json{"tenant_id": "a"}) != "a" || tenantOf(map[string]any{"tenant_id": "b"}) != "b" || tenantOf("x") != "" || tenantOf(nil) != "" {
		t.Fatal("tenantOf")
	}
	if host, port, err := addressOf("core-studio-eam-acme:4512"); err != nil || host != "core-studio-eam-acme" || port != 4512 {
		t.Fatalf("addressOf = %s %d %v", host, port, err)
	}
}
