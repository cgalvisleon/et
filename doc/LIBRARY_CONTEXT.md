# LIBRARY_CONTEXT.md

> Contexto para asistentes de IA (Claude Code, Cursor, ChatGPT, Cline, Windsurf) en proyectos que usan **`github.com/cgalvisleon/et`** (Go 1.26, MIT). Cópialo a la raíz del proyecto consumidor.
>
> Regenerado desde el código el 2026-10-10; revisado el 2026-12-26 (v1.0.57 y `entity`, aún sin publicar). El repo cambia rápido (commits «Backup:»): si una firma no compila, manda `go doc` y `COMPONENT_CATALOG.md`.

# Executive Summary

`et` es una librería modular para microservicios, CLIs y aplicaciones web en Go. Son unos 50 paquetes independientes; cada servicio importa solo los que usa.

Cubre el backend completo: datos (`et.Json`), persistencia SQL multi-motor (`jsql`), HTTP (`router`, `server`, `ettp`), infraestructura (`cache`, `event`), seguridad (`jwt`, `claim`), orquestación (`jwf`, `crontab`, `resilience`, `queue`), scripting (`jwf` con `et.ToJS`), IA (`ia`, `jia`) y mensajería (`brevo`, `infobip`, `aws`, `jwsp`).

Lo consumen `core-studio/api`, `postick/api`, `tick` y otros proyectos del mismo autor.

# Design Philosophy

- **`et.Json` como moneda común**: entradas y salidas son `et.Json`, `et.Item`, `et.Items` o `et.List`.
- **JSON como lenguaje de consulta**: `jsql` recibe descriptores JSON (`select`, `from`, `where`…) además del builder fluido.
- **Configuración por entorno**: los paquetes leen `envar` y conectan una vez en `Load()`.
- **Extensión por interfaces pequeñas**: drivers, stores y triggers los implementa el llamador.
- **Mensajes en `msg.go`** por paquete, no textos sueltos.

# Architecture Overview

```
Aplicación     router · server · frontend · ettp/v2 · ettp/v1 · jrpc · tcp · websocket
Orquestación   jflow · jwf · jia · ia · crontab · resilience · queue · service · report
Persistencia   entity · jsql (+ drivers) · jstore · cache · dt · mem · ephemeral · graph
Mensajería     event (NATS) · senders · aws · brevo · infobip · jwsp
Base           et · envar · logs · stdrout · reg · strs · utility · crypto · timezone · validator · msg
```

Detalle de dependencias y flujos en `ARCHITECTURE_SUMMARY.md`.

# Core Components

| Componente | Para qué |
| --- | --- |
| `et` | `Json` con accesores tipados y rutas anidadas; `Item`, `Items`, `List`; condiciones que dan lo mismo en memoria (`EvaluateObject`, `From(...).Where(...)`) que en SQL. Reglas en `et/spec.md`. |
| `jsql` | Modelos, DDL, consultas, comandos con `RETURNING`, triggers Go/JS, relaciones (en lotes), series. Drivers: postgres, sqlite, mysql, mssql, oracle, josefina. |
| `jstore` | Store binario por id denso (`Insert`, `Update`, `Delete`, `Batch`, `Read`, `ReadMany`, índices, `Snapshot`, `Begin`), con el índice en disco y escrituras concurrentes que comparten cada fsync. |
| `tcp`, `websocket` | Cliente/servidor TCP con hub, y pub/sub por WebSocket. |
| `router` | API HTTP por servicio con catálogo de endpoints y envoltorios `Item`/`Items`/`List`. |
| `ettp/v2` | API gateway con rutas sincronizadas por NATS. |
| `frontend` | Servidor seguro de un SPA construido que se registra solo en el gateway, con proxy BFF opcional y un modo sesión (cookie `HttpOnly` en vez del token, CSRF, eventos por SSE). |
| `entity` | Entidades del negocio sobre un modelo `jsql`: atributos, condiciones, estados, comportamientos, atributos calculados, vencimiento, procesos de plugins e histórico definidos como datos (sin publicar). |
| `report` | Reportes desde una definición JSON (parámetros, fuentes, plantilla Handlebars) a pdf, xlsx, docx, json, csv y html. |
| `crypto` | Secretos cifrados con AES-256-GCM y la clave de `SECRET`. |
| `jflow` | Flujos, pasos, scripts y ejecuciones guardados con `jsql` y ejecutados por `jwf`, con disparadores y rutas HTTP. El proyecto implementa `jflow.Host`. |
| `cache`, `event` | Redis y NATS: `Load()` (`REDIS_HOST`, o la memoria del proceso sin él; exige `NATS_HOST`) o `LoadTo(Params)` para una conexión propia. |
| `senders` | Envíos por proveedor (`New`), plantillas de WhatsApp y lectura de buzones IMAP (`NewReceiver`). |
| `jwt`, `claim`, `middleware` | Tokens, claims y autenticación HTTP. |
| `jwf` | Workflows en memoria con pasos Go o JS y reintentos. En un script, `params` y `ctx` son objetos dinámicos (`params.email`, `ctx.total = 5`, `JSON.stringify(ctx)`, y siguen `.str("x")`, `.set({...})`…); `console.*` va al log del servidor y a `OnLog` de la instancia o del paso; un paso suelto (`RunScript(nil, ctx)`) devuelve el último valor del script si es un objeto. |
| `crontab`, `resilience`, `queue` | Tareas programadas, reintentos y lotes. |
| `ia`, `jia` | RAG multitenant y agentes OpenAI. |

