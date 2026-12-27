package jwt

import (
	"errors"
	"fmt"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/claim"
	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/msg"
)

/**
* Invariants of the jwt package.
*
* The cache holds one token per app:device:userId (GetKey); a new token for the same key
* replaces the previous one.
* Validate returns (nil, nil) when the token is well formed but its key is not in the cache
* (expired or deleted): callers must check both values.
* A valid token different from the stored one deletes the key, so the stored session ends too.
* RenewToken stores the new token twice (NewToken already stores it).
**/

/**
* GetKey: Builds the cache key of a token.
* @param app, device, userId string
* @return string
**/
func GetKey(app, device, userId string) string {
	return fmt.Sprintf("%s:%s:%s", app, device, userId)
}

/**
* NewToken
* @param app, device, userId, name string, payload et.Json, duration time.Duration
* @return string, error
**/
func NewToken(app, device, userId, name string, payload et.Json, duration time.Duration) (string, error) {
	if err := cache.Load(); err != nil {
		return "", errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	result, err := claim.NewToken(app, device, userId, "", "", name, payload, duration)
	if err != nil {
		return "", err
	}

	key := GetKey(app, device, userId)
	cache.Set(key, result, duration)

	return result, nil
}

/**
* NewAuthentication
* @param app, device, userId, name string, duration time.Duration
* @return string, error
**/
func NewAuthentication(app, device, userId, name string, duration time.Duration) (string, error) {
	if app == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "app")
	}
	if device == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "device")
	}
	if userId == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "userId")
	}
	if name == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "name")
	}

	return NewToken(app, device, userId, name, et.Json{}, duration)
}

/**
* NewAuthorization
* @param app, device, userId, name, tenantId, roleId string, duration time.Duration
* @return string, error
**/
func NewAuthorization(app, device, userId, name, tenantId, roleId string, duration time.Duration) (string, error) {
	return NewAuthorizationWith(app, device, userId, name, tenantId, roleId, et.Json{}, duration)
}

/**
* NewAuthorizationWith: NewAuthorization with a payload in the claim (the middleware puts it in request.Payload)
* @param app, device, userId, name, tenantId, roleId string, payload et.Json, duration time.Duration
* @return string, error
**/
func NewAuthorizationWith(app, device, userId, name, tenantId, roleId string, payload et.Json, duration time.Duration) (string, error) {
	if app == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "app")
	}
	if device == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "device")
	}
	if userId == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "userId")
	}
	if name == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "name")
	}
	if tenantId == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "tenantId")
	}
	if roleId == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "roleId")
	}
	if err := cache.Load(); err != nil {
		return "", errors.New(msg.MSG_NOT_CACHE_SERVICE)
	}

	result, err := claim.NewToken(app, device, userId, tenantId, roleId, name, payload, duration)
	if err != nil {
		return "", err
	}

	key := GetKey(app, device, userId)
	cache.Set(key, result, duration)

	return result, nil
}

/**
* NewAppToken
* @param app, device string, duration time.Duration
* @return string, error
**/
func NewAppToken(app, device string, duration time.Duration) (string, error) {
	if app == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "app")
	}
	if device == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "device")
	}

	return NewToken(app, device, app, app, et.Json{}, duration)
}

/**
* NewEphemeralToken
* @param app, device, userId, name string, duration time.Duration
* @return string, error
**/
func NewEphemeralToken(app, device, userId, name string, duration time.Duration) (string, error) {
	if app == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "app")
	}
	if device == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "device")
	}
	if userId == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "userId")
	}
	if name == "" {
		return "", fmt.Errorf(msg.MSG_ATRIB_REQUIRED, "name")
	}

	maxDuration := time.Duration(envar.GetInt("JWT_EPHEMERAL_DURATION", 15)) * time.Minute
	if duration > maxDuration {
		duration = maxDuration
	}

	return NewToken(app, device, userId, name, et.Json{}, duration)
}

/**
* GetToken
* @param key string
* @return string, bool, error
**/
func GetToken(key string) (string, bool, error) {
	return cache.Get(key, "")
}

/**
* DeleteToken
* @param app, device, sessionID string
* @return error
**/
func DeleteToken(app, device, sessionID string) error {
	key := GetKey(app, device, sessionID)
	_, err := cache.Delete(key)
	if err != nil {
		return err
	}

	return nil
}

/**
* DeleteTokenByToken
* @param token string
* @return error
**/
func DeleteTokenByToken(token string) error {
	parce, err := claim.ParseToken(token)
	if err != nil {
		return err
	}

	app := parce.App
	device := parce.Device
	userId := parce.UserID
	return DeleteToken(app, device, userId)
}

/**
* Validate: Parses the token and checks it is the one stored for its key.
* Returns (nil, nil) when the key is not in the cache; a token replaced by a newer one is rejected and the newer one stays valid.
* @param token string
* @return *claim.Claim, error
**/
func Validate(token string) (*claim.Claim, error) {
	clm, err := claim.ParseToken(token)
	if err != nil {
		return nil, err
	}

	app := clm.App
	device := clm.Device
	userId := clm.UserID
	key := GetKey(app, device, userId)
	val, exists, err := GetToken(key)
	if err != nil {
		return nil, err
	}

	if !exists {
		return nil, nil
	}

	if val != token {
		return nil, errors.New(msg.MSG_TOKEN_INVALID)
	}

	return clm, nil
}

/**
* SetToken
* @param app, device, sessionID, token string, duration time.Duration
* @return error
**/
func SetToken(app, device, sessionID, token string, duration time.Duration) error {
	key := GetKey(app, device, sessionID)
	if duration < 0 {
		cache.Delete(key)
		return errors.New(msg.MSG_TOKEN_EXPIRED)
	}

	cache.Set(key, token, duration)

	return nil
}

/**
* RenewToken: Gives a new token with the same data (tenant and role too) for the one stored; one that expired or was
* deleted is not renewed
* @param token string, duration time.Duration
* @return string, error
**/
func RenewToken(token string, duration time.Duration) (string, error) {
	clm, err := Validate(token)
	if err != nil {
		return "", err
	}
	if clm == nil {
		return "", errors.New(msg.MSG_TOKEN_EXPIRED)
	}

	app := clm.App
	device := clm.Device
	userId := clm.UserID
	result, err := claim.NewToken(app, device, userId, clm.TenantID, clm.RoleID, clm.Name, clm.Payload, duration)
	if err != nil {
		return "", err
	}

	key := GetKey(app, device, userId)
	cache.Set(key, result, duration)
	return result, nil
}

// DeleteTokeByToken: Deprecated: use DeleteTokenByToken.
func DeleteTokeByToken(token string) error {
	return DeleteTokenByToken(token)
}
