package frontend

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/cgalvisleon/et/envar"
)

/**
* Config: The frontend server; the values in code are the defaults of the program, the environment and the flags
* change them (flag > variable > code > et's default): -port/PORT, -host/HOST, -path_url/PATH_URL, -gateway/GATEWAY,
* -auth_mode/AUTH_MODE;
* with EnvPrefix the variables are <EnvPrefix>_PORT… (the .env of a folder with other services does not move it)
**/
type Config struct {
	Name          string        // package of the routes in the gateway
	Path          string        // base path of the app (/app/<app>; "" or / for the root), the base of its Vite build
	Port          int           // where it listens (3700 by default)
	Host          string        // how the gateway reaches it, scheme://name without port (http://localhost)
	Version       int           // version of its routes in the gateway
	Dist          fs.FS         // the built SPA with index.html at its root (fs.Sub of a go:embed all:dist)
	Fallback      string        // the page a SPA answers for its routes (index.html)
	NoGateway     bool          // do not register in the gateway (local use without NATS)
	KeepOnClose   bool          // keep the routes in the gateway when it closes (GATEWAY_KEEP; several replicas)
	ShutdownDelay time.Duration // readyz answers 503 this long before the HTTP shutdown (SHUTDOWN_DELAY)
	Security      Security      // the security headers
	Timeouts      Timeouts      // of the HTTP server
	Proxy         *Proxy        // the restricted BFF proxy under <Path><Proxy.Prefix>; nil = none
	EnvPrefix     string        // prefix of its environment variables (WEB → WEB_PORT, WEB_HOST…); empty, none
	Mode          string        // token (the default: the browser keeps its token) or session (the BFF of phase 2; -auth_mode/AUTH_MODE)
	Session       *Session      // the BFF with session by cookie, used only in Mode session
}

/**
* Security: The security headers of every answer; the CSP is 'self' plus what is declared
**/
type Security struct {
	CSP               string              // the whole policy (CSP); empty = the default plus CSPExtra
	CSPExtra          map[string][]string // sources added to a directive of the default (CSP_EXTRA: "connect-src wss://x; img-src https://y")
	FrameAncestors    []string            // who may frame the app ('self' by default; 'none' forbids it)
	HSTSMaxAge        int                 // seconds of HSTS behind https (HSTS_MAX_AGE; a year by default, <0 none)
	ReferrerPolicy    string              // strict-origin-when-cross-origin by default
	PermissionsPolicy string              // camera, microphone, payment and usb off, geolocation self by default
}

/**
* Timeouts: Of the HTTP server (zero takes the default)
**/
type Timeouts struct {
	ReadHeader     time.Duration // 5 s
	Read           time.Duration // 15 s
	Write          time.Duration // 30 s
	Idle           time.Duration // 60 s
	Shutdown       time.Duration // how long Close waits for the requests in flight, 10 s
	MaxHeaderBytes int           // 64 KiB
}

const (
	DefaultPort     = 3700
	DefaultHost     = "http://localhost"
	DefaultFallback = "index.html"
	DefaultHSTS     = 31536000
)

var (
	pathRx = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)
	nameRx = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

/**
* normalizePath: The base path with one / at the start and none at the end ("" for the root)
* @param value string
* @return string, error
**/
func normalizePath(value string) (string, error) {
	result := "/" + strings.Trim(strings.TrimSpace(value), "/")
	if result == "/" {
		return "", nil
	}

	if !pathRx.MatchString(result) {
		return "", fmt.Errorf(MSG_PATH_INVALID, value)
	}

	for _, segment := range strings.Split(result[1:], "/") {
		if segment == "." || segment == ".." {
			return "", fmt.Errorf(MSG_PATH_INVALID, value)
		}
	}

	return result, nil
}

/**
* validHost: The host the gateway reaches: http(s), a name and no path, query or user
* @param value string
* @return string, error
**/
func validHost(value string) (string, error) {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
		return "", fmt.Errorf(MSG_HOST_INVALID, value)
	}

	return value, nil
}

