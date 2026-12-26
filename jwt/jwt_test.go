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
