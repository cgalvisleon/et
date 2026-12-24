package utility

import "github.com/cgalvisleon/et/envar"

// Los mensajes de las versiones y de los datos de usuario; en español cuando LANG es es
var (
	MSG_VERSION_INVALID     = "invalid version %q: MAJOR.MINOR.PATCH"
	MSG_VERSION_NOT_GREATER = "the version %s must be greater than the last published one, %s"
	MSG_INVALID_EMAIL       = "invalid email"
	MSG_INVALID_PHONE       = "invalid phone"
	MSG_PASSWORD_REQUIRED   = "the password is required"
	MSG_PASSWORD_TOO_SHORT  = "the password must have at least %d characters"
)

/**
* init: Traduce los mensajes al español cuando LANG es es
**/
func init() {
	if envar.Get("LANG", "en") != "es" {
		return
	}

	MSG_VERSION_INVALID = "versión %q inválida: MAYOR.MENOR.PARCHE"
	MSG_VERSION_NOT_GREATER = "la versión %s debe ser mayor que la última publicada, %s"
	MSG_INVALID_EMAIL = "correo electrónico inválido"
	MSG_INVALID_PHONE = "teléfono inválido"
	MSG_PASSWORD_REQUIRED = "la contraseña es requerida"
	MSG_PASSWORD_TOO_SHORT = "la contraseña debe tener al menos %d caracteres"
}
