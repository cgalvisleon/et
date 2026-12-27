package frontend

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
)

const (
	ModeToken   = "token"   // the browser keeps the token and calls the API itself (the default; phase 1)
	ModeSession = "session" // the BFF keeps the token in the session store and the browser has only a cookie (phase 2)

	CSRFHeader = "X-CSRF-Token" // where the browser sends the CSRF token of its session on every write

	DefaultCookie       = "sid"
	DefaultIdle         = 30 * time.Minute
	DefaultMaxAge       = 12 * time.Hour
	DefaultPendingTTL   = 2 * time.Minute
	DefaultRefreshAhead = 5 * time.Minute
	minSecretBytes      = 32
)

/**
* Session: The BFF of phase 2 (Mode session): the browser signs in through <Path><Prefix>/signin, chooses a profile with
* /access and gets only a signed HttpOnly cookie; the token of the backend lives in Store (encrypted) and Proxy adds it as
* Authorization. The project implements Authenticator against its platform. Ignored in Mode token
**/
type Session struct {
	Authenticator Authenticator         // the adapter of the project (required)
	Prefix        string                // of the routes of the BFF under the base path (/auth)
	Proxy         *Proxy                // the proxy to the platform with the token of the session (Prefix /api); its key is not used
	Store         SessionStore          // CacheStore() (Redis of et/cache) by default; MemoryStore() for one replica or a test
	Cookie        string                // the name of the cookie (SESSION_COOKIE, sid); __Host-/__Secure- is prepended when Secure
	Insecure      bool                  // the cookie without Secure (SESSION_INSECURE; only plain http in a lab, never production)
	Idle          time.Duration         // a session without requests expires (SESSION_IDLE, 30 min); renewed while used
	MaxAge        time.Duration         // a session expires this long after the signin whatever its use (SESSION_MAX, 12 h)
	PendingTTL    time.Duration         // a session that has not chosen a profile yet (SESSION_PENDING, 2 min)
	RefreshAhead  time.Duration         // the token is renewed this long before it expires (SESSION_REFRESH, 5 min)
	SigninLimit   Limit                 // signins per IP (SIGNIN_LIMIT_REQUESTS, SIGNIN_LIMIT_WINDOW; 10 every 15 min)
	AccountLimit  Limit                 // signins per account (the AccountField of the body; 5 every 15 min)
	AccountField  string                // the field of the signin body that names the account (username)
	SecretEnv     string                // the variable of the secret that signs and encrypts (SESSION_SECRET, ≥ 32 bytes)
	PreviousEnv   string                // the secret before a rotation, only to read (SESSION_SECRET_PREVIOUS)
	Origins       []string              // the origins the browser writes from (ORIGINS; required)
	Limiter       Limiter               // MemoryLimiter by default; CacheLimiter for several replicas
	TrustedHops   int                   // as Proxy.TrustedHops (TRUSTED_PROXY_HOPS, 1)
	Public        func(et.Json) et.Json // optional filter of what the browser sees of a Grant (after the token keys are dropped)
	Events        *Events               // the events of NATS by SSE under <Prefix>/events (nil: none; EVENTS=false turns them off)
}

/**
* Authenticator: What the project implements against its platform (signin, choosing a profile, renewing and closing); it
* returns the token of the backend in a Grant and never writes to the browser. An *AuthError says what the browser may
* read (status and message); any other error is a generic 502
**/
type Authenticator interface {
	Signin(ctx context.Context, in SigninInput) (Grant, error)
	Access(ctx context.Context, token string, in AccessInput) (Grant, error)
	Refresh(ctx context.Context, token string, in AccessInput) (Grant, error)
	Signout(ctx context.Context, token string) error
}

/**
* SigninInput: The credentials of the browser (its JSON body, checked by the adapter) and who signs in: the device of
* the new session (one per session, so two sessions of one user keep their own token), the IP and the User-Agent
**/
type SigninInput struct {
	Body      et.Json
	Device    string
	IP        string
	UserAgent string
}

