package cache

import "github.com/cgalvisleon/et/envar"

var (
	MSG_ATRIB_REQUIRED = "cache, attribute %s is required"
	MSG_UNSUPPORTED_OS = "unsupported os: %s"
	MSG_IN_MEMORY      = "cache: without REDIS_HOST it stays in the memory of this process; use it only with one replica"
)

func init() {
	lang := envar.GetStr("LANG", "en")

	if lang == "es" {
		MSG_ATRIB_REQUIRED = "cache, el atributo %s es requerido"
		MSG_UNSUPPORTED_OS = "sistema operativo no soportado: %s"
		MSG_IN_MEMORY = "cache: sin REDIS_HOST queda en la memoria de este proceso; úsala solo con una réplica"
	}
}
