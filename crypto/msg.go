package crypto

import "github.com/cgalvisleon/et/envar"

// Los mensajes del cifrado de secretos; en español cuando LANG es es
var (
	MSG_SECRET_REQUIRED = "the secret key is required (SECRET)"
	MSG_SECRET_INVALID  = "the secret can not be decrypted"
)

/**
* init: Traduce los mensajes al español cuando LANG es es
**/
func init() {
	if envar.Get("LANG", "en") != "es" {
		return
	}

	MSG_SECRET_REQUIRED = "se necesita la clave de cifrado (SECRET)"
	MSG_SECRET_INVALID = "el secreto no se puede descifrar"
}