/**
* AccessInput: The choice of the browser (its JSON body: profile_id…) plus the device and the profile of the session
**/
type AccessInput struct {
	Body    et.Json
	Device  string
	Profile string
	IP      string
}

/**
* Grant: What the platform gave: the token (only for the session store), when it expires (zero: the exp of the JWT),
* Pending when the token is the temporary one of the signin (the browser still has to choose a profile), the profile
* chosen and Public, what the browser may see (user, tenants…; the token keys are dropped anyway)
**/
type Grant struct {
	Token     string
	ExpiresAt time.Time
	Pending   bool
	Profile   string
	Public    et.Json
}

/**
* AuthError: An answer of the platform the browser may read (invalid credentials, not a member…)
**/
type AuthError struct {
	Status  int
	Message string
}

/**
* Error: The message of the error
* @return string
**/
func (e *AuthError) Error() string {
	return e.Message
}

/**
* NewAuthError: An error of the Authenticator with the status and the message for the browser
* @param status int, message string
* @return *AuthError
**/
func NewAuthError(status int, message string) *AuthError {
	return &AuthError{Status: status, Message: message}
}

/**
* record: A session in the store (encrypted): the token of the backend, its expiry, the profile, the device, the CSRF
* token and what the browser sees, with when it started, when it was last used and when the store was last renewed
**/
type record struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Pending   bool      `json:"pending"`
	Profile   string    `json:"profile"`
	Device    string    `json:"device"`
	CSRF      string    `json:"csrf"`
	Public    et.Json   `json:"public"`
	Created   time.Time `json:"created"`
	Seen      time.Time `json:"seen"`
}

/**
* sessions: The session of a resolved configuration: the keys, the cookie and the store
**/
type sessions struct {
	Session
	name   string // of the app: the namespace of the keys in the store
	path   string // of the cookie (the base path, / for the root)
	cookie string // its full name (with __Host- or __Secure-)
	keys   [][]byte
	hub    *hub // the streams of the events (nil without Session.Events)
}

// tokenKeys: the keys of a Public that are never shown to the browser
var tokenKeys = map[string]bool{"token": true, "access_token": true, "refresh_token": true, "id_token": true, "password": true, "secret": true}