# Public APIs

La lista completa está en `COMPONENT_CATALOG.md`. Las entradas más usadas:

```go
// Datos
data.Str("user", "name"); data.ValInt(0, "age"); data.Set("k", v)

// jsql
db, _ := jsql.Load()
m, _ := db.DefineModel(schema, name, version, userId)   // + DefineColumn/DefineUnique/DefineAttrib/DefineHidden
m.Init()
m.Insert(data).One(); m.Update(data).Where(cond).One(); m.Upsert(data).Where(cond).One(); m.Delete().Where(cond).Exec()
m.Select(fields...).Where(cond).OrderBy(f, true).Limit(page, rows)
db.Query(et.Json{...})                                   // consulta o comando en JSON

// Condiciones en memoria (mismas reglas que SQL: AND antes que OR, like con % y _)
conds, _ := et.ToConditions([]et.Json{{"status": et.Json{"eq": "active"}}, {"or": et.Json{"vip": et.Json{"eq": true}}}})
ok := et.EvaluateObject(row, conds)

// HTTP
api := router.NewApi(name, path, host, port, rpc, version)
api.Protected(group, router.GET, path, name, api.Item(http.StatusOK, fn))
request.GetBody(r); request.URLParam(r, "id").Str()
response.ITEM(w, r, status, item); response.HTTPError(w, r, status, msg)

// Infraestructura
cache.Load(); cache.Set(k, v, ttl); v, ok, err := cache.Get(k, def)
event.Load(); event.Publish(ch, data); event.Subscribe(ch, fn)

// Orquestación
wf, _ := jwf.New(id); wf.NewFlow(tag, name, version, ownerId, userId).Step(tag, title, fn)
crontab.Load(tag, store); crontab.CronJob(tag, ownerId, spec, repetitions, params, fn)
q := queue.New[T](size, maxEvents, period, handler)
```

# Recommended Patterns

- **Servicio HTTP**: `cmd/<name>/main.go` → `internal/services/<name>` (conecta cache/event/db) → `pkg/<name>` (router, handlers, middleware) → `internal/models` (lógica). Plantillas en `NEW_PROJECT_GUIDE.md`.
- **Handlers delgados**: `api.Item(status, fn)` / `api.List(fn)` envuelven funciones `func(r, body) (et.Item, error)`.
- **Modelos con `_source`**: los campos opcionales viven como atributos JSON; no hace falta migrar columnas.
- **Comandos con límite**: `Update`/`Delete` afectan hasta `DB_RECORD_LIMIT` (1000); `Limit(0)` = todas.
- **Errores comparables**: `errors.Is(err, jsql.ErrRecordAlreadyExists)`, `errors.Is(err, jsql.ErrInvalidData)` (un dato que no cumple el `Validate` de su columna).

# Anti Patterns