/**
* resolve: The configuration with the flags, the environment and the defaults applied, validated; a missing or invalid
* value is an error (the server does not start)
* @param cfg Config
* @return Config, error
**/
func resolve(cfg Config) (Config, error) {
	env := envOf(cfg.EnvPrefix)
	if !nameRx.MatchString(cfg.Name) {
		return cfg, fmt.Errorf("%s", MSG_NAME_REQUIRED)
	}

	port := cfg.Port
	if port == 0 {
		port = DefaultPort
	}
	cfg.Port = envar.SetIntByArg("-port", env("PORT"), envar.GetInt(env("PORT"), port))
	if cfg.Port < 1 || cfg.Port > 65535 {
		return cfg, fmt.Errorf(MSG_PORT_INVALID, cfg.Port)
	}

	host := cfg.Host
	if host == "" {
		host = DefaultHost
	}
	host, err := validHost(envar.SetStrByArg("-host", env("HOST"), envar.GetStr(env("HOST"), host)))
	if err != nil {
		return cfg, err
	}
	cfg.Host = host

	path, err := normalizePath(envar.SetStrByArg("-path_url", env("PATH_URL"), envar.GetStr(env("PATH_URL"), cfg.Path)))
	if err != nil {
		return cfg, err
	}
	cfg.Path = path

	cfg.NoGateway = !envar.SetBoolByArg("-gateway", env("GATEWAY"), envar.GetBool(env("GATEWAY"), !cfg.NoGateway))
	cfg.KeepOnClose = envar.GetBool(env("GATEWAY_KEEP"), cfg.KeepOnClose)
	cfg.ShutdownDelay = envar.GetDuration(env("SHUTDOWN_DELAY"), cfg.ShutdownDelay)
	if cfg.Fallback == "" {
		cfg.Fallback = DefaultFallback
	}

	if cfg.Dist == nil {
		return cfg, fmt.Errorf("%s", MSG_DIST_REQUIRED)
	}
	index, err := fs.ReadFile(cfg.Dist, cfg.Fallback)
	if err != nil {
		return cfg, fmt.Errorf(MSG_INDEX_REQUIRED, cfg.Fallback)
	}
	if !builtFor(string(index), cfg.Path) {
		return cfg, fmt.Errorf(MSG_BASE_MISMATCH, cfg.Fallback, cfg.Path)
	}

	cfg.Timeouts = timeoutsOf(cfg.Timeouts)
	cfg.Security, err = securityOf(cfg.Security, env)
	if err != nil {
		return cfg, err
	}

	if cfg.Proxy != nil {
		proxy, err := proxyOf(*cfg.Proxy, env)
		if err != nil {
			return cfg, err
		}
		cfg.Proxy = &proxy
	}

	mode := cfg.Mode
	if mode == "" {
		mode = ModeToken
	}
	cfg.Mode = strings.ToLower(strings.TrimSpace(envar.SetStrByArg("-auth_mode", env("AUTH_MODE"), envar.GetStr(env("AUTH_MODE"), mode))))
	switch cfg.Mode {
	case ModeToken:
		// Phase 1 as it was: the session is not mounted
		cfg.Session = nil
	case ModeSession:
		if cfg.Session == nil {
			return cfg, errors.New(MSG_SESSION_REQUIRED)
		}
		session, err := sessionOf(*cfg.Session, env)
		if err != nil {
			return cfg, err
		}
		cfg.Session = &session
		if err := overlaps(cfg); err != nil {
			return cfg, err
		}
	default:
		return cfg, fmt.Errorf(MSG_MODE_INVALID, cfg.Mode)
	}

	return cfg, nil
}

/**
* overlaps: The routes of the session, its proxy and the proxy of the key do not share a prefix
* @param cfg Config
* @return error
**/
func overlaps(cfg Config) error {
	prefixes := []string{cfg.Session.Prefix}
	if cfg.Session.Proxy != nil {
		prefixes = append(prefixes, cfg.Session.Proxy.Prefix)
	}
	if cfg.Proxy != nil {
		prefixes = append(prefixes, cfg.Proxy.Prefix)
	}
	for i, a := range prefixes {
		for _, b := range prefixes[i+1:] {
			if a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
				return fmt.Errorf(MSG_SESSION_PREFIX, a, b)
			}
		}
	}

	return nil
}

/**
* timeoutsOf: The timeouts with their defaults
* @param t Timeouts
* @return Timeouts
**/
func timeoutsOf(t Timeouts) Timeouts {
	or := func(value, def time.Duration) time.Duration {
		if value > 0 {
			return value
		}
		return def
	}

	t.ReadHeader = or(t.ReadHeader, 5*time.Second)
	t.Read = or(t.Read, 15*time.Second)
	t.Write = or(t.Write, 30*time.Second)
	t.Idle = or(t.Idle, 60*time.Second)
	t.Shutdown = or(t.Shutdown, 10*time.Second)
	if t.MaxHeaderBytes <= 0 {
		t.MaxHeaderBytes = 64 << 10
	}

	return t
}

/**
* envOf: The name of a variable with the prefix of the configuration
* @param prefix string
* @return func(string) string
**/
func envOf(prefix string) func(string) string {
	prefix = strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(prefix)), "_")
	return func(name string) string {
		if prefix == "" {
			return name
		}
		return prefix + "_" + name
	}
}

/**
* builtFor: The page was built for the base path: with absolute references (="/…") they start with the path; relative
* references (base "./") serve under any path
* @param index, path string
* @return bool
**/
func builtFor(index, path string) bool {
	if path == "" || !strings.Contains(index, `="/`) {
		return true
	}

	return strings.Contains(index, `="`+path+"/")
}

/**
* listOf: A comma separated list without empty items
* @param value string
* @return []string
**/
func listOf(value string) []string {
	result := []string{}
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}

	return result
}
