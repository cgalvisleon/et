package ettp

import (
	"maps"
	"math"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/cgalvisleon/et/et"
)

/**
* Usage metrics of the gateway, in memory and per replica: per route (METHOD:path) the requests, the count by status
* class, the latency (average, approximate p95 from a fixed histogram, max), the last request and the last error; the
* totals of the gateway and a window of the last 60 minutes. The gateway's own routes (its package, s.Name: /metrics,
* /routes…) are counted per route with own = true but stay out of the totals and the window, so polling /metrics does
* not count as use. GET <parent>/metrics reads them and DELETE <parent>/metrics starts over.
*
* History (Server.OnMinute): with a hook, each route also counts the current minute apart and, when the minute ends,
* the hook gets what this replica served in it (MinuteUsage, own routes included and marked); the loop runs in its own
* goroutine, so a slow hook never blocks a request. Close hands the minute in course too. Where it is kept is the
* caller's: ettp keeps no history.
**/

// metricsWindow: minutes kept by the window of the totals
const metricsWindow = 60

// latencyBounds: upper bounds (ms) of the buckets of the latency histogram; one more bucket takes what is above
var latencyBounds = [...]float64{1, 2, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000}

/**
* usage: Counters of a set of requests (a route, a package or the gateway)
**/
type usage struct {
	requests int64
	classes  [5]int64 // 1xx, 2xx, 3xx, 4xx, 5xx
	totalMs  float64
	maxMs    float64
	buckets  [len(latencyBounds) + 1]int64
}

/**
* add: Counts one request with its status and latency
* @param status int, ms float64
**/
func (u *usage) add(status int, ms float64) {
	u.requests++
	if class := status/100 - 1; class >= 0 && class < len(u.classes) {
		u.classes[class]++
	}
	u.totalMs += ms
	u.maxMs = math.Max(u.maxMs, ms)
	idx := sort.SearchFloat64s(latencyBounds[:], ms)
	u.buckets[idx]++
}

/**
* merge: Adds the counters of other
* @param other *usage
**/
func (u *usage) merge(other *usage) {
	u.requests += other.requests
	for i := range u.classes {
		u.classes[i] += other.classes[i]
	}
	u.totalMs += other.totalMs
	u.maxMs = math.Max(u.maxMs, other.maxMs)
	for i := range u.buckets {
		u.buckets[i] += other.buckets[i]
	}
}

/**
* P95: The approximate 95th percentile of a latency histogram (buckets by latencyBounds, as RouteMinute.Buckets): the
* upper bound of the bucket that holds it, capped at maxMs (maxMs when it is in the last bucket). Histograms of several
* minutes or replicas add bucket by bucket, so their p95 is as approximate as the one of a single minute
* @param buckets []int64, maxMs float64
* @return float64
**/
func P95(buckets []int64, maxMs float64) float64 {
	var requests int64
	for _, n := range buckets {
		requests += n
	}
	target := int64(math.Ceil(float64(requests) * 0.95))
	var seen int64
	for i, n := range buckets {
		seen += n
		if seen >= target && i < len(latencyBounds) {
			return math.Min(latencyBounds[i], maxMs)
		}
	}
	return maxMs
}

/**
* p95: The p95 of the counters (P95)
* @return float64
**/
func (u *usage) p95() float64 {
	return P95(u.buckets[:], u.maxMs)
}

/**
* toJson
* @return et.Json
**/
func (u *usage) toJson() et.Json {
	avg := 0.0
	p95 := 0.0
	if u.requests > 0 {
		avg = u.totalMs / float64(u.requests)
		p95 = u.p95()
	}

	return et.Json{
		"requests": u.requests,
		"errors":   u.classes[3] + u.classes[4],
		"status": et.Json{
			"1xx": u.classes[0],
			"2xx": u.classes[1],
			"3xx": u.classes[2],
			"4xx": u.classes[3],
			"5xx": u.classes[4],
		},
		"latency": et.Json{
			"avg_ms": math.Round(avg*100) / 100,
			"p95_ms": math.Round(p95*100) / 100,
			"max_ms": math.Round(u.maxMs*100) / 100,
		},
	}
}

