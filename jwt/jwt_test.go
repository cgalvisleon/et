package jwt

import (
	"testing"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
)

// TestRenewToken checks that a stored token is renewed with its tenant, role and payload, and a deleted one gives an error (before, a panic).
func TestRenewToken(t *testing.T) {
	envar.Set("REDIS_HOST", "")
	envar.Set("SECRET", "test")
	token, err := NewAuthorizationWith("app", "device", "user", "Ana", "tenant", "role", et.Json{"a": "b"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	renewed, err := RenewToken(token, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	clm, err := Validate(renewed)
	if err != nil || clm == nil {
		t.Fatalf("renewed: %v, %v", clm, err)
	}
	if clm.UserID != "user" || clm.Name != "Ana" || clm.TenantID != "tenant" || clm.RoleID != "role" || clm.Payload.Str("a") != "b" {
		t.Errorf("renewed with other data: %+v", clm)
	}

	if err := DeleteTokenByToken(renewed); err != nil {
		t.Fatal(err)
	}
	if got, err := RenewToken(renewed, time.Minute); err == nil || got != "" {
		t.Fatalf("deleted: %q, %v", got, err)
	}
}

// TestValidateReplacedToken checks that a replaced token is rejected without ending the session of the newer one.
func TestValidateReplacedToken(t *testing.T) {
	envar.Set("REDIS_HOST", "")
	envar.Set("SECRET", "test")
	old, err := NewAuthorizationWith("app", "device", "replaced", "Ana", "tenant", "old", et.Json{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	current, err := NewAuthorizationWith("app", "device", "replaced", "Ana", "tenant", "new", et.Json{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	if clm, err := Validate(old); err == nil || clm != nil {
		t.Fatalf("replaced token accepted: %v, %v", clm, err)
	}
	clm, err := Validate(current)
	if err != nil || clm == nil || clm.RoleID != "new" {
		t.Fatalf("current token: %v, %v", clm, err)
	}
}
