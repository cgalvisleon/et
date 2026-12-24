package ettp

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/middleware"
	"github.com/cgalvisleon/et/request"
)

var commonHeader = make(map[string]bool)

const (
	ResoluteKey request.ContextKey = "resolute"
)

func init() {
	for _, v := range []string{
		"Content-Security-Policy",
		"Content-Length",
	} {
		commonHeader[v] = true
	}
}

/**
* HTTPError: Marks the resolver as failed, drops it from Requests and writes the error through the metric.
* @param resolver *Resolver, metric *middleware.Metrics, w http.ResponseWriter, r *http.Request, status int, message string
**/
func (s *Server) HTTPError(resolver *Resolver, metric *middleware.Metrics, w http.ResponseWriter, r *http.Request, status int, message string) {
	if resolver != nil {
		resolver.setStatus(TpStatusFailed)
		s.deleteRequest(resolver.ID)
	}
	metric.HTTPError(w, r, status, message)
}

/**
* HTTPSuccess
* @param resolver *Resolver, metric *middleware.Metrics, rw *middleware.ResponseWriterWrapper
**/
func (s *Server) HTTPSuccess(resolver *Resolver, metric *middleware.Metrics, rw *middleware.ResponseWriterWrapper) {
	if resolver != nil {
		resolver.setStatus(TpStatusSuccess)
		s.deleteRequest(resolver.ID)
	}
	metric.DoneHTTP(rw)
}

/**
* applyMiddlewares
* @params handler http.Handler, middlewares []func(http.Handler) http.Handler
* @return http.Handler
**/
func (s *Server) applyMiddlewares(handler http.Handler, middlewares []func(http.Handler) http.Handler) http.Handler {
	for _, middleware := range middlewares {
		handler = middleware(handler)
	}

	return handler
}

/**
* handler
* @param w http.ResponseWriter
* @param r *http.Request
**/
func (s *Server) handler(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	/* Begin telemetry */
	metric := middleware.GetMetrics(r)
	ctx := context.WithValue(r.Context(), middleware.MetricKey, metric)
	r = r.WithContext(ctx)

	/* Check if over limit */
	if metric.OverLimit {
		s.HTTPError(nil, metric, w, r, http.StatusTooManyRequests, http.StatusText(http.StatusTooManyRequests))
		return
	}

	/* Get resolver */
	resolver, err := s.FindResolver(r)
	if err != nil {
		s.metrics.recordUnmatched()
		s.HTTPError(resolver, metric, w, r, http.StatusNotFound, http.StatusText(http.StatusNotFound))
		return
	}

	/* Usage of the route (metrics.go), counted when the request ends; the gateway's own routes apart */
	rw := &middleware.ResponseWriterWrapper{ResponseWriter: w}
	own := resolver.packageName == s.Name
	defer func() {
		s.metrics.record(resolver, r, rw.StatusCode, start, own)
	}()
	w = rw

	if s.debug {
		logs.Log("Route Table", resolver.ToJson().ToString())
	}

	/* Call search time since begin */
	w.Header().Set("ServiceId", resolver.ID)
	metric.CallSearchTime()
	metric.SetPath(resolver.Path)

	/* If HandlerFunc is handler */
	if resolver.Kind == TpHandler {
		h := resolver.handlerFn
		if h == nil {
			s.HTTPError(resolver, metric, w, r, http.StatusNotFound, "Handler not found")
			return
		}

		handler := s.applyMiddlewares(http.HandlerFunc(h), resolver.middlewares)
		handler.ServeHTTP(w, r)
		return
	}

	/* If API REST is handler (or the files of an origin) */
	h := s.handlerApi
	if resolver.Kind == TpStatic {
		h = s.handlerStatic
	}
	ctx = context.WithValue(ctx, ResoluteKey, resolver)
	handler := s.applyMiddlewares(http.HandlerFunc(h), resolver.middlewares)
	handler.ServeHTTP(w, r.WithContext(ctx))
}

/**
* handlerApi
* @params w http.ResponseWriter, r *http.Request
**/
func (s *Server) handlerApi(w http.ResponseWriter, r *http.Request) {
	rw := &middleware.ResponseWriterWrapper{ResponseWriter: w}
	metric := middleware.GetMetrics(r)

	/* Check if over limit */
	if metric.OverLimit {
		s.HTTPError(nil, metric, rw, r, http.StatusTooManyRequests, http.StatusText(http.StatusTooManyRequests))
		return
	}

	resolver, ok := r.Context().Value(ResoluteKey).(*Resolver)
	if !ok {
		s.HTTPError(resolver, metric, rw, r, http.StatusInternalServerError, "resolver not found")
		return
	}

	if resolver.URL == "" {
		s.HTTPError(resolver, metric, rw, r, http.StatusNotFound, "resolver not found")
		return
	}

	proxyReq, err := http.NewRequestWithContext(r.Context(), resolver.Method, resolver.URL, r.Body)
	if err != nil {
		s.HTTPError(resolver, metric, rw, r, http.StatusInternalServerError, err.Error())
		return
	}

	proxyReq.Header = resolver.Header
	res, err := s.clientOf(r).Do(proxyReq)
	if err != nil {
		s.HTTPError(resolver, metric, rw, r, http.StatusBadGateway, err.Error())
		return
	}
	defer res.Body.Close()

	copyHeaders(rw.Header(), res.Header)
	rw.WriteHeader(res.StatusCode)

	err = copyStream(rw, res)
	if err != nil {
		// The status line and part of the body may already be flushed to the
		// client at this point, so we can no longer send a clean error
		// response (doing so would just append a stray JSON body after the
		// partial output). Just record the failure and stop.
		logs.Errorf("error copying proxy response body: %s", err.Error())
		if resolver != nil {
			resolver.setStatus(TpStatusFailed)
			s.deleteRequest(resolver.ID)
		}
		return
	}

	s.HTTPSuccess(resolver, metric, rw)
}

/**
* copyHeaders: The headers of the upstream answer: each Set-Cookie in its own header as it came (joined with ", " a
* browser would read one broken cookie; copied once, not twice), the others joined, without the common ones nor values
* over 255 bytes
* @param dst, src http.Header
**/
func copyHeaders(dst, src http.Header) {
	for key, values := range src {
		if key == "Set-Cookie" {
			for _, value := range values {
				dst.Add(key, value)
			}
			continue
		}

		joinedValues := ""
		for _, value := range values {
			if commonHeader[key] || len(value) > 255 {
				continue
			}
			if len(joinedValues) > 0 {
				joinedValues += ", "
			}
			joinedValues += value
		}
		if joinedValues != "" {
			dst.Set(key, joinedValues)
		}
	}
}

/**
* clientOf: The client of a proxied request: an event stream (Accept text/event-stream) goes without the total timeout
* of the client (only the one of the answer headers), the others with it
* @param r *http.Request
* @return *http.Client
**/
func (s *Server) clientOf(r *http.Request) *http.Client {
	if s.streamClient != nil && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		return s.streamClient
	}

	return s.client
}
