package frontend

import (
	"testing"

	"github.com/cgalvisleon/et/envar"
)

/**
* TestSessionStoreNeedsRedis: Sessions kept in the cache do not start without REDIS_HOST (never in memory)
**/
func TestSessionStoreNeedsRedis(t *testing.T) {
	envar.Set("REDIS_HOST", "")
	s := &Server{sessions: &sessions{Session: Session{Store: CacheStore()}}}
	s.cfg.NoGateway = true
	if err := s.Listen(); err == nil {
		s.Close()
		t.Fatal("Listen without REDIS_HOST: want an error")
	}
}