- Usar `map[string]interface{}` en lugar de `et.Json`.
- Escribir `json.Marshal` + `w.Write` en lugar de `response.*`.
- Concatenar SQL a mano fuera de un driver.
- Llamar `cache.Load()`/`event.Load()` en cada request.
- Copiar ejemplos con APIs eliminadas: `jval`, `stores`, `cache.New`, `event.New`, `jsql.Store`, `jsql.Def`, `jwf.Load`, `jwf.Store`, `NewFloW`, `resilience.New(store)`, `cache.ErrNotFound`.
- Confiar en `dt` sin `PRODUCTION=true` (no guarda ni lee la caché) o usar `jsql.LoadDb` sin llamar `Init` después (reconstruye la `DB` sin conectarla).
- Configurar `DB_TENANT_ID` o `DB_POOL_CONN_LIFETIME`: `jsql` no los lee (las de pool son `DB_POOL_LIFETIME` / `DB_POOL_IDLE_TIME`).
- Filtrar en memoria contando con el orden de izquierda a derecha: `a OR b AND c` es `a OR (b AND c)`, como en SQL.
- Usar `*` como comodín de `like`: funciona, pero lo estándar es `%` y `_`.

# Extension Points

| Necesidad | Contrato | Dónde |
| --- | --- | --- |
| Nuevo motor SQL | `jsql.Driver` (+ `jsql.Tester` opcional) | `jsql/drivers/<nombre>`, registro en `init()` |
| Lógica antes/después de un comando | `jsql.TriggerFunction func(tx *Tx, old, new et.Json) error` o script JS | `Model.BeforeInsert(...)`, `DefineBeforeInsert(name, code, version)` |
| Campo calculado | `jsql.CalcFunction` o script JS | `DefineCalcFunc`, `DefineCalc` |
| Campo que sale de una API REST | `jsql.TagConfig` | `DefineTag`, `Query.Auth`, `TestTag` |
| Flujos guardados de un proyecto | `jflow.Host` (+ `jflow.Hooks` opcional) | `jflow.Define(db, schema, host)` |
| Fuente de datos de un reporte | `report.Source{Check, Rows}` | `report.RegisterSource(kind, source)` |
| Sesión de un SPA contra tu plataforma | `frontend.Authenticator` (+ `frontend.Topics` opcional) | `frontend.Config.Session` |
| Aviso de cambios de una entidad | `func(entity.Change)` | `entity.Options.OnChange` |
| Persistencia de cron / agentes / scripts | `crontab.Store`, `jia.Store` | implementación propia |
| Persistencia de workflows | `WorkFlow.OnChange(fn)` / `Flow.OnChange(fn)` | hook |
| Skill de agente | `jia.Skill` | `jia.NewApiSkill(...)` o propia |
| Autenticación / autorización | `func(http.Handler) http.Handler` | `api.UseAuthentication`, `api.UseAuthorization` |

# AI Development Rules

1. Prefiere `et` antes que cualquier dependencia externa.
2. Reutiliza componentes existentes; no dupliques lo que ya está en el catálogo.
3. Sigue los patrones de arquitectura de `et` (capas, `Load()`, `msg.go`).
4. Justifica por escrito cualquier decisión de no usar `et`.
5. Prefiere extender una abstracción existente antes que crear una nueva.
6. Prioridad: usar → extender → adaptar → implementar → dependencia externa.

# Code Generation Guidelines

- Código entendible, mantenible y escalable por un humano: nombres claros, funciones cortas, cada regla en un solo lugar.
- GoDoc en inglés y **resumido** (una o dos líneas: qué hace y, si no es obvio, por qué; sin narrar el código ni la historia del arreglo). En este repo predomina el estilo `/** ... @param ... @return ... **/`; imita el archivo vecino.
- `gofmt -w .` antes de terminar.
- Nombres de constantes de mensaje `MSG_*` en `msg.go`.
- Responde `http.StatusCreated` en los POST que crean.
- Verifica firmas con `go doc github.com/cgalvisleon/et/<paquete>`.

# Dependency Decision Matrix

| Capacidad | Usa `et` | Alternativa externa | Cuándo la externa |
| --- | --- | --- | --- |
| ORM / SQL builder | `jsql` | gorm, sqlx, squirrel | Motor no soportado o SQL muy específico |
| Router HTTP | `router`, `server` | gin, echo | Nunca en servicios de este ecosistema |
| Validación | `validator` | go-playground/validator | Validación por tags de struct |
| Caché | `cache`, `mem` | go-redis directo | Comandos Redis no expuestos |
| Pub/Sub | `event` | nats.go directo | JetStream u opciones avanzadas |
| JWT | `jwt`, `claim` | golang-jwt directo | Algoritmos distintos de HS256 |
| Cron | `crontab` | robfig/cron | Sin NATS disponible |
| Reintentos | `resilience` | cenkalti/backoff | Backoff exponencial con jitter |
| Workflows | `jwf` | Temporal | Durabilidad fuerte entre reinicios |
| JS embebido | `jwf.Run` / `jwf.RunCode` con `et.ToJS`/`et.FromJS` | goja directo | Nunca |
| LLM | `ia`, `jia` (OpenAI) | SDK de otro proveedor | Proveedor distinto de OpenAI |
| Excel / CSV | `xls`, `csv` | excelize directo | Formato o estilos avanzados |
| Reportes y PDF | `report` | — | — |
| Cifrar secretos | `crypto` | `crypto/aes` directo | Otro formato o algoritmo |

