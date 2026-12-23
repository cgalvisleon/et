package frontend

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/cgalvisleon/et/envar"
)

// cspDirectives: the default policy, in order: everything from the same origin (the gateway serves the app, its API
// and its plugins); inline styles (React and Radix set style attributes), images and fonts as data:, and workers and
// images from blob: (Monaco, previews)
var cspDirectives = []struct {
	name    string
	sources []string
}{
	{"default-src", []string{"'self'"}},
	{"script-src", []string{"'self'"}},
	{"style-src", []string{"'self'", "'unsafe-inline'"}},
	{"img-src", []string{"'self'", "data:", "blob:"}},
	{"font-src", []string{"'self'", "data:"}},
	{"connect-src", []string{"'self'"}},
	{"worker-src", []string{"'self'", "blob:"}},
	{"manifest-src", []string{"'self'"}},
	{"media-src", []string{"'self'"}},
	{"frame-src", []string{"'self'"}},
	{"object-src", []string{"'none'"}},
	{"base-uri", []string{"'self'"}},
	{"form-action", []string{"'self'"}},
	{"frame-ancestors", nil},
}

// sourceRx: a CSP source without separators (a keyword in quotes, a scheme or an origin with an optional wildcard)
var sourceRx = regexp.MustCompile(`^('[a-z0-9-]+'|[a-z][a-z0-9+.-]*:|[a-z][a-z0-9+.-]*://[A-Za-z0-9*.\-\[\]:]+(/[A-Za-z0-9._~/-]*)?|[A-Za-z0-9*.\-]+(:[0-9*]+)?)$`)

const (
	DefaultReferrerPolicy    = "strict-origin-when-cross-origin"
	DefaultPermissionsPolicy = "camera=(), microphone=(), payment=(), usb=(), geolocation=(self)"
)

/**
* isDirective: A directive of the default policy
* @param name string
* @return bool
**/
func isDirective(name string) bool {
	for _, d := range cspDirectives {
		if d.name == name {
			return true
		}
	}

	return false
}

/**
* cspExtraOf: The extra sources of CSP_EXTRA ("connect-src wss://x ws://y; img-src https://z") over those of the code
* @param value string, extra map[string][]string
* @return map[string][]string, error
**/
func cspExtraOf(value string, extra map[string][]string) (map[string][]string, error) {
	result := map[string][]string{}
	add := func(name string, sources []string) error {
		name = strings.ToLower(strings.TrimSpace(name))
		if !isDirective(name) {
			return fmt.Errorf(MSG_CSP_INVALID, name)
		}
		for _, source := range sources {
			if !sourceRx.MatchString(source) {
				return fmt.Errorf(MSG_CSP_INVALID, name+" "+source)
			}
			result[name] = append(result[name], source)
		}
		return nil
	}

	for name, sources := range extra {
		if err := add(name, sources); err != nil {
			return nil, err
		}
	}

	for _, part := range strings.Split(value, ";") {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		if err := add(fields[0], fields[1:]); err != nil {
			return nil, err
		}
	}

	return result, nil
}

/**
* buildCSP: The default policy with the extra sources and who may frame the app
* @param extra map[string][]string, ancestors []string
* @return string
**/
func buildCSP(extra map[string][]string, ancestors []string) string {
	parts := make([]string, 0, len(cspDirectives))
	for _, d := range cspDirectives {
		sources := append([]string{}, d.sources...)
		if d.name == "frame-ancestors" {
			sources = append(sources, ancestors...)
		}
		for _, source := range extra[d.name] {
			if !contains(sources, source) {
				sources = append(sources, source)
			}
		}
		parts = append(parts, d.name+" "+strings.Join(sources, " "))
	}

	return strings.Join(parts, "; ")
}

/**
* securityOf: The security headers with the environment (CSP, CSP_EXTRA, HSTS_MAX_AGE) and the defaults
* @param s Security, env func(string) string
* @return Security, error
**/
func securityOf(s Security, env func(string) string) (Security, error) {
	if len(s.FrameAncestors) == 0 {
		s.FrameAncestors = []string{"'self'"}
	}
	for _, source := range s.FrameAncestors {
		if !sourceRx.MatchString(source) {
			return s, fmt.Errorf(MSG_CSP_INVALID, "frame-ancestors "+source)
		}
	}

	s.CSP = envar.GetStr(env("CSP"), s.CSP)
	if strings.ContainsAny(s.CSP, "\r\n") {
		return s, fmt.Errorf(MSG_CSP_INVALID, "CSP")
	}
	if s.CSP == "" {
		extra, err := cspExtraOf(envar.GetStr(env("CSP_EXTRA"), ""), s.CSPExtra)
		if err != nil {
			return s, err
		}
		s.CSPExtra = extra
		s.CSP = buildCSP(extra, s.FrameAncestors)
	}

	if s.HSTSMaxAge == 0 {
		s.HSTSMaxAge = DefaultHSTS
	}
	s.HSTSMaxAge = envar.GetInt(env("HSTS_MAX_AGE"), s.HSTSMaxAge)
	if s.ReferrerPolicy == "" {
		s.ReferrerPolicy = DefaultReferrerPolicy
	}
	if s.PermissionsPolicy == "" {
		s.PermissionsPolicy = DefaultPermissionsPolicy
	}

	return s, nil
}

/**
* behindHTTPS: The browser reached the app over https: TLS here or the X-Forwarded-Proto of the proxy in front
* @param r *http.Request
* @return bool
**/
func behindHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}

	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

/**
* secure: The middleware with the security headers of every answer; HSTS only behind https; no CORS header is ever
* sent (the app, its API and its plugins share the origin of the gateway)
* @param s Security
* @return func(http.Handler) http.Handler
**/
func secure(s Security) func(http.Handler) http.Handler {
	// X-Frame-Options for the browsers without frame-ancestors, only when it says the same (one origin or none)
	frame := ""
	switch {
	case len(s.FrameAncestors) == 1 && s.FrameAncestors[0] == "'none'":
		frame = "DENY"
	case len(s.FrameAncestors) == 1 && s.FrameAncestors[0] == "'self'":
		frame = "SAMEORIGIN"
	}
	hsts := "max-age=" + strconv.Itoa(s.HSTSMaxAge) + "; includeSubDomains"

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Security-Policy", s.CSP)
			h.Set("X-Content-Type-Options", "nosniff")
			if frame != "" {
				h.Set("X-Frame-Options", frame)
			}
			h.Set("Referrer-Policy", s.ReferrerPolicy)
			h.Set("Permissions-Policy", s.PermissionsPolicy)
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			if s.HSTSMaxAge > 0 && behindHTTPS(r) {
				h.Set("Strict-Transport-Security", hsts)
			}
			next.ServeHTTP(w, r)
		})
	}
}

/**
* contains: The list has the value
* @param list []string, value string
* @return bool
**/
func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}

	return false
}