/**
* sessionOf: The session with the environment and its defaults, validated: without Authenticator, a secret of 32 bytes
* or origins it is an error (the server does not start)
* @param s Session, env func(string) string
* @return Session, error
**/
func sessionOf(s Session, env func(string) string) (Session, error) {
	if s.Authenticator == nil {
		return s, errors.New(MSG_AUTHENTICATOR_REQUIRED)
	}

	prefix, err := normalizePath(s.Prefix)
	if err != nil {
		return s, err
	}
	if prefix == "" {
		prefix = "/auth"
	}
	s.Prefix = prefix

	s.Cookie = envar.GetStr(env("SESSION_COOKIE"), s.Cookie)
	if s.Cookie == "" {
		s.Cookie = DefaultCookie
	}
	if !headerRx.MatchString(s.Cookie) || strings.HasPrefix(s.Cookie, "__") {
		return s, fmt.Errorf(MSG_COOKIE_INVALID, s.Cookie)
	}
	s.Insecure = envar.GetBool(env("SESSION_INSECURE"), s.Insecure)

	or := func(name string, value, def time.Duration) time.Duration {
		if value <= 0 {
			value = def
		}
		return envar.GetDuration(env(name), value)
	}
	s.Idle = or("SESSION_IDLE", s.Idle, DefaultIdle)
	s.MaxAge = or("SESSION_MAX", s.MaxAge, DefaultMaxAge)
	s.PendingTTL = or("SESSION_PENDING", s.PendingTTL, DefaultPendingTTL)
	s.RefreshAhead = or("SESSION_REFRESH", s.RefreshAhead, DefaultRefreshAhead)
	if s.Idle <= 0 || s.MaxAge < s.Idle || s.PendingTTL <= 0 || s.RefreshAhead <= 0 {
		return s, errors.New(MSG_SESSION_TIMES)
	}

	if s.SigninLimit.Requests <= 0 || s.SigninLimit.Window <= 0 {
		s.SigninLimit = Limit{Requests: 10, Window: 15 * time.Minute}
	}
	s.SigninLimit.Requests = envar.GetInt(env("SIGNIN_LIMIT_REQUESTS"), s.SigninLimit.Requests)
	s.SigninLimit.Window = envar.GetDuration(env("SIGNIN_LIMIT_WINDOW"), s.SigninLimit.Window)
	if s.AccountLimit.Requests <= 0 || s.AccountLimit.Window <= 0 {
		s.AccountLimit = Limit{Requests: 5, Window: 15 * time.Minute}
	}
	if s.SigninLimit.Requests <= 0 || s.SigninLimit.Window <= 0 {
		return s, fmt.Errorf(MSG_LIMIT_INVALID, "signin")
	}
	if s.AccountField == "" {
		s.AccountField = "username"
	}

	if s.SecretEnv == "" {
		s.SecretEnv = env("SESSION_SECRET")
	}
	if s.PreviousEnv == "" {
		s.PreviousEnv = env("SESSION_SECRET_PREVIOUS")
	}
	if len(os.Getenv(s.SecretEnv)) < minSecretBytes {
		return s, fmt.Errorf(MSG_SESSION_SECRET, s.SecretEnv, minSecretBytes)
	}

	if origins := listOf(envar.GetStr(env("ORIGINS"), "")); len(origins) > 0 {
		s.Origins = origins
	}
	if len(s.Origins) == 0 {
		return s, fmt.Errorf(MSG_ORIGINS_REQUIRED, env("ORIGINS"))
	}
	if s.Origins, err = originsOf(s.Origins); err != nil {
		return s, err
	}

	hops := s.TrustedHops
	if hops <= 0 {
		hops = 1
	}
	s.TrustedHops = envar.GetInt(env("TRUSTED_PROXY_HOPS"), hops)
	if s.Limiter == nil {
		s.Limiter = MemoryLimiter()
	}
	if s.Store == nil {
		s.Store = CacheStore()
	}

	if s.Events != nil && envar.GetBool(env("EVENTS"), true) {
		events, err := eventsOf(*s.Events, env)
		if err != nil {
			return s, err
		}
		s.Events = &events
	} else {
		s.Events = nil
	}

	if s.Proxy != nil {
		proxy := *s.Proxy
		proxy.NoKey = true
		if len(proxy.Origins) == 0 {
			proxy.Origins = s.Origins
		}
		proxy.TrustedHops = s.TrustedHops
		proxy, err = proxyOf(proxy, env)
		if err != nil {
			return s, err
		}
		s.Proxy = &proxy
	}

	return s, nil
}

/**
* originsOf: The origins as scheme://host[:port], validated
* @param origins []string
* @return []string, error
**/
func originsOf(origins []string) ([]string, error) {
	result := make([]string, 0, len(origins))
	for _, origin := range origins {
		u, err := parseOrigin(origin)
		if err != nil {
			return nil, err
		}
		result = append(result, u)
	}

	return result, nil
}

/**
* parseOrigin: An origin as scheme://host[:port] (http or https, without path, query or user)
* @param origin string
* @return string, error
**/
func parseOrigin(origin string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return "", fmt.Errorf(MSG_ORIGIN_INVALID, origin)
	}

	return u.Scheme + "://" + u.Host, nil
}

/**
* hashOf: The sha256 of a text in hex (an account in the key of a limit)
* @param value string
* @return string
**/
func hashOf(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

/**
* newSessions: The sessions of a resolved configuration, with the keys read from the environment
* @param s Session, name, path string
* @return *sessions
**/
func newSessions(s Session, name, path string) *sessions {
	result := &sessions{Session: s, name: name, path: path}
	if s.Events != nil {
		result.hub = newHub(*s.Events)
	}
	if result.path == "" {
		result.path = "/"
	}

	switch {
	case s.Insecure:
		result.cookie = s.Cookie
	case result.path == "/":
		result.cookie = "__Host-" + s.Cookie
	default:
		result.cookie = "__Secure-" + s.Cookie
	}

	for _, variable := range []string{s.SecretEnv, s.PreviousEnv} {
		if secret := os.Getenv(variable); len(secret) >= minSecretBytes {
			sum := sha256.Sum256([]byte("et/frontend session:" + secret))
			result.keys = append(result.keys, sum[:])
		}
	}

	return result
}

/**
* randomToken: A random value of n bytes in base64url
* @param n int
* @return string
**/
func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}

	return base64.RawURLEncoding.EncodeToString(b)
}

