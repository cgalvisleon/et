package jflow

import (
	"net/http"
	"net/url"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/request"
	"github.com/cgalvisleon/et/response"
	"github.com/cgalvisleon/et/router"
	"github.com/go-chi/chi/v5"
)

// HooksPath: el prefijo de las rutas de los webhooks de los flujos
const HooksPath = "/hooks"

// handlers: las rutas de jflow sobre un store
type handlers struct {
	store *Store
}

/**
* Mount: Monta en api las rutas de flujos, pasos, scripts, ejecuciones, disparadores y webhooks, con sesión
* @param api *router.Api
**/
func (s *Store) Mount(api *router.Api) {
	h := &handlers{store: s}
	api.AddErrorStatusNotFound(MSG_FLOW_NOT_FOUND, MSG_STEP_NOT_FOUND, MSG_SCRIPT_NOT_FOUND, MSG_INSTANCE_NOT_FOUND, MSG_JOB_NOT_FOUND)
	api.AddErrorStatusForbidden(MSG_NOT_OWNER, MSG_FLOW_NOT_ALLOWED)
	api.AddErrorStatusConflict(MSG_FLOW_TAKEN, MSG_STEP_TAKEN, MSG_SCRIPT_TAKEN)

	// Scripts (antes de /flows/{id})
	api.Session("flows", router.POST, "/flows/scripts/query", "Consultar scripts", api.List(h.queryScripts))
	api.Session("flows", router.POST, "/flows/scripts", "Crear un script", api.Item(http.StatusOK, h.newScript))
	api.Session("flows", router.GET, "/flows/scripts/{id}", "Obtener un script", api.Item(http.StatusOK, h.getScript))
	api.Session("flows", router.PUT, "/flows/scripts/{id}", "Actualizar un script", api.Item(http.StatusOK, h.updateScript))
	api.Session("flows", router.DELETE, "/flows/scripts/{id}", "Eliminar un script", api.Item(http.StatusOK, h.deleteScript))

	// Ejecuciones
	api.Session("flows", router.GET, "/flows/instances/{id}", "Obtener una ejecución", api.Item(http.StatusOK, h.getInstance))
	api.Session("flows", router.POST, "/flows/instances/{id}/run", "Volver a correr una ejecución", api.Item(http.StatusOK, h.runInstance))
	api.Session("flows", router.PUT, "/flows/instances/{id}/status", "Cambiar el estado de una ejecución", api.Item(http.StatusOK, h.statusInstance))

	// Flujos
	api.Session("flows", router.GET, "/flows/model", "Obtener el modelo de flujos", api.Item(http.StatusOK, h.flowsModel))
	api.Session("flows", router.POST, "/flows/query", "Consultar flujos", api.List(h.queryFlows))
	api.Session("flows", router.POST, "/flows/defaults", "Consultar los flujos por defecto", api.List(h.defaultFlows))
	api.Session("flows", router.POST, "/flows/run", "Correr un flujo por su tag", api.Item(http.StatusOK, h.runByTag))
	api.Session("flows", router.POST, "/flows", "Crear un flujo", api.Item(http.StatusOK, h.newFlow))
	api.Session("flows", router.GET, "/flows/{id}", "Obtener un flujo", api.Item(http.StatusOK, h.getFlow))
	api.Session("flows", router.PUT, "/flows/{id}", "Actualizar un flujo", api.Item(http.StatusOK, h.updateFlow))
	api.Session("flows", router.DELETE, "/flows/{id}", "Eliminar un flujo", api.Item(http.StatusOK, h.deleteFlow))
	api.Session("flows", router.PUT, "/flows/{id}/status", "Cambiar el estado de un flujo", api.Item(http.StatusOK, h.statusFlow))
	api.Session("flows", router.PUT, "/flows/{id}/import", "Importar un flujo", api.Item(http.StatusOK, h.importFlow))
	api.Session("flows", router.PUT, "/flows/{id}/public", "Publicar un flujo", api.Item(http.StatusOK, h.publishFlow))
	api.Session("flows", router.POST, "/flows/{id}/run", "Correr un flujo", api.Item(http.StatusOK, h.runFlow))
	api.Session("flows", router.POST, "/flows/{id}/test", "Probar un flujo", api.Item(http.StatusOK, h.testFlow))
	api.Session("flows", router.POST, "/flows/{id}/instances", "Consultar las ejecuciones de un flujo", api.List(h.queryInstances))
	api.Session("flows", router.GET, "/flows/{id}/jobs", "Obtener los jobs de un flujo", api.Items(h.flowJobs))
	api.Session("flows", router.PUT, "/flows/{id}/jobs/{job}/stop", "Pausar un job", api.Item(http.StatusOK, h.stopJob))
	api.Session("flows", router.PUT, "/flows/{id}/jobs/{job}/start", "Reanudar un job", api.Item(http.StatusOK, h.startJob))
	api.Session("flows", router.GET, "/flows/{id}/listeners", "Obtener los oyentes de un flujo", api.Items(h.flowListeners))
	api.Session("flows", router.GET, "/flows/{id}/webhooks", "Obtener los webhooks de un flujo", api.Items(h.flowWebhooks))

	// Pasos
	api.Session("steps", router.GET, "/steps/model", "Obtener el modelo de pasos", api.Item(http.StatusOK, h.stepsModel))
	api.Session("steps", router.POST, "/steps/query", "Consultar pasos", api.List(h.querySteps))
	api.Session("steps", router.POST, "/steps/defaults", "Consultar los pasos por defecto", api.List(h.defaultSteps))
	api.Session("steps", router.POST, "/steps", "Crear un paso", api.Item(http.StatusOK, h.newStep))
	api.Session("steps", router.GET, "/steps/{id}", "Obtener un paso", api.Item(http.StatusOK, h.getStep))
	api.Session("steps", router.PUT, "/steps/{id}", "Actualizar un paso", api.Item(http.StatusOK, h.updateStep))
	api.Session("steps", router.DELETE, "/steps/{id}", "Eliminar un paso", api.Item(http.StatusOK, h.deleteStep))
	api.Session("steps", router.PUT, "/steps/{id}/status", "Cambiar el estado de un paso", api.Item(http.StatusOK, h.statusStep))
	api.Session("steps", router.PUT, "/steps/{id}/import", "Importar un paso", api.Item(http.StatusOK, h.importStep))
	api.Session("steps", router.POST, "/steps/{id}/test", "Probar un paso", api.Item(http.StatusOK, h.testStep))
	api.Session("steps", router.POST, "/steps/{id}/test/{node}", "Probar un nodo de un flujo", api.Item(http.StatusOK, h.testFlowStep))

	// Webhooks
	for _, method := range webhookMethods {
		api.Session("hooks", method, HooksPath+"/*", "Llamar al webhook de un flujo", h.webhook)
	}
}

