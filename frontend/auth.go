package frontend

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/response"
)

// authStatuses: the statuses of an *AuthError the browser receives as they are; any other is a 502
var authStatuses = map[int]bool{400: true, 401: true, 403: true, 404: true, 409: true, 422: true, 423: true, 429: true}

const authBodyLimit = 16 << 10

/**
* mount: The routes of the BFF under <Path><Prefix>: GET /session, POST /signin, /access and /signout and, with Events,
* GET /events, POST /events/subscribe and /events/unsubscribe
* @param mux *http.ServeMux, base string
**/
func (m *sessions) mount(mux *http.ServeMux, base string) {
	prefix := base + m.Prefix
	mux.HandleFunc("GET "+prefix+"/session", m.state)
	mux.HandleFunc("POST "+prefix+"/signin", m.signin)
	mux.HandleFunc("POST "+prefix+"/access", m.access)
	mux.HandleFunc("POST "+prefix+"/signout", m.signout)
	if m.hub != nil {
		mux.HandleFunc("GET "+prefix+"/events", m.streamEvents)
		mux.HandleFunc("POST "+prefix+"/events/subscribe", m.changeEvents(true))
		mux.HandleFunc("POST "+prefix+"/events/unsubscribe", m.changeEvents(false))
	}
}

/**
* routes: The routes of the BFF (method and path under the base path) for the gateway
* @return [][2]string
**/
func (m *sessions) routes() [][2]string {
	result := [][2]string{
		{http.MethodGet, m.Prefix + "/session"},
		{http.MethodPost, m.Prefix + "/signin"},
		{http.MethodPost, m.Prefix + "/access"},
		{http.MethodPost, m.Prefix + "/signout"},
	}
	if m.hub != nil {
		result = append(result,
			[2]string{http.MethodGet, m.Prefix + "/events"},
			[2]string{http.MethodPost, m.Prefix + "/events/subscribe"},
			[2]string{http.MethodPost, m.Prefix + "/events/unsubscribe"},
		)
	}

	return result
}

/**
* answer: A JSON answer {ok, result} without cache
* @param w http.ResponseWriter, r *http.Request, status int, result et.Json
**/
func answer(w http.ResponseWriter, r *http.Request, status int, result et.Json) {
	w.Header().Set("Cache-Control", "no-store")
	response.JSON(w, r, status, result)
}

/**
* view: What the browser sees of its session: whether it is signed in, pending (choose a profile), the profile, its
* public data, the CSRF token and when it expires; never the token
* @param rec *record
* @return et.Json
**/
func (m *sessions) view(rec *record) et.Json {
	if rec == nil {
		return et.Json{"authenticated": false}
	}

	expires := rec.Created.Add(m.MaxAge)
	return et.Json{
		"authenticated": true,
		"pending":       rec.Pending,
		"profile_id":    rec.Profile,
		"public":        rec.Public,
		"csrf":          rec.CSRF,
		"expires_at":    expires.UTC().Format(time.RFC3339),
	}
}

/**
* bodyOf: The JSON object of a request to the BFF (application/json, at most 16 KiB)
* @param w http.ResponseWriter, r *http.Request
* @return et.Json, bool
**/
func bodyOf(w http.ResponseWriter, r *http.Request) (et.Json, bool) {
	kind := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	if kind != "application/json" {
		return nil, false
	}

	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, authBodyLimit))
	if err != nil {
		return nil, false
	}
	result := et.Json{}
	if len(data) == 0 {
		return result, true
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, false
	}

	return result, true
}

/**
* authFail: The answer to an error of the Authenticator: an *AuthError with its status and message, any other a 502;
* the log has the step and the status, never the body nor the token
* @param w http.ResponseWriter, r *http.Request, step string, err error
**/
func authFail(w http.ResponseWriter, r *http.Request, step string, err error) {
	var authErr *AuthError
	if errors.As(err, &authErr) && authStatuses[authErr.Status] {
		logs.Logf(packageName, "session %s → %d", step, authErr.Status)
		answer(w, r, authErr.Status, et.Json{"message": authErr.Message})
		return
	}

	logs.Logf(packageName, "session %s → 502 (platform)", step)
	answer(w, r, http.StatusBadGateway, et.Json{"message": MSG_BAD_GATEWAY})
}

/**
* recordOf: A session record from a Grant (its expiry from the JWT when the Grant has none)
* @param g Grant, device string, filter func(et.Json) et.Json, created time.Time
* @return *record
**/
func recordOf(g Grant, device string, filter func(et.Json) et.Json, created time.Time) *record {
	expires := g.ExpiresAt
	if expires.IsZero() {
		expires = TokenExpiry(g.Token)
	}
	public := g.Public
	if public == nil {
		public = et.Json{}
	}

	return &record{
		Token:     g.Token,
		ExpiresAt: expires,
		Pending:   g.Pending,
		Profile:   g.Profile,
		Device:    device,
		Public:    publicOf(public, filter),
		Created:   created,
		Seen:      time.Now(),
	}
}