# Migration Guide

| Antes | Ahora |
| --- | --- |
| `jval.*` | `validator.New().Field(...)...Validate(body)` |
| `config.*` | `envar.Get*` (hoy `config/` es un esqueleto vacío) |
| `jsql.Store`, `jsql.DefineStore`, `stores.*` | Eliminados; usa un modelo `jsql` propio |
| `cache.New(Params)`, `event.New(Params)` | `cache.LoadTo(Params)`, `event.LoadTo(Params)` |
| `jsql.Def{...}` | `jsql.Define{...}` |
| `jwf.New(db, id, userId)`, `jwf.Load`, `jwf.Store` | `jwf.New(id)` + `OnChange` para persistir |
| `wf.NewFloW(tag, title, version, userId)` | `wf.NewFlow(tag, name, version, ownerId, userId)` |
| `wf.Run(tag, trigger, id, projectId, code, …)` | `wf.Run(tag, triggerTag, id, code, ctx, tags, await, userId)` |
| `resilience.New(store)` | `resilience.New()` |
| `cache.Get` → `(valor, error)` + `cache.ErrNotFound` | `(valor, existe, error)` |
| `api.Public(method, path, name, h)` | `api.Public(group, method, path, name, h)` |
| `DB_TENANT_ID`, `DB_POOL_CONN_LIFETIME`, `DB_POOL_CONN_IDLE_TIME` | Ya no se leen; pool: `DB_POOL_*` en todas las conexiones |
| `wsp/`, `workflow/`, `instances/` | `jwsp/`, `jwf/` |
| `jtcp/`, `jws/` | `tcp/`, `websocket/` |
| `jrex`, `jcli` | `jwf.Run` / `jwf.RunCode` |
| `like` con `*` | `like` con `%` y `_` (`*` sigue como alias) |
| `Wheres.AdddResult` | `Wheres.AddResult` |

# Examples

```go
// Servicio con router + jsql
db, _ := jsql.Load()
users, _ := db.DefineModel("public", "users", 1, "system")
users.DefineUnique("email", et.TEXT, "")
users.Init()

api := router.NewApi("users", "/api/users", "localhost", 3000, 4000, 1)
api.UseAuthentication(middleware.Authentication)
api.Protected("users", router.POST, "/", "Create user", api.Item(http.StatusCreated,
    func(r *http.Request, body et.Json) (et.Item, error) {
        ok, err := validator.New().Field("email").Required().IsEmail().Validate(body)
        // en un script de jwf: try { validator().field("email").required().isEmail().validate(params) } catch (e) { … }
        // o desde un JSON guardado: v, err := validator.New().ByJson(et.Json{"fields": et.Json{"email": et.Json{"required": true, "is_email": true}}})
        if !ok {
            return et.Item{}, err
        }
        return users.Insert(body).One()
    }))
http.ListenAndServe(":3000", api.Router)
```

```go
// Workflow
wf, _ := jwf.New("")
wf.OnChange(func(data et.Json) error { return saveWorkflow(data) })
wf.NewFlow("signup", "Sign up", "1.0.0", ownerId, userId).
    Step("signup", "create", createUser).
    Step("signup", "notify", notify)
result, err := wf.Run("signup", "signup", reg.GetULID(""), "", et.Json{"email": email}, et.Json{}, true, userId)
```

# Future Project Context

Pega este bloque en el `CLAUDE.md` del proyecto consumidor:

```
Este proyecto usa github.com/cgalvisleon/et. Antes de agregar dependencias,
busca la capacidad en LIBRARY_CONTEXT.md y COMPONENT_CATALOG.md de et.
Datos: et.Json. SQL: jsql (+ driver por import). HTTP: router + request/response.
Infra: cache.Load() / event.Load() una vez al arrancar. Mensajes en msg.go.
Verifica firmas con `go doc github.com/cgalvisleon/et/<paquete>`.
```