/**
* hit: One request as the metrics keep it (the last one and the last error of a route)
**/
type hit struct {
	At     time.Time `json:"at"`
	Method string    `json:"method"`
	Path   string    `json:"path"`
	Status int       `json:"status"`
	Ms     float64   `json:"ms"`
}

/**
* RouteMinute: What a replica served of one route in one minute (MinuteUsage); Status by class 1xx–5xx and Buckets the
* latency histogram (bounds of P95)
**/
type RouteMinute struct {
	Id       string   `json:"id"`
	Method   string   `json:"method"`
	Path     string   `json:"path"`
	Package  string   `json:"package"`
	Kind     string   `json:"kind"`
	Own      bool     `json:"own"`
	Requests int64    `json:"requests"`
	Status   [5]int64 `json:"status"`
	TotalMs  float64  `json:"total_ms"`
	MaxMs    float64  `json:"max_ms"`
	Buckets  []int64  `json:"buckets"`
}

/**
* MinuteUsage: The routes a replica (Host) served in one minute (Minute, its start in UTC), for the OnMinute hook
**/
type MinuteUsage struct {
	Minute time.Time     `json:"minute"`
	Host   string        `json:"host"`
	Routes []RouteMinute `json:"routes"`
}

/**
* routeUsage: The usage of one route, under its own lock; minute counts the current minute (minuteAt) for the hook and
* tenants the requests sent to the dedicated destination of each tenant (tenant.go; the rest went to the shared one)
**/
type routeUsage struct {
	mu        sync.Mutex
	id        string
	method    string
	path      string
	pkg       string
	kind      TypeRouter
	own       bool
	usage     usage
	last      *hit
	lastError *hit
	minuteAt  int64
	minute    usage
	tenants   map[string]int64
}

/**
* routeMinute: The minute in course of the route as the hook gets it
* @return RouteMinute
**/
func (r *routeUsage) routeMinute() RouteMinute {
	return RouteMinute{
		Id:       r.id,
		Method:   r.method,
		Path:     r.path,
		Package:  r.pkg,
		Kind:     r.kind.String(),
		Own:      r.own,
		Requests: r.minute.requests,
		Status:   r.minute.classes,
		TotalMs:  r.minute.totalMs,
		MaxMs:    r.minute.maxMs,
		Buckets:  slices.Clone(r.minute.buckets[:]),
	}
}

/**
* toJson
* @return et.Json
**/
func (r *routeUsage) toJson() et.Json {
	r.mu.Lock()
	defer r.mu.Unlock()

	result := r.usage.toJson()
	result["id"] = r.id
	result["method"] = r.method
	result["path"] = r.path
	result["package"] = r.pkg
	result["kind"] = r.kind.String()
	result["own"] = r.own
	result["last"] = r.last
	result["last_error"] = r.lastError
	if len(r.tenants) > 0 {
		result["tenants"] = maps.Clone(r.tenants)
	}
	return result
}

/**
* minute: One minute of the window
**/
type minute struct {
	at     int64 // unix minute
	usage  usage
	errors int64
}

/**
* Metrics: The usage of a gateway (see the comment at the top of the file)
**/
type Metrics struct {
	mu        sync.RWMutex // guards routes (the map); each route has its own lock
	routes    map[string]*routeUsage
	muTotals  sync.Mutex // guards since, totals, unmatched and minutes
	since     time.Time
	totals    usage
	unmatched int64
	minutes   [metricsWindow]minute
	onMinute  func(MinuteUsage)       // set before Start (Server.OnMinute)
	host      string                  // the replica, in MinuteUsage
	muClosed  sync.Mutex              // guards closed; taken after a route's lock, never before
	closed    map[int64][]RouteMinute // ended minutes of the routes not handed to the hook yet, by unix minute
	done      chan struct{}
}

/**
* newMetrics
* @return *Metrics
**/
func newMetrics() *Metrics {
	return &Metrics{
		routes: make(map[string]*routeUsage),
		since:  time.Now(),
	}
}

