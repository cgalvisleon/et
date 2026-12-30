package envar

var (
	MSG_CONFIG_NOT_LOAD = "config not loaded"
	MSG_ATRIB_REQUIRED  = "required attribute (%s)"
)

func init() {
	lang := GetStr("LANG", "en")

	if lang == "es" {
		MSG_CONFIG_NOT_LOAD = "configuración no cargada"
		MSG_ATRIB_REQUIRED = "atributo requerido (%s)"
	}
}
