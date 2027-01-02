package jflow

import (
	"net/http"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

// Scope: quién pide: su tenant, su módulo, su team (si el proyecto los tiene), su usuario y el Authorization con que llega
type Scope struct {
	TenantId      string
	ModuleId      string
	TeamId        string
	UserId        string
	Authorization string
}

// Run: una ejecución o una prueba en curso, para armar los accesos de sus scripts. Tx: la transacción de un flujo con transacción; nil en
// los demás. Con ella, el Host solo da accesos que escriban en ella o que lean (ClosedInTx para el resto). Work: lo que comparten los flujos de
// esa transacción: el que la abrió y los que llama
type Run struct {
	Scope
	FlowId     string
	InstanceId string
	Tags       et.Json
	Tx         *jsql.Tx
	Work       *TxWork
}

// Host: lo que cada proyecto le da a jflow: de quién es una petición, los codes de sus series y los accesos de los
// scripts (bases, envíos, IA, buckets…); lo que no dé, un paso que lo use falla con su error
type Host interface {
	// ScopeOf: el tenant, el módulo y el usuario de una petición
	ScopeOf(r *http.Request) (Scope, error)
	// Code: el code nuevo de una serie (SerieFlow, SerieStep, SerieScript, SerieInstance)
	Code(tag string) (string, error)
	// Bindings: los accesos de los scripts de una ejecución, además de los de jflow
	Bindings(run Run) map[string]any
}

// Hooks: lo que un proyecto agrega a guardar un flujo; cada uno es opcional
type Hooks struct {
	// Resources: prepara los recursos del config antes de guardarlo (saved es el config guardado; vacío al crear)
	Resources func(config, saved et.Json) error
	// BeforeInsert: dentro de la transacción que crea un flujo (asignarlo a su tenant…)
	BeforeInsert func(tx *jsql.Tx, row et.Json) error
	// Module: revisa el module_id de un flujo, un paso o un script al crearlo o al cambiárselo (vacío: de la app en general)
	Module func(moduleId string) error
	// Changed: un flujo se creó, cambió o se borró
	Changed func(row et.Json)
	// View: cómo se responde una fila de flujo (sin sus secretos); nil: tal cual
	View func(row et.Json) et.Json
	// Query: prepara una consulta de flujos antes de correrla (los filtros propios del proyecto)
	Query func(query Query) (Query, error)
	// Detail: completa un flujo que se responde solo, al leerlo, crearlo o cambiarlo; en las consultas no se llama
	Detail func(row et.Json) (et.Json, error)
}
