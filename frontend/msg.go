package frontend

// Messages of the frontend server: the start errors (a missing or invalid configuration stops New) and the generic
// answers to the browser (they never carry the upstream error)
const (
	MSG_DIST_REQUIRED      = "frontend: Dist is required"
	MSG_INDEX_REQUIRED     = "frontend: %s not found in Dist"
	MSG_BASE_MISMATCH      = "frontend: %s was not built for the path %s (the base of the build must be the path)"
	MSG_NAME_REQUIRED      = "frontend: Name is required"
	MSG_PATH_INVALID       = "frontend: invalid path %q (a prefix like /app/name, without .., // or spaces)"
	MSG_PORT_INVALID       = "frontend: invalid port %d"
	MSG_HOST_INVALID       = "frontend: invalid host %q (http(s)://name, without path)"
	MSG_UPSTREAM_REQUIRED  = "frontend: the proxy needs its upstream (Proxy.Upstream or %s)"
	MSG_UPSTREAM_INVALID   = "frontend: invalid upstream %q (http(s)://host[/path])"
	MSG_KEY_REQUIRED       = "frontend: the proxy needs the service key in the environment variable %s"
	MSG_ORIGINS_REQUIRED   = "frontend: the proxy needs its allowed origins (Proxy.Origins or %s)"
	MSG_ORIGIN_INVALID     = "frontend: invalid origin %q (scheme://host[:port])"
	MSG_ROUTES_REQUIRED    = "frontend: the proxy needs at least one route"
	MSG_ROUTE_INVALID      = "frontend: invalid proxy route %s %s"
	MSG_ROUTE_DUPLICATED   = "frontend: proxy route %s %s is repeated"
	MSG_HEADER_INVALID     = "frontend: invalid allowed header %q"
	MSG_CAPTCHA_REQUIRED   = "frontend: route %s %s asks for a captcha: the secret goes in the environment variable %s"
	MSG_LIMIT_INVALID      = "frontend: invalid limit of group %q"
	MSG_GROUP_UNDEFINED    = "frontend: route %s %s uses group %q without a limit"
	MSG_HANDLE_INVALID     = "frontend: invalid handler route %s %s"
	MSG_HANDLE_AFTER_START = "frontend: Handle after Start"
	MSG_CSP_INVALID        = "frontend: invalid CSP directive %q"
	MSG_GATEWAY            = "frontend: the gateway registration needs NATS (NATS_HOST): %s"

	// The answers to the browser: generic, the detail only in the log
	MSG_BAD_REQUEST       = "bad request"
	MSG_FORBIDDEN         = "forbidden"
	MSG_NOT_FOUND         = "not found"
	MSG_METHOD_NOT_ALLOW  = "method not allowed"
	MSG_TOO_LARGE         = "payload too large"
	MSG_TOO_MANY_REQUESTS = "too many requests"
	MSG_BAD_GATEWAY       = "bad gateway"
	MSG_UNAVAILABLE       = "service unavailable"
)