/**
* state: GET <prefix>/session: the session of the cookie (renewed) or {authenticated: false}
* @param w http.ResponseWriter, r *http.Request
**/
func (m *sessions) state(w http.ResponseWriter, r *http.Request) {
	_, rec, ok := m.current(w, r)
	if !ok {
		return
	}

	answer(w, r, http.StatusOK, m.view(rec))
}

/**
* signin: POST <prefix>/signin: the credentials go to the Authenticator; with a token it opens a new session (the one
* of before, if any, ends) and answers its view. Origin of the list and JSON required; limits per IP and per account
* @param w http.ResponseWriter, r *http.Request
**/
func (m *sessions) signin(w http.ResponseWriter, r *http.Request) {
	if !originAllowed(r, m.Origins) {
		answer(w, r, http.StatusForbidden, et.Json{"message": MSG_FORBIDDEN})
		return
	}

	ip := remoteAddr(r, m.TrustedHops)
	if !m.Limiter.Allow("signin:"+m.name+":"+ip, m.SigninLimit.Requests, m.SigninLimit.Window) {
		logs.Logf(packageName, "session signin → 429 (ip)")
		answer(w, r, http.StatusTooManyRequests, et.Json{"message": MSG_TOO_MANY_REQUESTS})
		return
	}

	body, ok := bodyOf(w, r)
	if !ok {
		answer(w, r, http.StatusBadRequest, et.Json{"message": MSG_BAD_REQUEST})
		return
	}
	if account := strings.ToLower(strings.TrimSpace(body.Str(m.AccountField))); account != "" {
		if !m.Limiter.Allow("signin:"+m.name+":account:"+hashOf(account), m.AccountLimit.Requests, m.AccountLimit.Window) {
			logs.Logf(packageName, "session signin → 429 (account)")
			answer(w, r, http.StatusTooManyRequests, et.Json{"message": MSG_TOO_MANY_REQUESTS})
			return
		}
	}

	// The device of the new session: the platform keeps one token per app, device and user
	device := "web-" + randomToken(12)
	grant, err := m.Authenticator.Signin(r.Context(), SigninInput{Body: body, Device: device, IP: ip, UserAgent: r.UserAgent()})
	if err != nil {
		authFail(w, r, "signin", err)
		return
	}
	if grant.Token == "" {
		authFail(w, r, "signin", errors.New("no token"))
		return
	}

	m.destroy(r.Context(), m.idOf(r))
	rec := recordOf(grant, device, m.Public, time.Now())
	if _, err := m.create(r.Context(), w, rec); err != nil {
		logs.Logf(packageName, "session signin → 503 (store)")
		answer(w, r, http.StatusServiceUnavailable, et.Json{"message": MSG_UNAVAILABLE})
		return
	}

	logs.Logf(packageName, "session signin → 200 (pending %t)", rec.Pending)
	answer(w, r, http.StatusOK, m.view(rec))
}

/**
* access: POST <prefix>/access {profile_id…}: the Authenticator exchanges the token of the session for the one of the
* profile; the session gets a new id and CSRF token (the one of before ends). Session, Origin and CSRF required
* @param w http.ResponseWriter, r *http.Request
**/
func (m *sessions) access(w http.ResponseWriter, r *http.Request) {
	id, rec, ok := m.guard(w, r)
	if !ok {
		return
	}

	body, ok := bodyOf(w, r)
	if !ok {
		answer(w, r, http.StatusBadRequest, et.Json{"message": MSG_BAD_REQUEST})
		return
	}

	in := AccessInput{Body: body, Device: rec.Device, Profile: rec.Profile, IP: remoteAddr(r, m.TrustedHops)}
	grant, err := m.Authenticator.Access(r.Context(), rec.Token, in)
	if err != nil {
		var authErr *AuthError
		if errors.As(err, &authErr) && authErr.Status == http.StatusUnauthorized {
			m.end(w, r, id)
		}
		authFail(w, r, "access", err)
		return
	}
	if grant.Token == "" {
		authFail(w, r, "access", errors.New("no token"))
		return
	}

	next := recordOf(grant, rec.Device, m.Public, rec.Created)
	if len(next.Public) == 0 {
		next.Public = rec.Public
	} else if len(rec.Public) > 0 {
		merged := et.Json{}
		for k, v := range rec.Public {
			merged[k] = v
		}
		for k, v := range next.Public {
			merged[k] = v
		}
		next.Public = merged
	}
	m.destroy(r.Context(), id)
	if _, err := m.create(r.Context(), w, next); err != nil {
		logs.Logf(packageName, "session access → 503 (store)")
		answer(w, r, http.StatusServiceUnavailable, et.Json{"message": MSG_UNAVAILABLE})
		return
	}

	logs.Logf(packageName, "session access → 200")
	answer(w, r, http.StatusOK, m.view(next))
}