/**
* sign: The signature of a session id with a key (the cookie name is part of it)
* @param key []byte, id string
* @return string
**/
func (m *sessions) sign(key []byte, id string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("cookie:" + m.cookie + ":" + id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

/**
* idOf: The session id of the cookie of the request if its signature is valid (with the current key or the previous)
* @param r *http.Request
* @return string
**/
func (m *sessions) idOf(r *http.Request) string {
	c, err := r.Cookie(m.cookie)
	if err != nil {
		return ""
	}

	id, signature, ok := strings.Cut(c.Value, ".")
	if !ok || len(id) != 43 {
		return ""
	}
	for _, key := range m.keys {
		if hmac.Equal([]byte(signature), []byte(m.sign(key, id))) {
			return id
		}
	}

	return ""
}

/**
* storeKey: The key of a session in the store: the hash of its id (a dump of the store does not give the cookies)
* @param id string
* @return string
**/
func (m *sessions) storeKey(id string) string {
	sum := sha256.Sum256([]byte(id))
	return "frontend:session:" + m.name + ":" + hex.EncodeToString(sum[:])
}

/**
* ttlOf: How long a session stays in the store from now: the idle time (pending: its own), never past MaxAge
* @param rec *record, now time.Time
* @return time.Duration
**/
func (m *sessions) ttlOf(rec *record, now time.Time) time.Duration {
	ttl := m.Idle
	if rec.Pending {
		ttl = m.PendingTTL
	}
	if left := rec.Created.Add(m.MaxAge).Sub(now); left < ttl {
		ttl = left
	}

	return ttl
}

/**
* save: Writes the session encrypted with its TTL
* @param ctx context.Context, id string, rec *record
* @return error
**/
func (m *sessions) save(ctx context.Context, id string, rec *record) error {
	now := time.Now()
	ttl := m.ttlOf(rec, now)
	if ttl <= 0 {
		return errors.New("expired")
	}

	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	key := m.storeKey(id)
	sealed, err := seal(m.keys[0], data, []byte(key))
	if err != nil {
		return err
	}

	return m.Store.Set(ctx, key, sealed, ttl)
}

/**
* load: The session of an id if it exists, decrypts and has not expired (idle or MaxAge)
* @param ctx context.Context, id string
* @return *record
**/
func (m *sessions) load(ctx context.Context, id string) *record {
	if id == "" {
		return nil
	}

	key := m.storeKey(id)
	value, ok, err := m.Store.Get(ctx, key)
	if err != nil || !ok || value == "" {
		return nil
	}

	var data []byte
	for _, k := range m.keys {
		if data, err = open(k, value, []byte(key)); err == nil {
			break
		}
	}
	if err != nil {
		return nil
	}

	rec := &record{}
	if err := json.Unmarshal(data, rec); err != nil {
		return nil
	}
	now := time.Now()
	limit := m.Idle
	if rec.Pending {
		limit = m.PendingTTL
	}
	if now.Sub(rec.Seen) > limit || now.After(rec.Created.Add(m.MaxAge)) {
		_ = m.Store.Delete(ctx, key)
		return nil
	}

	return rec
}

/**
* create: A new session (a new id: a signin or an access never reuses the id of before) and its cookie, which lasts
* until MaxAge: the idle time and the pending one are of the store
* @param ctx context.Context, w http.ResponseWriter, rec *record
* @return string, error
**/
func (m *sessions) create(ctx context.Context, w http.ResponseWriter, rec *record) (string, error) {
	id := randomToken(32)
	rec.CSRF = randomToken(32)
	if err := m.save(ctx, id, rec); err != nil {
		return "", err
	}

	m.setCookie(w, id+"."+m.sign(m.keys[0], id), int(time.Until(rec.Created.Add(m.MaxAge)).Seconds()))
	return id, nil
}

/**
* destroy: Deletes the session from the store
* @param ctx context.Context, id string
**/
func (m *sessions) destroy(ctx context.Context, id string) {
	if id != "" {
		_ = m.Store.Delete(ctx, m.storeKey(id))
		if m.hub != nil {
			// The streams of this replica end now; those of another one, at their next heartbeat
			m.hub.closeSession(id)
		}
	}
}

/**
* setCookie: The cookie of the session: HttpOnly, SameSite=Strict, Secure (unless Insecure), under the base path; a
* negative maxAge deletes it
* @param w http.ResponseWriter, value string, maxAge int
**/
func (m *sessions) setCookie(w http.ResponseWriter, value string, maxAge int) {
	c := &http.Cookie{
		Name:     m.cookie,
		Value:    value,
		Path:     m.path,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   !m.Insecure,
		SameSite: http.SameSiteStrictMode,
	}
	if maxAge < 0 {
		c.Value = ""
		c.Expires = time.Unix(0, 0)
	}
	w.Header().Add("Set-Cookie", c.String())
}

/**
* clearCookie: Deletes the cookie of the session in the browser
* @param w http.ResponseWriter
**/
func (m *sessions) clearCookie(w http.ResponseWriter) {
	m.setCookie(w, "", -1)
}

/**
* csrfOk: The request carries the CSRF token of its session (constant time)
* @param r *http.Request, rec *record
* @return bool
**/
func csrfOk(r *http.Request, rec *record) bool {
	token := r.Header.Get(CSRFHeader)
	return token != "" && rec.CSRF != "" && subtle.ConstantTimeCompare([]byte(token), []byte(rec.CSRF)) == 1
}

/**
* writes: The method changes something (CSRF and Origin are required)
* @param method string
* @return bool
**/
func writes(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}

	return true
}

/**
* originAllowed: The browser calls from an allowed origin: never a cross-site fetch; a write always with an Origin of
* the list; a read with an Origin only if it is of the list
* @param r *http.Request, origins []string
* @return bool
**/
func originAllowed(r *http.Request, origins []string) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}

	origin := r.Header.Get("Origin")
	if origin == "" {
		return !writes(r.Method)
	}

	return contains(origins, origin)
}