/**
* param: Un parámetro de la ruta, sin escapar (los ids llevan «:», que llega como %3A)
* @param r *http.Request, key string
* @return string
**/
func param(r *http.Request, key string) string {
	raw := chi.URLParam(r, key)
	if value, err := url.PathUnescape(raw); err == nil {
		return value
	}
	return raw
}

/**
* scoped: El Scope de la petición (Host.ScopeOf)
* @param r *http.Request
* @return Scope, error
**/
func (h *handlers) scoped(r *http.Request) (Scope, error) {
	return h.store.host.ScopeOf(r)
}

/**
* listOf: Una consulta paginada con el Scope y el cuerpo de la petición
* @param r *http.Request, fn func(scope Scope, body et.Json) (et.List, error)
* @return et.List, error
**/
func (h *handlers) listOf(r *http.Request, fn func(scope Scope, body et.Json) (et.List, error)) (et.List, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.List{}, err
	}

	body, err := request.GetBody(r)
	if err != nil {
		body = et.Json{}
	}

	return fn(scope, body)
}

/**
* newFlow: Crear un flujo
**/
func (h *handlers) newFlow(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.NewFlow(scope, body)
}

/**
* updateFlow: Actualizar un flujo
**/
func (h *handlers) updateFlow(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.UpdateFlow(scope, param(r, "id"), body)
}

/**
* statusFlow: Cambiar el estado de un flujo
**/
func (h *handlers) statusFlow(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.StatusFlow(scope, param(r, "id"), body.Str("status"))
}

/**
* importFlow: Importar un flujo
**/
func (h *handlers) importFlow(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.ImportFlow(scope, param(r, "id"), body)
}

/**
* publishFlow: Publicar un flujo
**/
func (h *handlers) publishFlow(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.PublishFlow(scope, param(r, "id"), body.Bool("public"))
}