/**
* route: The usage of the route of the resolver, created on its first request
* @param resolver *Resolver, method string, own bool
* @return *routeUsage
**/
func (m *Metrics) route(resolver *Resolver, method string, own bool) *routeUsage {
	id := method + ":" + resolver.Path
	m.mu.RLock()
	result, ok := m.routes[id]
	m.mu.RUnlock()
	if ok {
		return result
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if result, ok = m.routes[id]; ok {
		return result
	}
	result = &routeUsage{id: id, method: method, path: resolver.Path, pkg: resolver.packageName, kind: resolver.Kind, own: own}
	m.routes[id] = result
	return result
}

/**
* record: Counts a request resolved to a route; the gateway's own routes (own) stay out of the totals
* @param resolver *Resolver, r *http.Request, status int, start time.Time, own bool
**/
func (m *Metrics) record(resolver *Resolver, r *http.Request, status int, start time.Time, own bool) {
	now := time.Now()
	ms := float64(now.Sub(start).Microseconds()) / 1000
	if status == 0 {
		status = http.StatusOK
	}
	last := &hit{At: now, Method: r.Method, Path: r.URL.Path, Status: status, Ms: ms}

	at := now.Unix() / 60
	route := m.route(resolver, r.Method, own)
	route.mu.Lock()
	route.usage.add(status, ms)
	if resolver.Tenant != "" {
		if route.tenants == nil {
			route.tenants = map[string]int64{}
		}
		route.tenants[resolver.Tenant]++
	}
	if m.onMinute != nil {
		if route.minuteAt != at {
			m.closeMinute(route)
			route.minuteAt = at
		}
		route.minute.add(status, ms)
	}
	route.last = last
	if status >= http.StatusBadRequest {
		route.lastError = last
	}
	route.mu.Unlock()

	if own {
		return
	}

	m.muTotals.Lock()
	m.totals.add(status, ms)
	slot := &m.minutes[at%metricsWindow]
	if slot.at != at {
		*slot = minute{at: at}
	}
	slot.usage.add(status, ms)
	m.muTotals.Unlock()
}

/**
* recordUnmatched: Counts a request that resolved to no route (404 of the gateway)
**/
func (m *Metrics) recordUnmatched() {
	m.muTotals.Lock()
	m.unmatched++
	m.muTotals.Unlock()
}

/**
* closeMinute: Keeps the minute in course of the route for the hook (if it served something) and starts it over; the
* caller holds the route's lock
* @param route *routeUsage
**/
func (m *Metrics) closeMinute(route *routeUsage) {
	if route.minute.requests > 0 {
		item := route.routeMinute()
		m.muClosed.Lock()
		if m.closed == nil {
			m.closed = map[int64][]RouteMinute{}
		}
		m.closed[route.minuteAt] = append(m.closed[route.minuteAt], item)
		m.muClosed.Unlock()
	}
	route.minute = usage{}
}

/**
* collect: The minutes before current that the routes served and the hook did not get yet, oldest first
* @param current int64 (unix minute; math.MaxInt64 takes the minute in course too)
* @return []MinuteUsage
**/
func (m *Metrics) collect(current int64) []MinuteUsage {
	m.mu.RLock()
	routes := make([]*routeUsage, 0, len(m.routes))
	for _, route := range m.routes {
		routes = append(routes, route)
	}
	m.mu.RUnlock()

	for _, route := range routes {
		route.mu.Lock()
		if route.minuteAt < current {
			m.closeMinute(route)
		}
		route.mu.Unlock()
	}

	m.muClosed.Lock()
	closed := m.closed
	m.closed = nil
	m.muClosed.Unlock()

	result := make([]MinuteUsage, 0, len(closed))
	for at, items := range closed {
		result = append(result, MinuteUsage{Minute: time.Unix(at*60, 0).UTC(), Host: m.host, Routes: items})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Minute.Before(result[j].Minute) })
	return result
}

