package ettp

import (
	"errors"
	"net/http"
	neturl "net/url"
	"slices"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/msg"
	"github.com/cgalvisleon/et/reg"
	"github.com/cgalvisleon/et/utility"
)

const (
	EVENT_RESOLVER_STATUS = "event:resolver:status"
)

type Status int

const (
	TpStatusPending Status = iota
	TpStatusFailed
	TpStatusSuccess
)

/**
* String: Name of the resolver status ("pending", "failed", "success").
* @return string
**/
func (s Status) String() string {
	switch s {
	case TpStatusPending:
		return "pending"
	case TpStatusFailed:
		return "failed"
	case TpStatusSuccess:
		return "success"
	}

	return "unknown"
}

/**
* Resolver: A request matched to a Solver: the target URL with the path params applied, the headers
* already merged and its status, published on EVENT_RESOLVER_STATUS at each change. Tenant is the tenant whose dedicated
* destination it goes to (empty: the shared one).
**/
type Resolver struct {
	*http.Request
	CreatedAt   time.Time                         `json:"created_at"`
	UpdatedAt   time.Time                         `json:"updated_at"`
	Status      Status                            `json:"status"`
	ID          string                            `json:"id"`
	URL         string                            `json:"url"`
	Path        string                            `json:"path"`
	Kind        TypeRouter                        `json:"kind"`
	Mode        string                            `json:"mode,omitempty"`
	Fallback    string                            `json:"fallback,omitempty"`
	Tenant      string                            `json:"tenant,omitempty"`
	resolve     string                            `json:"-"`
	packageName string                            `json:"-"`
	middlewares []func(http.Handler) http.Handler `json:"-"`
	handlerFn   http.HandlerFunc                  `json:"-"`
	timer       *time.Timer                       `json:"-"`
}

/**
* newResolver: The resolver of the request on the solver: the destination of the tenant if the route has one for it,
* else the shared one
* @param r *http.Request, solver *Solver, params map[string]string, tenant string
* @return *Resolver, error
**/
func newResolver(r *http.Request, solver *Solver, params map[string]string, tenant string) (*Resolver, error) {
	if solver == nil {
		return nil, errors.New(msg.MSG_SOLVER_REQUIRED)
	}

	serviceId := r.Header.Get("ServiceId")
	if serviceId == "" {
		serviceId = reg.UUID()
		r.Header.Set("ServiceId", serviceId)
	}

	now := utility.Now()
	resolve := solver.Solver
	if own, ok := solver.Tenants[tenant]; ok && tenant != "" {
		resolve = own
	} else {
		tenant = ""
	}
	url := resolve
	for k, v := range params {
		name := strings.Trim(k, "{}")
		// The value arrives escaped (see findResolver): decoded for a handler of the gateway, escaped for the proxy
		value, err := neturl.PathUnescape(v)
		if err != nil {
			value = v
		}
		r.SetPathValue(name, value)
		url = strings.Replace(url, k, v, 1)
	}
	url = withQuery(url, r.URL.RawQuery)

	switch solver.TypeHeader {
	case TpJoinHeader:
		for k, v := range solver.Header {
			idx := slices.IndexFunc(solver.ExcludeHeader, func(h string) bool {
				return h == k
			})

			if idx != -1 {
				continue
			}

			_, ok := r.Header[k]
			if !ok {
				r.Header.Set(k, v)
			}
		}

	case TpReplaceHeader:
		for k, v := range solver.Header {
			idx := slices.IndexFunc(solver.ExcludeHeader, func(h string) bool {
				return h == k
			})

			if idx != -1 {
				continue
			}

			r.Header.Set(k, v)
		}
	}

	result := &Resolver{
		Request:     r,
		CreatedAt:   now,
		UpdatedAt:   now,
		Status:      TpStatusPending,
		ID:          serviceId,
		URL:         url,
		Path:        solver.Path,
		Kind:        solver.Kind,
		Mode:        solver.Mode,
		Fallback:    solver.Fallback,
		Tenant:      tenant,
		resolve:     resolve,
		packageName: solver.PackageName,
		middlewares: solver.middlewares,
		handlerFn:   solver.handlerFn,
	}
	result.setStatus(TpStatusPending)

	return result, nil
}

/**
* withQuery: The url of the service with the query string of the request (?a=1&b=2), so the service receives it: an url
* that already has its own query keeps it and the request's goes after
* @param url, query string
* @return string
**/
func withQuery(url, query string) string {
	if query == "" {
		return url
	}
	if strings.Contains(url, "?") {
		return url + "&" + query
	}
	return url + "?" + query
}

/**
* ToJson
* @return et.Json
**/
func (r *Resolver) ToJson() et.Json {
	return et.Json{
		"created_at": r.CreatedAt,
		"updated_at": r.UpdatedAt,
		"status":     r.Status.String(),
		"id":         r.ID,
		"url":        r.URL,
		"kind":       r.Kind.String(),
		"tenant":     r.Tenant,
	}
}

/**
* setStatus
* @param status Status
**/
func (r *Resolver) setStatus(status Status) {
	r.Status = status
	r.UpdatedAt = utility.Now()
	event.Publish(EVENT_RESOLVER_STATUS, r.ToJson())
}