/**
* getFlow: Obtener un flujo
**/
func (h *handlers) getFlow(r *http.Request, body et.Json) (et.Item, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Item{}, err
	}
	return h.store.GetFlow(param(r, "id"))
}

/**
* deleteFlow: Eliminar un flujo
**/
func (h *handlers) deleteFlow(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.DeleteFlow(scope, param(r, "id"))
}

/**
* flowsModel: Obtener el modelo de flujos
**/
func (h *handlers) flowsModel(r *http.Request, body et.Json) (et.Item, error) {
	return h.store.FlowsDefinition(), nil
}

/**
* queryFlows: Consultar flujos
**/
func (h *handlers) queryFlows(r *http.Request) (et.List, error) {
	return h.listOf(r, func(scope Scope, body et.Json) (et.List, error) {
		return h.store.QueryFlows(scope, QueryOf(body))
	})
}

/**
* defaultFlows: Consultar los flujos por defecto
**/
func (h *handlers) defaultFlows(r *http.Request) (et.List, error) {
	return h.listOf(r, func(scope Scope, body et.Json) (et.List, error) {
		return h.store.DefaultFlows(scope, QueryOf(body))
	})
}

/**
* runByTag: Correr un flujo por su tag
**/
func (h *handlers) runByTag(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	result, err := h.store.RunFlowByTag(scope, body.Str("tag"), body.Json("ctx"))
	if err != nil {
		return et.Item{}, err
	}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* runFlow: Correr un flujo
**/
func (h *handlers) runFlow(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	result, err := h.store.RunFlow(scope, param(r, "id"), body.Str("trigger_id"), body.Str("instance_id"), body.Json("ctx"), body.Json("tags"))
	if err != nil {
		return et.Item{}, err
	}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* testFlow: Probar un flujo
**/
func (h *handlers) testFlow(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	result, err := h.store.TestFlow(scope, param(r, "id"), body.Str("trigger_id"), body.Str("instance_id"), body.Json("ctx"), body.Json("tags"))
	if err != nil {
		return et.Item{}, err
	}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* queryInstances: Consultar las ejecuciones de un flujo
**/
func (h *handlers) queryInstances(r *http.Request) (et.List, error) {
	return h.listOf(r, func(scope Scope, body et.Json) (et.List, error) {
		return h.store.QueryInstances(scope, param(r, "id"), body)
	})
}

/**
* getInstance: Obtener una ejecución
**/
func (h *handlers) getInstance(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.GetInstance(scope, param(r, "id"))
}

/**
* runInstance: Volver a correr una ejecución
**/
func (h *handlers) runInstance(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	result, err := h.store.RunInstance(scope, param(r, "id"), body.Json("ctx"), body.Json("tags"))
	if err != nil {
		return et.Item{}, err
	}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* statusInstance: Cambiar el estado de una ejecución
**/
func (h *handlers) statusInstance(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.StatusInstance(scope, param(r, "id"), body.Str("status"))
}

/**
* flowJobs: Obtener los jobs de un flujo
**/
func (h *handlers) flowJobs(r *http.Request, body et.Json) (et.Items, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Items{}, err
	}
	return h.store.FlowJobs(param(r, "id"))
}

/**
* stopJob: Pausar un job
**/
func (h *handlers) stopJob(r *http.Request, body et.Json) (et.Item, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Item{}, err
	}
	return h.store.SetFlowJob(param(r, "id"), param(r, "job"), false)
}

/**
* startJob: Reanudar un job
**/
func (h *handlers) startJob(r *http.Request, body et.Json) (et.Item, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Item{}, err
	}
	return h.store.SetFlowJob(param(r, "id"), param(r, "job"), true)
}

/**
* flowListeners: Obtener los oyentes de un flujo
**/
func (h *handlers) flowListeners(r *http.Request, body et.Json) (et.Items, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Items{}, err
	}
	return h.store.FlowListeners(param(r, "id"))
}

/**
* flowWebhooks: Obtener los webhooks de un flujo
**/
func (h *handlers) flowWebhooks(r *http.Request, body et.Json) (et.Items, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Items{}, err
	}
	return h.store.FlowWebhooks(param(r, "id"))
}

/**
* newStep: Crear un paso
**/
func (h *handlers) newStep(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.NewStep(scope, body)
}

