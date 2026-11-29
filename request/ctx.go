package request

import (
	"context"
	"net/http"
	"time"

	"github.com/cgalvisleon/et/et"
)

type ContextKey string

/**
* String
* @param ctx context.Context, def string
* @return string
**/
func (s ContextKey) String(ctx context.Context, def string) string {
	val := ctx.Value(s)
	result, ok := val.(string)
	if !ok {
		return def
	}

	return result
}

/**
* Duration
* @param ctx context.Context, def time.Duration
* @return time.Duration
**/
func (s ContextKey) Duration(ctx context.Context, def time.Duration) time.Duration {
	val := ctx.Value(s)
	result, ok := val.(time.Duration)
	if !ok {
		return def
	}

	return result
}

/**
* Json
* @param ctx context.Context, def et.Json
* @return et.Json
**/
func (s ContextKey) Json(ctx context.Context, def et.Json) et.Json {
	val := ctx.Value(s)
	result, ok := val.(et.Json)
	if !ok {
		return def
	}

	return result
}

const (
	DurationKey  ContextKey = "duration"
	PayloadKey   ContextKey = "payload"
	ServiceIdKey ContextKey = "service_id"
	AppKey       ContextKey = "app"
	DeviceKey    ContextKey = "device"
	UserIDKey    ContextKey = "user_id"
	TenantIDKey  ContextKey = "tenant_id"
	RoleIDKey    ContextKey = "role_id"
	TeamIDKey    ContextKey = "team_id"
	NameKey      ContextKey = "name"
	TokenKey     ContextKey = "token"
)

/**
* Duration
* @param r *http.Request
* @return time.Duration
**/
func Duration(r *http.Request) time.Duration {
	ctx := r.Context()
	return DurationKey.Duration(ctx, 0)
}

/**
* Payload
* @param r *http.Request
* @return et.Json
**/
func Payload(r *http.Request) et.Json {
	ctx := r.Context()
	return PayloadKey.Json(ctx, et.Json{})
}

/**
* ServiceId
* @param r *http.Request
* @return string
**/
func ServiceId(r *http.Request) string {
	ctx := r.Context()
	return ServiceIdKey.String(ctx, "")
}

/**
* App
* @param r *http.Request
* @return string
**/
func App(r *http.Request) string {
	ctx := r.Context()
	return AppKey.String(ctx, "")
}

/**
* Device
* @param r *http.Request
* @return string
**/
func Device(r *http.Request) string {
	ctx := r.Context()
	return DeviceKey.String(ctx, "")
}

/**
* UserID
* @param r *http.Request
* @return string
**/
func UserID(r *http.Request) string {
	ctx := r.Context()
	return UserIDKey.String(ctx, "")
}

/**
* TenantID
* @param r *http.Request
* @return string
**/
func TenantID(r *http.Request) string {
	ctx := r.Context()
	return TenantIDKey.String(ctx, "")
}

/**
* RoleID
* @param r *http.Request
* @return string
**/
func RoleID(r *http.Request) string {
	ctx := r.Context()
	return RoleIDKey.String(ctx, "")
}

/**
* Name
* @param r *http.Request
* @return string
**/
func Name(r *http.Request) string {
	ctx := r.Context()
	return NameKey.String(ctx, "")
}

/**
* Token: El token de la sesión que guarda middleware.Authentication ya validado (sin el prefijo «Bearer »); vacío si
* la petición no pasó por la autenticación
* @param r *http.Request
* @return string
**/
func Token(r *http.Request) string {
	ctx := r.Context()
	return TokenKey.String(ctx, "")
}

/**
* SetDuration
* @param ctx context.Context, duration time.Duration
* @return context.Context
**/
func SetDuration(ctx context.Context, duration time.Duration) context.Context {
	return context.WithValue(ctx, DurationKey, duration)
}

/**
* SetPayload
* @param ctx context.Context, payload et.Json
* @return context.Context
**/
func SetPayload(ctx context.Context, payload et.Json) context.Context {
	return context.WithValue(ctx, PayloadKey, payload)
}

/**
* SetServiceId
* @param ctx context.Context, serviceId string
* @return context.Context
**/
func SetServiceId(ctx context.Context, serviceId string) context.Context {
	return context.WithValue(ctx, ServiceIdKey, serviceId)
}

/**
* SetApp
* @param ctx context.Context, app string
* @return context.Context
**/
func SetApp(ctx context.Context, app string) context.Context {
	return context.WithValue(ctx, AppKey, app)
}

/**
* SetDevice
* @param ctx context.Context, device string
* @return context.Context
**/
func SetDevice(ctx context.Context, device string) context.Context {
	return context.WithValue(ctx, DeviceKey, device)
}

/**
* SetUserID
* @param ctx context.Context, userId string
* @return context.Context
**/
func SetUserID(ctx context.Context, userId string) context.Context {
	return context.WithValue(ctx, UserIDKey, userId)
}

/**
* SetTenantID
* @param ctx context.Context, tenantId string
* @return context.Context
**/
func SetTenantID(ctx context.Context, tenantId string) context.Context {
	return context.WithValue(ctx, TenantIDKey, tenantId)
}

/**
* SetRoleID
* @param ctx context.Context, roleId string
* @return context.Context
**/
func SetRoleID(ctx context.Context, roleId string) context.Context {
	return context.WithValue(ctx, RoleIDKey, roleId)
}

/**
* SetName
* @param ctx context.Context, username string
* @return context.Context
**/
func SetName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, NameKey, name)
}

/**
* SetToken: Guarda el token de la sesión (sin el prefijo «Bearer »), el que lee Token
* @param ctx context.Context, token string
* @return context.Context
**/
func SetToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, TokenKey, token)
}

/**
* TeamID: The team of the request (the team of the session profile, once an authorization middleware set it)
* @param r *http.Request
* @return string
**/
func TeamID(r *http.Request) string {
	ctx := r.Context()
	return TeamIDKey.String(ctx, "")
}