/**
* signout: POST <prefix>/signout: invalidates the token in the platform and ends the session; without a session it only
* deletes the cookie. Origin and, with a session, CSRF required
* @param w http.ResponseWriter, r *http.Request
**/
func (m *sessions) signout(w http.ResponseWriter, r *http.Request) {
	if !originAllowed(r, m.Origins) {
		answer(w, r, http.StatusForbidden, et.Json{"message": MSG_FORBIDDEN})
		return
	}

	id := m.idOf(r)
	rec := m.load(r.Context(), id)
	if rec == nil {
		m.clearCookie(w)
		answer(w, r, http.StatusOK, m.view(nil))
		return
	}
	if !csrfOk(r, rec) {
		answer(w, r, http.StatusForbidden, et.Json{"message": MSG_FORBIDDEN})
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	if err := m.Authenticator.Signout(ctx, rec.Token); err != nil {
		// The session ends anyway: the token stays in the platform until it expires
		logs.Logf(packageName, "session signout: the platform did not invalidate the token")
	}
	m.end(w, r, id)
	logs.Logf(packageName, "session signout → 200")
	answer(w, r, http.StatusOK, m.view(nil))
}

/**
* end: Deletes the session and its cookie
* @param w http.ResponseWriter, r *http.Request, id string
**/
func (m *sessions) end(w http.ResponseWriter, r *http.Request, id string) {
	m.destroy(r.Context(), id)
	m.clearCookie(w)
}

/**
* current: The session of the cookie, renewed (sliding TTL) and with its token renewed when it is about to expire; a
* cookie whose session no longer exists is deleted. ok false means the answer was written
* @param w http.ResponseWriter, r *http.Request
* @return string, *record, bool
**/
func (m *sessions) current(w http.ResponseWriter, r *http.Request) (string, *record, bool) {
	id := m.idOf(r)
	if id == "" {
		if _, err := r.Cookie(m.cookie); err == nil {
			m.clearCookie(w)
		}
		return "", nil, true
	}

	rec := m.load(r.Context(), id)
	if rec == nil {
		m.clearCookie(w)
		return "", nil, true
	}

	now := time.Now()
	if !rec.Pending && !rec.ExpiresAt.IsZero() && rec.ExpiresAt.Sub(now) < m.RefreshAhead {
		if !m.refresh(r, id, rec) {
			if now.After(rec.ExpiresAt) {
				m.end(w, r, id)
				return "", nil, true
			}
		}
	}

	// Sliding: the store is renewed at most every minute (or a quarter of the idle time)
	every := m.Idle / 4
	if every > time.Minute {
		every = time.Minute
	}
	if now.Sub(rec.Seen) >= every {
		rec.Seen = now
		if err := m.save(r.Context(), id, rec); err != nil {
			m.end(w, r, id)
			return "", nil, true
		}
		m.setCookie(w, id+"."+m.sign(m.keys[0], id), int(m.ttlOf(rec, now).Seconds()))
	}

	return id, rec, true
}

/**
* refresh: Renews the token of the session with the Authenticator, under a short lock of the session (one replica at a
* time); the record changes in place and in the store
* @param r *http.Request, id string, rec *record
* @return bool
**/
func (m *sessions) refresh(r *http.Request, id string, rec *record) bool {
	key := m.storeKey(id)
	if !m.Store.Lock(r.Context(), key, 30*time.Second) {
		// Another replica renews it: the next request reads the new one
		return !time.Now().After(rec.ExpiresAt)
	}

	in := AccessInput{Device: rec.Device, Profile: rec.Profile, IP: remoteAddr(r, m.TrustedHops), Body: et.Json{}}
	grant, err := m.Authenticator.Refresh(r.Context(), rec.Token, in)
	if err != nil || grant.Token == "" {
		logs.Logf(packageName, "session refresh failed")
		return false
	}

	next := recordOf(grant, rec.Device, m.Public, rec.Created)
	rec.Token, rec.ExpiresAt = next.Token, next.ExpiresAt
	if grant.Profile != "" {
		rec.Profile = grant.Profile
	}
	if len(next.Public) > 0 {
		rec.Public = next.Public
	}
	rec.Seen = time.Now()
	if err := m.save(r.Context(), id, rec); err != nil {
		return false
	}
	logs.Logf(packageName, "session refresh → ok")
	return true
}

/**
* guard: The session of a request that needs one: Origin of the list, a live session (401 if not) and, for a write,
* its CSRF token (403). ok false means the answer was written
* @param w http.ResponseWriter, r *http.Request
* @return string, *record, bool
**/
func (m *sessions) guard(w http.ResponseWriter, r *http.Request) (string, *record, bool) {
	if !originAllowed(r, m.Origins) {
		answer(w, r, http.StatusForbidden, et.Json{"message": MSG_FORBIDDEN})
		return "", nil, false
	}

	id, rec, ok := m.current(w, r)
	if !ok {
		return "", nil, false
	}
	if rec == nil {
		answer(w, r, http.StatusUnauthorized, et.Json{"message": MSG_UNAUTHORIZED})
		return "", nil, false
	}
	if writes(r.Method) && !csrfOk(r, rec) {
		answer(w, r, http.StatusForbidden, et.Json{"message": MSG_FORBIDDEN})
		return "", nil, false
	}

	return id, rec, true
}
