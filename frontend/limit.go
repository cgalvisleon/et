package frontend

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/logs"
)

/**
* Limit: How many requests of a group an IP makes in a window
**/
type Limit struct {
	Requests int
	Window   time.Duration
}

/**
* Limiter: Counts the requests of a key in a fixed window; Allow says if one more fits
**/
type Limiter interface {
	Allow(key string, max int, window time.Duration) bool
}

/**
* remoteAddr: The IP of the client. Behind the proxies r.RemoteAddr is the last proxy (the same for every user), so it
* comes from X-Forwarded-For counted from the right: each trusted proxy appends the IP it saw and what the client sends
* stays on the left, so the header cannot be forged to skip the limits. hops is how many proxies of ours append to it
* (the ettp gateway does not: only the ingress in front of it); it is read only when the connection comes from a private
* or loopback IP (a proxy); hops 0, never
* @param r *http.Request, hops int
* @return string
**/
func remoteAddr(r *http.Request, hops int) string {
	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(peer); err == nil {
		peer = host
	}

	peerIP := net.ParseIP(peer)
	if hops < 1 || peerIP == nil || !(peerIP.IsPrivate() || peerIP.IsLoopback()) {
		return peer
	}

	var forwarded []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		for _, ip := range strings.Split(h, ",") {
			if ip = strings.TrimSpace(ip); ip != "" {
				forwarded = append(forwarded, ip)
			}
		}
	}

	if len(forwarded) >= hops {
		if ip := net.ParseIP(forwarded[len(forwarded)-hops]); ip != nil {
			return ip.String()
		}
	}

	return peer
}

/**
* memoryLimiter: Fixed windows in the process (one replica); the expired ones are swept every minute
**/
type memoryLimiter struct {
	mu      sync.Mutex
	windows map[string]*window
	swept   time.Time
}

type window struct {
	count int
	reset time.Time
}

/**
* MemoryLimiter: A limiter in the memory of the process (the default; with several replicas each one counts its own)
* @return Limiter
**/
func MemoryLimiter() Limiter {
	return &memoryLimiter{windows: map[string]*window{}}
}

/**
* Allow: One more request of the key fits in its window
* @param key string, max int, period time.Duration
* @return bool
**/
func (l *memoryLimiter) Allow(key string, max int, period time.Duration) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.swept) > time.Minute {
		for k, w := range l.windows {
			if now.After(w.reset) {
				delete(l.windows, k)
			}
		}
		l.swept = now
	}

	w, ok := l.windows[key]
	if !ok || now.After(w.reset) {
		w = &window{reset: now.Add(period)}
		l.windows[key] = w
	}
	w.count++
	return w.count <= max
}

/**
* cacheLimiter: Fixed windows in et's cache (Redis: shared by the replicas)
**/
type cacheLimiter struct{}

/**
* CacheLimiter: A limiter over et/cache (cache.Load first); without the cache it lets the request pass and logs it
* @return Limiter
**/
func CacheLimiter() Limiter {
	return cacheLimiter{}
}

/**
* Allow: One more request of the key fits in its window
* @param key string, max int, period time.Duration
* @return bool
**/
func (cacheLimiter) Allow(key string, max int, period time.Duration) bool {
	count := cache.Incr("frontend:limit:"+key, period)
	if count == 0 {
		logs.Alertm("frontend: the limiter has no cache, the request passes")
		return true
	}

	return count <= int64(max)
}