/**
* publicOf: What the browser sees of a Grant: without the token keys at any level, through the Public filter
* @param data et.Json, filter func(et.Json) et.Json
* @return et.Json
**/
func publicOf(data et.Json, filter func(et.Json) et.Json) et.Json {
	result := scrub(data).(et.Json)
	if filter != nil {
		result = filter(result)
	}

	return result
}

/**
* scrub: A copy of a value without the token keys in its objects
* @param value any
* @return any
**/
func scrub(value any) any {
	switch v := value.(type) {
	case et.Json:
		result := et.Json{}
		for key, item := range v {
			if !tokenKeys[strings.ToLower(key)] {
				result[key] = scrub(item)
			}
		}
		return result
	case map[string]any:
		return scrub(et.Json(v))
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = scrub(item)
		}
		return result
	case []et.Json:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = scrub(item)
		}
		return result
	case nil:
		return et.Json{}
	}

	return value
}

/**
* TokenExpiry: When a JWT expires by its exp claim, read without verifying (the platform verifies it); zero if it has
* none or is not a JWT
* @param token string
* @return time.Time
**/
func TokenExpiry(token string) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}
	}

	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp json.Number `json:"exp"`
	}
	if err := json.Unmarshal(data, &claims); err != nil {
		return time.Time{}
	}
	exp, err := claims.Exp.Int64()
	if err != nil || exp <= 0 {
		return time.Time{}
	}

	return time.Unix(exp, 0)
}
