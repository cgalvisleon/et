package utility

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// MinPassword: el largo mínimo de una contraseña que alguien elige
const MinPassword = 6

// emailRe: un correo con algo antes y después de la @ y un punto en el dominio
var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

/**
* NormalizeEmail: El correo en minúsculas y sin espacios; error si no es válido (vacío pasa)
* @param value string
* @return string, error
**/
func NormalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "", nil
	}
	if !emailRe.MatchString(value) {
		return "", errors.New(MSG_INVALID_EMAIL)
	}

	return value, nil
}

/**
* NormalizePhone: El teléfono con el + inicial y solo dígitos (7 a 15); error si no es válido (vacío pasa)
* @param value string
* @return string, error
**/
func NormalizePhone(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}

	var b strings.Builder
	for i, c := range value {
		switch {
		case c >= '0' && c <= '9':
			b.WriteRune(c)
		case c == '+' && i == 0:
			b.WriteRune(c)
		}
	}
	result := b.String()
	if len(strings.TrimPrefix(result, "+")) < 7 || len(result) > 16 {
		return "", errors.New(MSG_INVALID_PHONE)
	}

	return result, nil
}

/**
* HashPassword: El hash (Sha256 en hex) de una contraseña que alguien elige; error si está vacía o es más corta que MinPassword
* @param password string
* @return string, error
**/
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New(MSG_PASSWORD_REQUIRED)
	}
	if len(password) < MinPassword {
		return "", fmt.Errorf(MSG_PASSWORD_TOO_SHORT, MinPassword)
	}

	return Sha256(password), nil
}

/**
* CheckPassword: Si una contraseña corresponde a su hash de HashPassword (comparación en tiempo constante)
* @param hash, password string
* @return bool
**/
func CheckPassword(hash, password string) bool {
	if hash == "" || password == "" {
		return false
	}

	return subtle.ConstantTimeCompare([]byte(hash), []byte(Sha256(password))) == 1
}