/**
* flush: Hands the ended minutes to the hook
* @param current int64 (as collect)
**/
func (m *Metrics) flush(current int64) {
	for _, item := range m.collect(current) {
		m.onMinute(item)
	}
}

/**
* start: With a hook, hands it each minute a second after it ends, in its own goroutine, until stop
**/
func (m *Metrics) start() {
	if m.onMinute == nil {
		return
	}

	m.done = make(chan struct{})
	go func() {
		for {
			next := time.Now().Truncate(time.Minute).Add(time.Minute + time.Second)
			select {
			case <-m.done:
				return
			case <-time.After(time.Until(next)):
				m.flush(time.Now().Unix() / 60)
			}
		}
	}()
}

/**
* stop: Ends the loop of start and hands the hook what is left, the minute in course included
**/
func (m *Metrics) stop() {
	if m.done == nil {
		return
	}

	close(m.done)
	m.done = nil
	m.flush(math.MaxInt64)
}

/**
* Reset: Starts every counter over; with a hook, the minute in course of each route is still handed to it
**/
func (m *Metrics) Reset() {
	m.mu.Lock()
	for _, route := range m.routes {
		route.mu.Lock()
		m.closeMinute(route)
		route.mu.Unlock()
	}
	m.routes = make(map[string]*routeUsage)
	m.mu.Unlock()

	m.muTotals.Lock()
	m.since = time.Now()
	m.totals = usage{}
	m.unmatched = 0
	m.minutes = [metricsWindow]minute{}
	m.muTotals.Unlock()
}

/**
* window: The last 60 minutes, oldest first, the ones without requests in zero
* @param now time.Time
* @return []et.Json
**/
func (m *Metrics) window(now time.Time) []et.Json {
	result := make([]et.Json, 0, metricsWindow)
	current := now.Unix() / 60
	for at := current - metricsWindow + 1; at <= current; at++ {
		slot := minute{at: at}
		if m.minutes[at%metricsWindow].at == at {
			slot = m.minutes[at%metricsWindow]
		}
		item := slot.usage.toJson()
		item["minute"] = time.Unix(at*60, 0).UTC().Format(time.RFC3339)
		result = append(result, item)
	}
	return result
}

/**
* ToJson: The usage of the gateway: since, uptime, totals (with unmatched), the window of minutes, each route and each
* package (the sum of its routes)
* @return et.Json
**/
func (m *Metrics) ToJson() et.Json {
	m.mu.RLock()
	routes := make([]*routeUsage, 0, len(m.routes))
	for _, route := range m.routes {
		routes = append(routes, route)
	}
	m.mu.RUnlock()

	routeItems := make([]et.Json, 0, len(routes))
	packages := map[string]*usage{}
	packageOwn := map[string]bool{}
	for _, route := range routes {
		routeItems = append(routeItems, route.toJson())
		route.mu.Lock()
		pkg, ok := packages[route.pkg]
		if !ok {
			pkg = &usage{}
			packages[route.pkg] = pkg
		}
		pkg.merge(&route.usage)
		packageOwn[route.pkg] = route.own
		route.mu.Unlock()
	}
	sort.Slice(routeItems, func(i, j int) bool { return routeItems[i].Str("id") < routeItems[j].Str("id") })

	packageItems := make([]et.Json, 0, len(packages))
	for name, pkg := range packages {
		item := pkg.toJson()
		item["package"] = name
		item["own"] = packageOwn[name]
		packageItems = append(packageItems, item)
	}
	sort.Slice(packageItems, func(i, j int) bool { return packageItems[i].Str("package") < packageItems[j].Str("package") })

	now := time.Now()
	m.muTotals.Lock()
	defer m.muTotals.Unlock()
	totals := m.totals.toJson()
	totals["unmatched"] = m.unmatched

	return et.Json{
		"since":    m.since.UTC().Format(time.RFC3339),
		"uptime_s": int64(now.Sub(m.since).Seconds()),
		"totals":   totals,
		"minutes":  m.window(now),
		"routes":   routeItems,
		"packages": packageItems,
	}
}
