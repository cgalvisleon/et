package ettp

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

/**
* serveApi: A GET through the HTTP handler of the gateway with an Accept
* @param s *Server, path, accept string
* @return *httptest.ResponseRecorder
**/
func serveApi(s *Server, path, accept string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(GET, path, nil)
	if accept != "" {
		r.Header.Set("Accept", accept)
	}
	w := httptest.NewRecorder()
	s.httpHandler().ServeHTTP(w, r)
	return w
}

/**
* TestApiSetCookie: the cookies of the upstream reach the browser each in its own Set-Cookie, as they came: one is not
* duplicated and several are not joined with ", " (F-87, question 9)
**/
func TestApiSetCookie(t *testing.T) {
	long := "__Secure-sid=" + strings.Repeat("a", 43) + "." + strings.Repeat("b", 43) + "; Path=/app/ilumina; Max-Age=1800; HttpOnly; Secure; SameSite=Strict"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/one":
			w.Header().Add("Set-Cookie", long)
		case "/api/two":
			w.Header().Add("Set-Cookie", "a=1; Path=/; HttpOnly")
			w.Header().Add("Set-Cookie", "b=2; Path=/; Expires=Thu, 01 Jan 1970 00:00:00 GMT")
		}
		w.Header().Add("X-Many", "x")
		w.Header().Add("X-Many", "y")
		w.Write([]byte("ok"))
	}))
	t.Cleanup(upstream.Close)

	s := newTestServer(t, &Config{})
	for _, path := range []string{"/api/one", "/api/two"} {
		if _, err := s.SetRouter(GET, path, upstream.URL+path, 2, nil, nil, 1, "test", false); err != nil {
			t.Fatal(err)
		}
	}

	w := serveApi(s, "/api/one", "")
	if got := w.Header().Values("Set-Cookie"); len(got) != 1 || got[0] != long {
		t.Errorf("one cookie: %q", got)
	}

	w = serveApi(s, "/api/two", "")
	got := w.Header().Values("Set-Cookie")
	if len(got) != 2 || got[0] != "a=1; Path=/; HttpOnly" || got[1] != "b=2; Path=/; Expires=Thu, 01 Jan 1970 00:00:00 GMT" {
		t.Errorf("two cookies: %q", got)
	}
	if got := w.Header().Get("X-Many"); got != "x, y" {
		t.Errorf("other headers are still joined: %q", got)
	}
}

/**
* TestApiEventStream: an event stream through an API route is flushed event by event and outlives the read, write and
* client timeouts of the gateway
**/
func TestApiEventStream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for i := 0; i < 3; i++ {
			w.Write([]byte("data: " + string(rune('a'+i)) + "\n\n"))
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(400 * time.Millisecond):
			}
		}
	}))
	t.Cleanup(upstream.Close)

	timeout := 250 * time.Millisecond
	s := newTestServer(t, &Config{ReadTimeout: timeout, WriteTimeout: timeout, Timeout: timeout})
	if _, err := s.SetRouter(GET, "/api/events", upstream.URL+"/api/events", 2, nil, nil, 1, "test", false); err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewUnstartedServer(s.httpHandler())
	gateway.Config.ReadTimeout = timeout
	gateway.Config.WriteTimeout = timeout
	gateway.Start()
	t.Cleanup(gateway.Close)

	req, _ := http.NewRequest(GET, gateway.URL+"/api/events", nil)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	start := time.Now()
	lines := []string{}
	scanner := bufio.NewScanner(res.Body)
	for scanner.Scan() {
		if line := scanner.Text(); line != "" {
			lines = append(lines, line)
			if len(lines) == 1 && time.Since(start) > 200*time.Millisecond {
				t.Errorf("the first event was held back %v", time.Since(start))
			}
		}
	}
	if strings.Join(lines, ",") != "data: a,data: b,data: c" {
		t.Errorf("events %q (cut by a timeout?)", lines)
	}

	// A request that is not a stream keeps the timeout of the client
	if s.clientOf(httptest.NewRequest(GET, "/", nil)) != s.client || s.client.Timeout != timeout {
		t.Error("the plain client lost its timeout")
	}
}