/**
* updateStep: Actualizar un paso
**/
func (h *handlers) updateStep(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.UpdateStep(scope, param(r, "id"), body)
}

/**
* importStep: Importar un paso
**/
func (h *handlers) importStep(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.ImportStep(scope, param(r, "id"), body)
}

/**
* statusStep: Cambiar el estado de un paso
**/
func (h *handlers) statusStep(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.StatusStep(scope, param(r, "id"), body.Str("status"))
}

/**
* getStep: Obtener un paso
**/
func (h *handlers) getStep(r *http.Request, body et.Json) (et.Item, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Item{}, err
	}
	return h.store.GetStep(param(r, "id"))
}

/**
* deleteStep: Eliminar un paso
**/
func (h *handlers) deleteStep(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	return h.store.DeleteStep(scope, param(r, "id"))
}

/**
* stepsModel: Obtener el modelo de pasos
**/
func (h *handlers) stepsModel(r *http.Request, body et.Json) (et.Item, error) {
	return h.store.StepsDefinition(), nil
}

/**
* querySteps: Consultar pasos
**/
func (h *handlers) querySteps(r *http.Request) (et.List, error) {
	return h.listOf(r, func(scope Scope, body et.Json) (et.List, error) {
		return h.store.QuerySteps(scope, QueryOf(body))
	})
}

/**
* defaultSteps: Consultar los pasos por defecto
**/
func (h *handlers) defaultSteps(r *http.Request) (et.List, error) {
	return h.listOf(r, func(scope Scope, body et.Json) (et.List, error) {
		return h.store.DefaultSteps(scope, QueryOf(body))
	})
}

/**
* testStep: Probar un paso
**/
func (h *handlers) testStep(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	result, err := h.store.TestStep(scope, param(r, "id"), body, r.URL.Query().Get("run_id"))
	if err != nil {
		return et.Item{}, err
	}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* testFlowStep: Probar un nodo de un flujo
**/
func (h *handlers) testFlowStep(r *http.Request, body et.Json) (et.Item, error) {
	scope, err := h.scoped(r)
	if err != nil {
		return et.Item{}, err
	}
	result, err := h.store.TestFlowStep(scope, param(r, "id"), param(r, "node"), body, r.URL.Query().Get("run_id"))
	if err != nil {
		return et.Item{}, err
	}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* newScript: Crear un script
**/
func (h *handlers) newScript(r *http.Request, body et.Json) (et.Item, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Item{}, err
	}
	return h.store.NewScript(body)
}

/**
* updateScript: Actualizar un script
**/
func (h *handlers) updateScript(r *http.Request, body et.Json) (et.Item, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Item{}, err
	}
	return h.store.UpdateScript(param(r, "id"), body)
}

/**
* getScript: Obtener un script
**/
func (h *handlers) getScript(r *http.Request, body et.Json) (et.Item, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Item{}, err
	}
	return h.store.GetScript(param(r, "id"))
}

/**
* deleteScript: Eliminar un script
**/
func (h *handlers) deleteScript(r *http.Request, body et.Json) (et.Item, error) {
	if _, err := h.scoped(r); err != nil {
		return et.Item{}, err
	}
	return h.store.DeleteScript(param(r, "id"))
}

/**
* queryScripts: Consultar scripts
**/
func (h *handlers) queryScripts(r *http.Request) (et.List, error) {
	return h.listOf(r, func(scope Scope, body et.Json) (et.List, error) {
		return h.store.QueryScripts(QueryOf(body))
	})
}

/**
* webhook: Atiende una llamada a <HooksPath>/<ruta>: corre el flujo de su webhook y responde su resultado
* @param w http.ResponseWriter, r *http.Request
**/
func (h *handlers) webhook(w http.ResponseWriter, r *http.Request) {
	scope, err := h.scoped(r)
	if err != nil {
		response.HTTPError(w, r, http.StatusUnauthorized, err.Error())
		return
	}

	status, result, err := h.store.CallWebhook(scope, r, chi.URLParam(r, "*"))
	if err != nil && result != nil {
		result["message"] = err.Error()
		response.JSON(w, r, status, result)
		return
	}
	if err != nil {
		response.HTTPError(w, r, status, err.Error())
		return
	}

	response.ITEM(w, r, status, et.Item{Ok: true, Result: result})
}
