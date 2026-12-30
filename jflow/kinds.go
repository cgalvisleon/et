package jflow

import (
	"strconv"
	"strings"

	"github.com/cgalvisleon/et/et"
)

// APP_ID: la columna de la app dueña de un flujo o de un recurso en el formato de core-studio (compose.go)
const APP_ID = "app_id"

// MODULE_ID: la columna del módulo de la app al que pertenece un flujo, un paso, un script o una ejecución (opcional: vacío, de la
// app en general)
const MODULE_ID = "module_id"

// Los tipos de un recurso base de datos de un flujo: una base del tenant o la base de una app ({kind: database:app, id,
// name}: el motor la busca por el id o el nombre de la app)
const (
	ResourceDatabase    = "database"
	ResourceAppDatabase = "database:app"
)

// Los tipos de paso (el catálogo step_kind, los de et/jwf)
const (
	KindStepKind  = "step_kind"
	KindTrigger   = "trigger"
	KindAction    = "action"
	KindCondition = "condition"
	KindDelay     = "delay"
	KindBucle     = "bucle"
	KindDatabase  = "database"
	KindData      = "data"
	KindError     = "error"
	KindIaAgent   = "ia_agent"
	KindInfra     = "infrastructure"
)

/**
* jsonOf: Un valor como objeto, si lo es
* @param value any
* @return et.Json, bool
**/
func jsonOf(value any) (et.Json, bool) {
	switch v := value.(type) {
	case et.Json:
		return v, true
	case map[string]any:
		return et.Json(v), true
	}

	return nil, false
}

/**
* compareVersion: Compara dos versiones mayor.menor.parche: -1, 0 o 1
* @param a, b string
* @return int
**/
func compareVersion(a, b string) int {
	partsA := versionParts(a)
	partsB := versionParts(b)
	for i := range partsA {
		if partsA[i] != partsB[i] {
			if partsA[i] < partsB[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

/**
* versionParts: Los tres números de una versión, sin el sufijo de prerelease ni de build
* @param version string
* @return [3]int
**/
func versionParts(version string) [3]int {
	result := [3]int{}
	core, _, _ := strings.Cut(strings.TrimSpace(version), "+")
	core, _, _ = strings.Cut(core, "-")
	for i, part := range strings.SplitN(core, ".", 3) {
		result[i], _ = strconv.Atoi(part)
	}
	return result
}
