# ET: Librería de servicios y herramientas en Go

> [English version](../README.md)

## Instalación

Requiere Go 1.26. Agrega el módulo e importa solo los paquetes que uses:

```bash
go get github.com/cgalvisleon/et@latest
go get github.com/cgalvisleon/et@v1.0.59
```

Para crear un servicio nuevo, corre el generador dentro de una carpeta que ya tenga su `go.mod` (`go mod init <módulo>`); pregunta qué crear (Project, Microservice, Modelo, Rpc) y al final corre `go mod tidy`:

```bash
go run github.com/cgalvisleon/et/cmd/create@latest go
```

```go
import (
    "github.com/cgalvisleon/et/et"
    "github.com/cgalvisleon/et/jsql"
    _ "github.com/cgalvisleon/et/jsql/drivers/postgres" // los drivers SQL se registran solos al importarse
)
```

## Qué es

Una librería modular para microservicios, CLIs y aplicaciones web en Go. Cada directorio es un paquete independiente; no hay un punto de entrada central. Módulo `github.com/cgalvisleon/et`, licencia MIT.

`et.Json` (`map[string]interface{}`) es la moneda común: casi toda la API lo recibe o lo devuelve.

Los paquetes de infraestructura (`cache`, `event`, `jsql`) leen su configuración de variables de entorno y se conectan una sola vez en `Load()`; las llamadas siguientes no hacen nada.

## Actualizar a v1.0.53

- `router.Publish` / `router.With` ya no anteponen `Route.PackageName` a `Route.Path`: pon la ruta completa en la ruta.
- Los modelos de `jsql` exigen un esquema. En SQLite, MySQL y Oracle la tabla se llama `schema_nombre` (antes SQLite usaba el nombre a secas), así que las bases SQLite existentes necesitan renombrar sus tablas.
- `cache.Get*` devuelven `(valor, existe, error)`; `cache.ErrNotFound` ya no existe.
- `jwf.New(id)` recibe solo el id; los flujos se persisten mediante `OnChange`.
- Scripts de jsql (goja): `where` de un modelo, consulta o comando recibe una condición en JSON o una lista (`[{status: {eq: "active"}}, {and: {age: {more: 18}}}]`); ya no hay `and`/`or`. Sirve un objeto a secas (`{status: {eq: "active"}}`) o dentro de `where`.
- `router.Api.Public` / `Session` / `Protected` reciben `group` primero.

## Cambios después de v1.0.53

- Las condiciones se evalúan en memoria como en SQL: `AND` liga más que `OR`, y una condición sin conector después de la primera es un `AND` (antes se ignoraba en memoria). Revisa los filtros en memoria que dependían del orden de izquierda a derecha.
- `like` en memoria acepta `%` y `_` y no distingue mayúsculas; `*` sigue valiendo como `%`.
- `et.Wheres.AdddResult` queda obsoleto: usa `AddResult`.
- Las claves del límite de peticiones de `router` son `ratelimit:<MÉTODO>:<ruta>`; las claves viejas sin TTL se pueden borrar a mano.
- `jsql` tiene un sexto driver, `josefina`, que se conecta al protocolo Postgres de Josefina.
- `db.Query` con `from` (y el `to` de los joins) alcanza cualquier tabla de la base: un modelo que este proceso no definió se lee del catálogo de la base cuando la referencia trae esquema (`schema.model`), para consultas y para `insert`/`update`/`delete`/`upsert`/`bulk`.
- `db.Query` corre programas: `{"steps": {"const", "vars", "do": [...]}}` ejecuta una lista de descriptores en una transacción con `{{variables}}`, `as`, `set`, `if`/`then`/`else`, `for` al estilo de Go (range, contador, while, `break`, `continue`, con tope), subconsultas `{"query": {...}}` como valores, `script` (JavaScript) y `return`/`error`.
- Un `select` con dos campos que dan el mismo nombre (`C.name`, `P.name`) ahora falla en lugar de que un valor pise al otro sin avisar: nombra uno con `campo:alias`.
- Búsqueda de texto: un modelo declara `searches` (`{"name": "fts", "fields": ["name", "tags"], "lang": "simple"}`, o `model.DefineSearch`) y un where pide `{"fts": {"search": "bomba agua -diesel"}}` (palabras, `"frase"`, `-excluida`, `or`); `"orders": [{"fts": false}]` ordena por relevancia. Postgres usa un índice GIN de `tsvector` y `ts_rank`, MySQL un índice `FULLTEXT` y `MATCH`; los demás motores buscan con `LIKE`. El índice se crea también en una tabla que ya existe. `"indexes": [{"name": "name", "method": "trgm"}]` agrega un índice `pg_trgm` para `like '%x%'` en Postgres. Detalle en `jsql/spec.md` §6.1.
- `full_text`, la búsqueda de un modelo: `"full_text": ["code", "name", "description", "tags"]`, `"full_text_lang": "es"`, `"full_text_langs": ["en"]` (o `model.DefineFullText(fields...)`, `DefineFullTextLang(lang, langs...)`), y una consulta JSQL (la consulta descrita en JSON) pide `"search": "bomba agua"` o `"search": {"text": "pumps", "lang": "en"}` (`Query.Search(texto, lang...)`, `.search(texto, lang)` en scripts): se une con `AND` a todo el where y, sin `orders`, ordena por relevancia. Sin `full_text` la consulta falla con `MSG_FULLTEXT_UNDEFINED`. El idioma es un código ISO (`es` → `spanish`, `en` → `english`…; uno desconocido es `simple`), también en el operador: `{"fts": {"search": {"text": "…", "lang": "en"}}}`.
- **Cambio de comportamiento:** el idioma por omisión de una búsqueda es `spanish` (era `simple`; `DB_SEARCH_LANG` lo cambia). Postgres construye un índice GIN por idioma declarado, los crea y borra con `CREATE/DROP INDEX CONCURRENTLY` fuera de transacción (sin bloquear escrituras), rehace uno inválido y borra los índices de búsqueda que hizo jsql y que ya no usa ninguna búsqueda; MySQL usa `ALGORITHM=INPLACE, LOCK=SHARED` (las escrituras esperan mientras se construye un `FULLTEXT`). `DB_SEARCH_INDEXES=off` lo apaga al iniciar y `db.ApplySearchIndexes(model)` los aplica a mano.
- **Retirado:** el motor `store` (F-23), `cmd/store` y `cmd/storecheck`. El store por id denso es `jstore` (v4: `Insert`, `Update`, `Delete`, `Exists`, `Read`, `ReadFrom`, `Compact`, `Doctor`). El código que importa `github.com/cgalvisleon/et/store` necesita la v1.0.53 o anterior, o pasarse a `jstore`.
- Seguridad de `jsql` (F-67): `db.QueryUntrusted(json, jsql.QueryOptions{...})` corre JSQL que viene de un cliente o de un agente con límites (ver «JSQL no confiable» más abajo); `db.Query` no cambia. Arreglos que mantienen el SQL de una entrada válida: MySQL escapa la barra invertida en los argumentos de `db.Sql` y en `drop`/`create`/`alter` de usuarios y bases; los valores INT/FLOAT que no son números se citan en vez de escribirse crudos; un valor agregado solo toma un campo; los nombres del DDL deben ser letras, dígitos y `_` y los defaults se citan por tipo; `ReadOnlyQuery` rechaza `query_to_xml`, `set_config`, `pg_advisory_*`, `dblink*`, `lo_*`… y acepta `ReadOnly.Role`; postgres y josefina conectan con `standard_conforming_strings=on`; `DB.ToJson()` y el `getParams()` de los scripts muestran la contraseña como `***`.
- **Rompe compatibilidad:** `cache.New(Params)` y `event.New(Params)`, que abren una conexión propia, ahora son `cache.LoadTo(Params)` y `event.LoadTo(Params)`.
- **Retirado:** `stores` (instancias, autorización, configuración por tenant, estado de formularios); sin reemplazo en `et`: define tus propios modelos `jsql`.
- **Cambio de comportamiento:** `cache.Load()` devuelve un error si `REDIS_HOST` está vacío (solo de v1.0.54 a v1.0.57: después de v1.0.57 vuelve a usar la memoria del proceso y lo avisa en el log, para una sola réplica). `event.Load()` también necesita `NATS_HOST`.
- Campos tag de `jsql`: una columna cuyo valor sale de una llamada REST armada con la fila (ver «Campos tag» más abajo).
- `jflow` (nuevo): flujos, pasos, scripts y ejecuciones guardados con `jsql` y ejecutados por `jwf`, con disparadores de cron, evento y webhook.
- `frontend` (nuevo, v1.0.55): servidor seguro de un SPA construido que se registra solo en el gateway.
- **Go 1.26** (v1.0.55): `go.mod` pide `go 1.26.0` por `excelize/v2` v2.11.1. Los proyectos y las imágenes con Go 1.25 deben pasar a un Go 1.26 al día.
- v1.0.56 (F-89): `report` (nuevo: el motor de reportes de core-studio y cstudio — contrato v1, Handlebars, gráficos y códigos de barras en SVG, pdf/xlsx/docx/json/csv/html, fuentes por interfaz); `crypto` (nuevo: secretos AES-256-GCM con `SECRET`, `v1:`/`enc:` + base64, `KeyHint`); series del proceso en `jsql` (`UseSeries`, `NewSerie`, `GenSerie`, `GenSerieTx`, `Series.DefineCode`/`SyncSeries`/`CodeOnInsert`) y políticas de lectura (`QueryRead`, `ReadPolicy`); versiones en `utility` (`Semver`, `NextVersion`, `NextPatch`, `CompareVersion`, `ValidVersion`) y datos de usuario (`NormalizeEmail`, `NormalizePhone`, `HashPassword`, `CheckPassword`).
- **Cambio de comportamiento** (v1.0.56, F-89): `Series.GenSerie`/`GenValue` bloquean la fila del tag antes de incrementarla; antes, llamadas concurrentes podían dar el mismo code.
- Modo sesión de `frontend` (v1.0.56, F-87): el navegador guarda una cookie firmada `HttpOnly` en vez del token, y los eventos de NATS le llegan por SSE (ver «Modo sesión» más abajo). El modo por omisión (`token`) no cambia.
- `ettp/v2` (v1.0.56): el gateway reenvía cada `Set-Cookie` una vez (antes, dos) y ya no corta un stream de eventos (`text/event-stream`) al cumplirse sus plazos.
- **Seguridad** (v1.0.57): la lista `Deny` del proxy de `frontend` se podía saltar con una ruta de doble codificación (`%2561uth`). Si usas `Deny` con la v1.0.56, actualiza.
- Arreglos sin publicar: `jstore` podía perder las claves de un índice raw tras dos caídas seguidas, en un store de un motor que solo recibe claves de índice (versiones publicadas hasta v1.0.57); `jwt.RenewToken` devuelve un error con un token vencido o borrado en vez de un pánico, y conserva el tenant y el rol; `dt` lee cada tipo como se guardó e informa si no pudo guardar (`Up` ahora devuelve `(*Object, error)`; ya no existen `GetObject` ni `Object.ToString`); una instancia de `jwf` que falla muestra `FAILED` y su error a la vez.
- Sin publicar, `envar`: `Load` recibe ahora un mapa que reemplaza los valores en memoria, así que se llama al arrancar, antes de cualquier `Set*` o `Arg*`; `List` devuelve los valores en memoria; ya no existen la interfaz `Store` ni `GetConfig`; `Get` devuelve su valor por omisión si la variable no existe o está vacía; `GetDuration` toma como segundos un número sin unidad (`SHUTDOWN_DELAY=30`).
- Sin publicar, `jflow`: los pasos y los scripts pueden cambiar su `module_id`, que se revisa con `Hooks.Module`; `RunFlowByTag` devuelve un error si el flujo no tiene Dispatcher (`flow:dispacher:trigger`). `jsql` en PostgreSQL: crear una base que otro proceso acaba de crear ya no es un error.
- Sin publicar (F-92): `entity` (nuevo): registros de un modelo `jsql` con atributos, condiciones, estados, comportamientos, atributos calculados, vencimiento y procesos de plugins definidos como datos (ver «Entidades del negocio» más abajo). También `jflow.Store.CallFlow` (corre otro flujo desde un acceso del host, con la cadena de llamadas) y `DB.ForgetModel` de `jsql` (quita un modelo de la memoria sin tocar su tabla).

## Paquetes

Cada tabla lista la API pública principal de cada paquete. `go doc github.com/cgalvisleon/et/<paquete>` muestra la lista completa.

### Datos base

| Paquete | API pública | Ejemplo |
| --- | --- | --- |
| `et` | `Json` (`Str`, `Int`, `Bool`, `Num`, `Time`, `Json`, `ArrayStr`, `ArrayJson`, `ValStr`, `ValInt`, `Set`, `Put`, `Clear`, `Get`, `Update`, `Clone`, `DeepClone`, `ToString`, `ToObject`), `ToJS`/`FromJS`/`JsonOf`/`GoArg` (un `Json` en scripts de goja: un objeto sobre el mismo mapa, claves como propiedades y sus métodos con su nombre de Go), `Item`, `Items`, `List`, condiciones (`Eq`, `More`, `In`, `Between`, `ToCondition`, `AddCondition`, `EvaluateObject`, `EvaluateValue`, `Fld` (una referencia a un campo, `{field: "nombre"}` en JSON)), `From(items).Where(...).All()` | `data.ValStr("Cali", "user", "city")` |
| `jsql` | `Load`, `LoadTo`, `ConnectTo`, `CreateDB`, `DropDB`, `TestConnection`; `DB.Define`, `DefineModel`, `Query` (JSQL, consultas y comandos en JSON: consultas, comandos, `define`, y `drop`/`truncate`/`create`/`alter` de modelos, schemas, bases y usuarios), `Sql`; `Model.Insert`, `Update`, `Upsert`, `Delete`, `Bulk`, `Select`, `Where`, `WhereByJson`, `DefineValidate`, `DefineTag`; `Query.All`, `One`, `Limit`, `Count`; `NewTx`, `DefineSeries` (`GenSerie`, `GenSerieTx`, `GenValue`, `GenValueTx`); `Bind(source, vars)` (variables `{{name}}`); `Wrapper`, `BindWrapper`, `ToJsMapWrapper` (goja) | `users.Where(jsql.Eq("id", id)).One()` |
| `entity` | `Normalize`, `ModelOf(definition)`, `Validate(definition, model)` → `Report`; `New(name, version, definition, model)` → `Entity` (`Check`, `CheckDo`, `Sample`, `View`, `Flow`, `Params`, `Open`); `DefineHistory`; `RelatedModels`; `Records` (`Create`, `Update`, `Delete`, `Do`, `Get`, `Query`, `History`, `Processes`, `CountExpired`, `Expired`, `Expire`); `InvalidError` con un `Failure` por regla incumplida | `leads.Do(id, "win", params, actor)` |
| `mem` | `Set`, `Get`, `GetStr`, `GetInt`, `GetJson`, `Delete`, `Exists`, `Keys`, `Clear` | `mem.Set("k", "v", time.Minute)` |
| `ephemeral` | `NewInstance(expiration)`, `Set`, `Get`, `Del` | `e := ephemeral.NewInstance(time.Minute)` |
| `dt` | `Up(key, value)` → `(*Object, error)`, `Get(key)` + el método del tipo guardado (`Json`, `Item`, `Int`, `Time`…), `Drop` | `_, err := dt.Up("cfg", et.Json{"a": 1})` |
| `race` | `NewValue(v)`, `Get`, `Set`, `Int`, `Increase`, `Map`, `Range` | `c := race.NewValue(0); c.Increase(1)` |

### HTTP y RPC

| Paquete | API pública | Ejemplo |
| --- | --- | --- |
| `router` | `NewApi(name, path, host, port, rpc, version)`, `Api.Public`, `Protected`, `Session`, `Item`, `Items`, `List`, `UseAuthentication`, `UseAuthorization`, `UseLimitRate` | `api.Protected("users", router.GET, "/users/{id}", "Get user", api.Item(200, getUser))` |
| `server` | `New(name, port)` → `Ettp` (`Mount`, `HandleFunc`, `Use`, `Start`, `Close`); `NewApi` | `srv := server.New("api", 3000); srv.Start()` |
| `frontend` | `New(Config{Name, Path, Port, Host, Dist, Proxy, Security…})` → `Server` (`Start`, `Listen`, `Close`, `Handle`, `Handler`); `MemoryLimiter`, `CacheLimiter`; modo sesión: `Session`, `Authenticator`, `Grant`, `CacheStore`, `MemoryStore`, `Events` | `frontend.New(frontend.Config{Name: "shop-web", Path: "/app/shop", Dist: dist})` |
| `ettp/v2` | `New(name, *Config)` → `Server` (`Public`, `Private`, `SetRouter`, `Use`, `Start`, `Save`, `Reset`) | `ettp.New("gateway", &ettp.Config{Port: 3300})` |
| `ettp/v1` | Gateway anterior: `New(*Config)`, `SetRouter`, `SetProxy`, `SetPortForward`, `PublicRoute`, `PrivateRoute` | — |
| `middleware` | `Authentication`, `Logger`, `Recoverer`, `RequestID`, `AllowAll`, `GetBearerToken`, `NewMetric`, `SetTelemetryOutput` | `r.Use(middleware.Logger)` |
| `request` | Entrada: `GetBody`, `URLParam`, `Query`, `UserID`, `TenantID`; salida: `Get`, `Post`, `Put`, `Delete`, `Fetch`, `…WithTimeout`, `…WithTls` | `body, status := request.Get(url, header)` |
| `response` | `ITEM`, `ITEMS`, `LIST`, `JSON`, `RESULT`, `HTTPError`, `Unauthorized`, `Forbidden`, `Stream` | `response.ITEM(w, r, 200, item)` |
| `jrpc` | `Mount(host, port, services, packageName)`, `Start`, `Call`, `CallJson`, `CallItem`, `CallItems` | `jrpc.CallJson("Users.Get", et.Json{"id": id})` |
| `tcp` | `NewServer(id, name)` / `NewClient(id, name)` (`Listen`, `ConnectTo`, `Send`, `Request`, streams), `NewHub(id, name)` (`LoadServer`, `ConnectTo`, `Send`, `SendTo`, `Heartbeat`), `SetSecurity`, `NewTLS` | `srv, _ := tcp.NewServer("", "api"); srv.Listen(":1377")` |
| `websocket` | `NewServer()` (tópicos, colas, `OnConnect`/`OnSubscribe` que pueden rechazar), `NewClient`/`Connect` → `Client` (`Subscribe`, `Publish`) | `srv.Publish("orders", msg)` |

### Infraestructura

| Paquete | API pública | Ejemplo |
| --- | --- | --- |
| `cache` | `Load`, `LoadTo(Params)` (una conexión propia), `Set`, `SetText` (informa el fallo), `Get`, `GetStr`, `GetInt`, `GetJson`, `GetObject`, `SetObject`, `Delete`, `DeleteByPrefix`, `Incr`, `Exists`, `Expire`, `LPush`, `LRange`, `ObjectSet`/`ObjectGet`, `CollectionPut`/`CollectionFind` | `v, ok, err := cache.Get("key", "")` |
| `event` | `Load`, `LoadTo(Params)` (una conexión propia), `Publish`, `Subscribe`, `Queue`, `Stack`, `Source`, `On`, `Unsubscribe`, `SubscribeWith`, `QueueWith`, `StackWith` (por clave: varios oyentes por canal), `UnsubscribeKey`, `HasKey`, `Close` | `event.Publish("user:created", data)` |
| `graph` | `Load()` → `Conn` (`HealthCheck`, `Close`) | `conn, _ := graph.Load()` |
| `queue` | `New[T](size, maxEvents, period, handler)`, `Push`, `Len`, `Close` | `q.Push(item)` |
| `crontab` | `New(tag, store, opts...)` (instancia; `WithHandler`) o `Load` (global), `CronJob`, `ScheduleJob`, `StopJob`, `StartJob`, `RemoveJob`, `GetJob`, `Http*`; estados `pending`→`scheduled`⇄`running`→`finished`/`failed`, `paused`, `missed`, `canceled`; `LastRun`, `WithRetries`, `WithTimeout`; las réplicas con el mismo tag eligen una líder y la relevan | `crontab.CronJob(tag, owner, "0 * * * *", 0, nil, fn)` |
| `resilience` | `New()`, `LoadInstance(Params)`, `Instance.Run`, `IsDone`, `IsFailed`, `Stop` | `inst, _ := r.LoadInstance(resilience.Params{Fn: send, TotalAttempts: 3})` |
| `jstore` | `Open(Options{Dir, Model, Version})` → `Store` (`Insert`, `InsertMany`, `Update`, `Delete`, `Batch(ops)`, `UpdateIf`, `DeleteIf`, `Exists`, `Len`, `Empty`, `Read(id)`, `ReadMany(ids)`, `ReadFrom(from, limit)`, `ReadOps(from, limit)`, `Retain(op)`, `Gone()`, `Compact(prune)`, `Close`) y `Doctor(opts)`; datos binarios por id denso, un store por modelo, índice en disco (`.ref` paginado), un `.wal` por lote con un fsync, en memoria solo un estado de tamaño fijo, `Insert`/`Update` reciben `any`; índices de campos en disco: ordenado (B+tree copy-on-write, de uno o varios campos, opcionalmente único) y bitmap (`CreateIndex`, `DropIndex`, `Indexes`, `Find`, `Range`, `Count`) (F-64 v4); índices de claves crudas (`IndexRaw`: `IndexPut`, `IndexDel`, `KindIndexPut`/`KindIndexDel` en `Batch`, `ScanRaw`, `RawGet`, `RawValue`, `RawOwner`, `RawCount`, `RawReset`, `RawReady`) (F-65); `OpenEngine(EngineOptions{Dir})` → `Engine` (`Open(model)`, `Stores`, `Batch(ops)` entre stores, `ReadMany(keys)`, `Lens`, `ReadOps`, `Retain`, `Gone`, `Close`) y `DoctorEngine`: muchos stores con un solo líder, un `Op` global y un `.wal` + fsync por lote (F-65); `Snapshot()` → `Snap` (lecturas fijas en un `Op`) y `Begin()` → `Txn` (aislamiento por foto, escrituras en un búfer, `Mark`/`RollbackTo`, `Commit` como un solo comando) (F-65); escrituras diferidas que no esperan el fsync (`Deferred()`, `BatchDeferred`, `CommitDeferred`, `WaitDurable`, `WaitOp`, `DurableOp`) (F-65); los `Op` que tomó un comando (`BatchOps`, `BatchDeferredOps`, `CommitOps`, `CommitDeferredOps` → `Ops{First, Last}`) (F-65) | `id, _ := s.Insert(et.Json{...})` |

### Seguridad

| Paquete | API pública | Ejemplo |
| --- | --- | --- |
| `jwt` | `NewToken`, `NewAuthentication`, `NewAuthorization`, `NewAppToken`, `NewEphemeralToken`, `Validate`, `RenewToken`, `DeleteToken` | `claim, err := jwt.Validate(token)` |
| `claim` | `NewToken`, `NewAuthenticationToken`, `ParseToken`, `Claim.ToJson` | `c, _ := claim.ParseToken(token)` |
| `senders` | Proveedores de envío movidos de core-studio: `New(provider, params)` → `Sender` (`SendSMS`, `SendEmail`, `SendWhatsApp`) para `infobip`, `labsmobile` (SMS), `meta` (WhatsApp Cloud sobre `jwsp`, con su lector del webhook), `gupshup` (WhatsApp), `resend` (correo) y `mock` (anota en la caché del tenant, no envía); `TemplateManager` para las plantillas de WhatsApp; `NewReceiver("imap", params)` lee un buzón | `s, _ := senders.New("infobip", params); s.SendSMS(senders.SMS{To: to, Text: text})` |
| `service` | `LoadSend(tenantId, name, email)` → `Send` (`SendOTPEmail`, `SendOTPSMS`, `VerifyOTP`, `SendEmail`, `SendSMS`, `SendWhatsapp`); `LoadLocalStorage` | `ok, _ := send.VerifyOTP(key, otp)` |
| `utility` | `Hash`/`Match` (bcrypt), `EncryptAES`/`DecryptAES`, `HashSHA256`, `GetOTP`, `ValidEmail`, `ValidPhone`, `ToBase64`; `NormalizeEmail`, `NormalizePhone`, `HashPassword`/`CheckPassword`; `Semver`, `NextVersion`, `NextPatch`, `CompareVersion` | `h, _ := utility.HashPassword(password)` |
| `crypto` | `New(secret, Options{Prefix, Passthrough})` / `FromEnv(opts, names...)` → `Cipher` (`Encrypt`, `Decrypt`, `IsEncrypted`); `Encrypt`/`Decrypt` (`v1:`); `KeyHint`, `Hint` | `c, _ := crypto.FromEnv(crypto.Options{}); s, _ := c.Encrypt(pwd)` |

### Scripting, workflows e IA

| Paquete | API pública | Ejemplo |
| --- | --- | --- |
| `jwf` | `New(id)` → `WorkFlow` (`NewFlow`, `Run`, `GetInstance`, `RunInstance`, `StopInstance`, `OnChange`); `Flow.Step`, `Error`, `AddStep`; `LoadFlow`, `Run` (código, bindings, lecturas → último valor y las variables leídas), `RunCode`, `RunScripts`, `Bindings` (los bindings estándar: console, fetch, cache, event, jrpc…), `Binder`, `GoValue` (un valor de Go para los scripts); `Instance.OnLog` / `Step.OnLog` (consola); `ctx`/`params` en los scripts (`set`, `put`, `view`, `omit`, `get`…) y bindings de estado (`statusActive`, `statusList()`…); `evaluateObject`/`evaluateValue` y referencias a campos (`field`, `sum`, `year`…) | `wf.Run("signup", "signup", "", "", ctx, nil, true, userId)` |
| `jflow` | `Define(db, schema, Host)` → `Store` (`SetHooks`, `Mount`, `SeedSteps`, `NewFlow`, `UpdateFlow`, `RunFlow`, `RunFlowByTag`, `TestFlow`, `StartTriggers`, `StopTriggers`); `ValidateFlow`, `ComposeFlow` | `store.RunFlowByTag(scope, "signup", ctx)` |
| `jia` | `New(tag, store, userId)`, `Load(id, store)` → `Ia` (`SetModelAgent`, `SetContextAgent`, `SetSkillAgent`, `Conversation`, `Embed`, `LoadRouter`); `NewApiSkill` | `conv, _ := ai.Conversation(ctx, "support", to, name, prompt)` |
| `ia` | `Load(db, schema, Config)` → `Rag` (`IngestFile`, `IngestSQL`, `Ask`, `ListDocuments`, `DeleteDocument`, `ListMessages`, `LoadRouter`); `LoadIndex` → `IngestText`, `Search`, `DeleteDocumentsOf`, `DeleteProject` con un `Embedder` (`HttpEmbedder`); `ExtractFile`, `RowsText` | `rag.Ask(ctx, tenant, project, conv, user, "question")` |
| `cmds` | `NewStage`, `NewStep`, `AppendCmd`, `RunOS`, `RunSSH`, `Load(file)` | `cmds.NewStep("build", "").AppendCmd("go build ./...")` |

### Mensajería

| Paquete | API pública | Ejemplo |
| --- | --- | --- |
| `aws` | `NewS3AWS(Params)` (`Uploader`, `UploaderB64`, `UploaderFile`, `Download`, `Delete`; `UploadStream`, `List` y `Open` para archivos grandes en flujo; `Params.Endpoint`/`PathStyle` para servicios compatibles con S3 como MinIO o SeaweedFS), `NewSenderAWS(Params).SendSMS` | `s3.Uploader(bucket, name, "image/png", data)` |
| `brevo` | `SendEmail…`, `SendSms…`, `SendWhatsapp…` (`Transactional` / `Promotional`) | `brevo.SendEmailTransactional(sender, to, subject, html, params)` |
| `infobip` | `NewSenderInfobip(Params)` (`SendSMS`, `SendEmail`, `SendWhatsApp`) | `s.SendSMS([]string{"+57..."}, "Hi {{name}}", params, "Transactional")` |
| `jwsp` | `New(token, phoneNumberId)` → `*Client` (v25.0): `Send(ctx, Message)` (texto, media por id o link, plantilla con componentes reales, botones, lista, cta_url, ubicación, contactos, reacción, `ReplyTo`, `CallbackData`), `MarkRead`, `Templates`/`CreateTemplate`/`UpdateTemplate`/`DeleteTemplate`, `UploadMedia`/`GetMedia`/`DeleteMedia`, `*Error` (`IsReengagement`, `IsRateLimit`), webhooks `VerifyHandler`, `ParseWebhook`, `Handler` (HMAC-SHA256) | `c.Send(ctx, jwsp.TextMessage("57300...", "Hola"))` |

### Utilidades

| Paquete | API pública | Ejemplo |
| --- | --- | --- |
| `envar` | `GetStr`, `GetInt`, `GetInt64`, `GetBool`, `GetFloat`, `GetDuration`, `Set*`, `Arg*`, `Load`, `List`, `Validate` | `port := envar.GetInt("PORT", 3000)` |
| `logs` | `Info`, `Infof`, `Debug`, `Warn`, `Alert`, `Alertf`, `Error`, `Errorf`, `Fatal`, `Panic` | `logs.Errorf("failed: %v", err)` |
| `stdrout`, `color` | `Printl`, `Traces`, `SetStdout`; `Red`, `Green`, `Yellow`, `Blue`… | `fmt.Println(color.Green("ok"))` |
| `validator` | `New()`, `Field`, `Required`, `NotEmpty`, `Min`, `Max`, `Between`, `MinLength`, `MaxLength`, `Pattern`, `Values`, `IsEmail`, `IsPhone`, `IsMobile`, `IsName`, `IsText`, `IsUrl`, `IsUuid`, `IsDate`, `IsSlug`, `IsIdentifier`, `IsTableName`, `NoSqlInjection`, `NoCode`, `Strict`, `IsSQL`, `IsCode`, `Validate`, `ValidateFields`, `ByJson`, `ToJson`, `Wrapper` (goja) | `validator.New().Field("email").Required().IsEmail().Validate(body)` |
| `reg` | `UUID` (v7, ordenable), `ULID`, `XID`, `SID` (11 caracteres, ordenable; nodo de `SID_NODE`), `SIDInt`, `EncodeSID`/`DecodeSID`/`SIDParts`, `NewSIDGenerator(nodo)`, `GenSnowflake` (el SID en 19 dígitos), `GetUUID(id)`, `GenULID(tag)`, `TagULID` | `id := reg.SID() // "0S2ZTw7OCm0"` |
| `strs` | `Format`, `Parse`, `Titlecase`, `Lowcase`, `RemoveAccents`, `Split`, `IsEmpty`, `HtmlToText` | `strs.Parse("Hi {{name}}", vars)` |
| `timezone` | `Now`, `NowStr`, `Add`, `Format`, `Parse`, `Location` | `t := timezone.Now()` |
| `units` | `NewQuantity(val, unit)`, `Load`, `To`, `ToStr` | `q.To(units.UnityKilometer)` |
| `report` | `Definition(config)`, `Data`, `ParamsOf`, `RenderHtml`, `Export`/`ExportFile` (pdf, xlsx, docx, json, csv, html), `Render`, `Document`, `SimplePdf`, `HtmlPdf`, `RowsXlsx`, `RegisterSource`, `Send(…, Sender)`, `CanRun`, `Due`, `JsqlQueryOk`, `BindSql` | `report.Export(def, rep, report.Runner{}, params, "pdf")` |
| `xls`, `csv` | `ReadXls*` / `ReadCsv*` (`GetSheet`, `GetData`, `GetRows`); `NewXls` / `NewCsv` (`ToFile`, `ToWriter`, `ToHttp`) | `csv.NewCsv(rows).ToHttp(w, "report.csv")` |
| `file` | `Load[T]`, `Save`, `LoadOrSave[T]`, `MakeFile`, `MakeFolder`, `NewWatcher` (`OnWrite`, `OnCreate`, `Load`) | `file.Save("cfg.json", cfg)` |
| `iterate` | `Start`, `Segment`, `End` (tiempos) | `iterate.Start("load")` |
| `msg` | Constantes de mensajes compartidas | — |

## Ejemplos de uso

### `et.Json`

Los accesores tipados recorren claves anidadas; las variantes `Val*` reciben un valor por defecto.

```go
data := et.Json{"user": et.Json{"name": "Ana", "age": 30}}
name := data.Str("user", "name")            // "Ana"
age := data.Int("user", "age")              // 30
city := data.ValStr("Cali", "user", "city") // valor por defecto si no existe
data.Set("active", true)
```

El texto JSON se lee de forma tolerante: `et.ToJson`, `Scan`, `Json(clave)`, `Array`/`ArrayJson` también aceptan saltos de línea reales dentro de los textos, texto escapado una vez más (`{\"a\":1}`) o codificado dos veces. Los números conservan su forma: `Str` da `"1"` para un entero y `"3.1"` para `3.10` (sin decimales agregados ni perdidos), los enteros mayores que 2^53 se mantienen exactos (`int64`), y `ArrayInt`, `MapInt`… leen cualquier número o texto numérico. `Bool` acepta `true`/`false`, `1`/`0` y los textos `yes`/`no`, `si`/`no`, `on`/`off`.

```go
j, _ := et.ToJson("{\"note\": \"línea 1\nlínea 2\", \"id\": 9007199254740993, \"price\": 3.10, \"active\": \"1\"}")
j.Str("id")      // "9007199254740993"
j.Str("price")   // "3.1"
j.Bool("active") // true
```

### `jsql`: modelos y consultas

Un modelo crea su tabla en `Init()`. Las claves sin columna se guardan en la columna JSON `_source` y se pueden consultar como cualquier columna.

```go
db, _ := jsql.Load() // DB_DRIVER, DB_HOST, DB_PORT, DB_USER, DB_PASSWORD, DB_NAME

users, _ := db.DefineModel("public", "users", 1, userId) // id, status, created_at, updated_at, _source, _idx
users.DefineColumn("name", et.TEXT, "")
users.DefineUnique("email", et.TEXT, "")
users.DefineHidden("password")
users.Init()

users.Insert(et.Json{"id": "u1", "name": "Ana", "email": "ana@x.com", "city": "Cali"}).One()
users.Update(et.Json{"addr->zip": "76001"}).Where(jsql.Eq("id", "u1")).One()
items, _ := users.Select("id", "name", "city").Where(jsql.Eq("city", "Cali")).OrderBy("name", true).Limit(1, 20)
```

Una columna o un atributo puede declarar los datos que acepta con las reglas de [`validator`](#validación) (las claves de `ByJson`), en `Column.Validate` o con `DefineValidate`:

```go
users.DefineValidate("email", et.Json{"not_empty": true, "is_email": true, "max_length": 120})

// o en una definición en JSON, también en las columnas de un detalle
{"name": "email", "type_column": "column", "type_data": "text", "validate": {"is_email": true}}

_, err := users.Insert(et.Json{"id": "u2", "email": "ana"}).One()
errors.Is(err, jsql.ErrInvalidData) // true: invalid data: the field email must be a valid email
```

`insert`, `bulk`, `update` y `upsert` las revisan después de los triggers `before` y no escriben nada si un valor no cumple. Un campo que no viene no se revisa (para eso, `DefineRequired`), y un update revisa solo los campos que cambian, así que una fila antigua con un dato inválido se puede seguir editando. Una regla desconocida, un patrón inválido o `required` falla al definir el modelo. `db.Sql` y las filas ya guardadas no se revisan.

Las consultas y los comandos también se pueden describir en JSON (el formato **JSQL**: una consulta JSQL, un comando JSQL):

```go
items, _ := db.Query(et.Json{
    "select":   []any{"U.name", "count(O.id):orders"},
    "from":     "public.users:U",
    "left join": []any{et.Json{"to": "public.orders:O", "on": []any{et.Json{"O.user_id": et.Json{"eq": "U.id"}}}}},
    "group by": []any{"U.name"},
    "limit":    20,
})
```

`from` y el `to` de los joins pueden nombrar cualquier tabla de la base, definida en este proceso o no: con esquema (`"sales.clients:C"`), una tabla que el proceso no definió se lee del catálogo de la base, con los atributos de `_source`, y también puede ser el destino de `insert`, `update`, `delete`, `upsert` y `bulk`. Dos campos seleccionados no pueden dar el mismo nombre en el resultado; usa `campo:alias` (`"P.name:product"`).

Varios descriptores pueden correr como un programa, en una transacción (ver [`jsql/spec.md`](../jsql/spec.md) §8.4):

```go
items, _ := db.Query(et.Json{"steps": et.Json{
    "vars": et.Json{"client": "c1"},
    "do": []any{
        et.Json{"as": "orders", "select": []any{"id", "total"}, "from": "sales.orders", "where": []any{et.Json{"client_id": et.Json{"eq": "{{client}}"}}}},
        et.Json{"for": et.Json{"range": "{{orders}}", "value": "o"}, "do": []any{
            et.Json{"if": et.Json{"data": "{{o}}", "where": []any{et.Json{"total": et.Json{"eq": 0}}}}, "then": []any{et.Json{"continue": true}}},
            et.Json{"update": et.Json{"from": "sales.orders", "data": et.Json{"state": "billed"}, "where": []any{et.Json{"id": et.Json{"eq": "{{o.id}}"}}}}},
        }},
        et.Json{"return": et.Json{"orders": "{{orders}}"}},
    },
}})
```

Drivers: `postgres`, `sqlite` (sin CGO), `oracle` 19c+, `mysql` 8.0+, `mssql` 2022+ y `josefina` (protocolo Postgres de Josefina; no crea bases, y guarda los atributos de un modelo en la raíz del documento en lugar de en `_source`). El comportamiento completo está en [`jsql/spec.md`](../jsql/spec.md); la API pública está reunida en [`jsql/catalog.go`](../jsql/catalog.go).

### Campos tag (`DefineTag`)

Un campo tag no se guarda: su valor sale de una llamada REST armada con los datos de la fila. La url, `Params`, `Headers` y `Body` reciben `{{campo}}` (una columna o un atributo del modelo) y `{{auth.x}}` (un valor dado con `Auth`).

```go
orders.DefineTag("state", jsql.TagConfig{
    Method:  "GET",
    Url:     "https://billing.example.com/orders/{{id}}",
    Headers: et.Json{"Authorization": "{{auth.Authorization}}"},
    Result:  "result.state", // ruta del valor en la respuesta JSON
    Timeout: 5,              // segundos: 10 por omisión, 60 como máximo
    Default: "unknown",      // valor si la llamada falla
})

items, _ := orders.Select("id", "total", "state").
    Auth(et.Json{"Authorization": "Bearer " + token}).
    Where(jsql.Eq("client_id", "c1")).
    All()
```

La llamada corre solo cuando el select nombra el campo, nunca con el select vacío ni con `*`. Una consulta hace hasta 8 llamadas a la vez; una que falla da `Default` y queda en el log, y la consulta sigue. Una tag no se puede usar en `where` ni en `orders`. `Model.TestTag(name, values, auth)` la corre con valores de prueba y guarda el resultado en la definición. Detalles en [`jsql/spec.md`](../jsql/spec.md) §7.

### JSQL no confiable (`QueryUntrusted`)

`db.Query` confía en quien lo llama: un descriptor puede correr scripts, administración (`drop`, `truncate`…), `define` y programas. El JSQL que viene de un cliente o de un agente pasa por `db.QueryUntrusted` (o `QueryUntrustedTx`):

```go
items, err := db.QueryUntrusted(body, jsql.QueryOptions{
    Schemas:   []string{"sales"}, // tablas no definidas en este proceso: solo estos esquemas
    MaxRows:   200,               // un limit <= 0 o mayor pasa a 200; update/delete tocan a lo sumo 200
    Authorize: func(model *jsql.Model, op string) error { return puedeAcceder(usuario, model, op) },
})
```

Por omisión rechaza los scripts `before_*`/`after_*` y los pasos `script` (`AllowScripts`), la administración (`AllowAdmin`), `define` (`AllowDefine`, nunca sobre un modelo existente) y los programas (`AllowPrograms`); nunca lee un esquema del sistema (`pg_*`, `information_schema`, `mysql`, `sys`…); rechaza un campo oculto del modelo en select, where, order y group, y en el `data` de insert, update, upsert y bulk (también `oculto->…` y dentro de `_source`) salvo `AllowHiddenWrite`; topa las reglas `validate` de un `define` (`values` hasta `MaxIn` elementos, `pattern` hasta 1000 caracteres); exige `where` en `update` y `delete`; limita las listas `in` (`MaxIn`), los textos de búsqueda (`MaxSearch`), los pasos y vueltas de `for` (`MaxSteps`) y el tiempo de un programa (`Timeout`); resuelve a lo sumo `MaxRelations` detalles, maestros y rollups por select (10), a `MaxDepth` niveles (2), con a lo sumo `MaxDetailRows` filas por padre (100) y llamando `Authorize` por sus modelos; responde un error de la base como «la base de datos no pudo atender la solicitud (ref …)» sin nombres de tablas ni columnas (el error completo va al log con esa referencia y `errors.Unwrap` se lo da al servicio); y trata como no definida una tabla que un `Query` anterior leyó del catálogo. Otros ajustes: `DB_REFLECT_TTL` (segundos, o `db.SetReflectTTL`) vuelve a leer del catálogo una tabla más vieja que eso y `db.ForgetReflected(schema)` olvida esos modelos; `create`/`alter user` en Postgres manda el verificador SCRAM-SHA-256 en vez de la contraseña, así que el log del servidor nunca la tiene; `DB_DEBUG_VALUES=false` oculta los valores de texto en el log de depuración, `JWF_SCRIPT_TIMEOUT` (ms, o `jwf.SetScriptTimeout`) interrumpe los scripts largos, `DB_MULTI_STATEMENTS=false` apaga las sentencias múltiples de MySQL (los comandos que devuelven filas las necesitan). TLS sigue apagado por omisión: se activa con `DB_SSLMODE=verify-full` (postgres, josefina) y `DB_SSL=true` con `DB_SSL_VERIFY=true` (oracle).

### Consultas de solo lectura y series (`QueryRead`, `UseSeries`)

```go
// Una vista o una fuente de reporte: solo select, en los esquemas del proyecto, nunca su tabla configs
policy := jsql.ReadPolicy{Schemas: []string{"app", "sales"}, Deny: []string{"app.configs"}}
rows, err := db.QueryRead(definition, policy, jsql.QueryOptions{MaxRows: 1000})

// Todo code sale de una serie: se sube al code mayor y se pone al insertar
series, _ := jsql.DefineSeries(db, "app")
jsql.UseSeries(series)
err = series.DefineCode("team", "TEA-%08d", teams) // teams *jsql.Model
code, _ := jsql.GenSerie("team")                  // TEA-00000002
```

### Entidades del negocio (`entity`)

Una entidad describe, como datos, algo del negocio que se guarda en un modelo `jsql`: qué registros son suyos (`kind`), sus atributos, las condiciones que deben cumplir, sus estados y los comportamientos que la pasan de uno a otro.

```go
definition, err := et.ToJson(`{
    "kind": {"field": "kind", "value": "lead"},
    "attributes": [
        {"name": "name", "type_data": "text", "required": true},
        {"name": "email", "type_data": "text", "unique": true},
        {"name": "amount", "type_data": "float"}
    ],
    "conditions": [{"name": "amount", "on": ["create", "update"], "where": [{"amount": {"more_eq": 0}}], "message": "El monto no puede ser negativo"}],
    "states": {"field": "status", "initial": "open", "values": ["open", "won"]},
    "behaviors": [{"name": "win", "from": ["open"], "to": "won", "roles": ["seller"],
        "params": [{"name": "amount", "type": "number", "required": true}], "set": {"amount": "{{amount}}"}}]
}`)
lead, err := entity.New("lead", "1.0.0", definition, entity.ModelOf(customers.ToJson())) // customers *jsql.Model
history, err := entity.DefineHistory(db, "sales", "entity_history")
leads, err := lead.Open(customers, entity.Options{History: history, OnChange: func(c entity.Change) { logs.Infof("%s %s", c.Action, c.Id) }})

actor := entity.Actor{UserId: userId, RoleId: "seller"}
item, err := leads.Create(et.Json{"name": "Ana", "email": "ana@x.com", "amount": 0}, actor) // status "open", kind "lead"
item, err = leads.Do(item.Result.Str("id"), "win", et.Json{"amount": 1200}, actor)          // status "won"
list, err := leads.Query(et.Json{"wheres": []et.Json{{"amount": et.Json{"more": 1000}}}, "page": 1, "limit": 30})
```

- Un registro que incumple las reglas da un `*entity.InvalidError` con todo lo que falla (`field`, `rule`, `message`); `Check` y `CheckDo` aplican las reglas sin base de datos.
- El estado y el discriminador nunca cambian con `Update`, solo con un comportamiento. `Do` revisa el rol, el estado de origen y los parámetros. No corre el flujo del comportamiento: `lead.Flow(name)` da su tag para que lo corra quien llama.
- `Query` filtra y ordena solo por los campos que devuelve, y un `or` no puede traer registros de otra entidad.
- El histórico se escribe en la misma transacción y debe estar en la misma base; `OnChange` corre después de confirmarla.
- Los atributos únicos valen entre réplicas solo en PostgreSQL; en los demás motores, solo dentro de un proceso.
- `Actor{System: true}` (un cron, un evento: sin nadie detrás) se salta la revisión del rol de un comportamiento, nunca sus reglas.

La definición admite tres claves opcionales más (aquí con otro estado, `lost`, y un comportamiento `lose` de `open` a `lost`):

```json
"calculated": [
    {"name": "orders", "type": "rollup", "model": "sales.orders", "field": "customer_id", "agg": "count"},
    {"name": "score", "type": "tag", "tag": {"method": "GET", "url": "https://api.example.com/score/{{id}}", "params": {"id": "{{id}}"}, "result": "score"}}
],
"expiration": {"behavior": "lose", "days": 30},
"processes": [{"name": "quote", "plugin": "quotes", "roles": ["seller"], "from": ["open"], "params": {"customer": "{{id}}"}}]
```

- Los atributos de `calculated` se leen con el registro; no se guardan, escriben, filtran ni ordenan. Un `rollup` (`count`, `sum`, `avg`, `min`, `max`) agrupa otro modelo, cuya tabla da `Options.Table`; una `tag` es una llamada REST, solo en `Get`, con `Options.Auth` como sus `{{auth.x}}`. Uno que falla no hace fallar la lectura: queda nulo (o con el `default` de la tag) y se nombra en `_errors`.
- `expiration` aplica un comportamiento a los registros cuya fecha (`field`, por omisión `updated_at`) ya cumplió esos días. El comportamiento debe pasar de unos estados a otro distinto y no tener parámetros requeridos. Cuándo se corre lo decide quien llama: `Expired(after, limit)` da los ids y `Expire(id)` revisa otra vez, dentro de la transacción, que el registro siga vencido.
- `processes`: `Processes(id, roleId)` da lo que un plugin puede hacer con el registro para ese rol y estado, con sus `params` ya llenos; abrirlos es de la interfaz.

### API HTTP con `router`

```go
api := router.NewApi("users", "/api/users", "localhost", 3000, 4000, 1)
api.UseAuthentication(middleware.Authentication)
api.Public("version", router.GET, "/version", "Get the version", api.Item(http.StatusOK, getVersion))
api.Protected("users", router.POST, "/query", "Query users", api.List(queryUsers))
http.ListenAndServe(":3000", api.Router)
```

Un handler simple usa `request` para leer y `response` para escribir:

```go
func getUser(w http.ResponseWriter, r *http.Request) {
    id := request.URLParam(r, "id").Str()
    item, err := users.Where(jsql.Eq("id", id)).One()
    if err != nil {
        response.HTTPError(w, r, http.StatusBadRequest, err.Error())
        return
    }
    response.ITEM(w, r, http.StatusOK, item)
}
```

### Telemetría de peticiones y Grafana

`middleware.Logger` (lo usan `router` y `server`) escribe una línea por petición en stdout. `TELEMETRY_FORMAT` elige cuál: `text` (la línea con colores), `json` (un objeto JSON por petición, para Loki/Grafana) u `off`; sin definir, es `text` en una terminal y `json` en otro caso (un contenedor). `TELEMETRY_LOG=errors` escribe solo las peticiones fallidas o lentas (estado ≥ 500 o latencia ≥ `LATENCY_LIMIT` ms; por defecto `all`). `SetTelemetryOutput(w, format, filter)` cambia el destino, el formato y el filtro en tiempo de ejecución (vacío = la variable). El query string nunca se escribe. Con `off` y sin NATS el middleware no hace nada (sin métrica ni cabecera `ServiceId`); los contadores de `cache.CallMetrics` solo corren para la línea de texto, NATS o `NewMetric` (el 429 de `ettp`).

```json
{"time":"2026-10-29T15:04:05.123-05:00","level":"INFO","msg":"http.request","http.request.method":"GET","http.route":"/users/{id}","url.path":"/users/123","url.scheme":"http","http.response.status_code":200,"duration_ms":12.84,"response_time_ms":11.9,"search_time_ms":0,"http.request.body.size":0,"http.response.body.size":2048,"client.address":"10.0.0.4","server.address":"pod-1","user_agent.original":"curl/8.7.1","trace_id":"","service_id":"…","app_name":"…"}
```

`level` es `ERROR` en un 5xx y `WARN` en un 4xx o con una latencia mayor a `LATENCY_LIMIT` ms. `http.route` es el patrón de la ruta (el de chi, o el que pone `ettp`), así que no crece con los ids. Grafana Alloy o Promtail llevan el stdout del contenedor a Loki; deja como etiquetas de Loki solo el servicio y `level`, y consulta el resto desde el JSON (el parser `json` cambia los puntos por `_`):

```logql
sum by (http_route) (rate({service="tenants"} | json [1m]))                                        # peticiones por segundo
quantile_over_time(0.95, {service="tenants"} | json | unwrap duration_ms [5m]) by (http_route)     # latencia p95
sum(rate({service="tenants"} | json | http_response_status_code >= 500 [5m]))                      # 5xx por segundo
```

Con NATS conectado se siguen publicando los eventos `telemetry`, `telemetry:log` y `telemetry:overflow`.

### Caché y eventos

`cache.Get` devuelve `(valor, existe, error)`: una clave inexistente es `def, false, nil`.

```go
cache.Load() // REDIS_HOST
cache.Set("session:u1", "token", time.Hour)
token, ok, _ := cache.Get("session:u1", "")

event.Load() // NATS_HOST
event.Subscribe("user:created", func(m event.Message) { logs.Info(m.ToString()) })
event.Publish("user:created", et.Json{"id": "u1"})
```

### Condiciones en memoria y en SQL

**Un where da las mismas filas en memoria que en la base.** `et.EvaluateObject`, `et.EvaluateValue` y `et.From(...).Where(...)` siguen a SQL: `AND` liga más que `OR`, una condición sin conector después de la primera es un `AND`, los enteros se comparan exactos (también IDs más allá de 2^53), `like` acepta `%` y `_` sin distinguir mayúsculas, y `between` acepta `[min, max]` o `{min, max}`. Las reglas están en `et/spec.md`.

```go
conds, _ := et.ToConditions([]et.Json{
    {"name": et.Json{"like": "%maria%"}},
    {"or": et.Json{"vip": et.Json{"eq": true}}},
    {"and": et.Json{"age": et.Json{"between": []any{18, 65}}}},
})
ok := et.EvaluateObject(row, conds) // name LIKE '%maria%' OR (vip AND age BETWEEN 18 AND 65)
```

### Condiciones con referencias a campos

**Comparar contra otro campo, no contra un literal.** Un valor `{"field": "nombre"}` en una condición nombra un campo: en memoria es otro atributo del objeto evaluado (una agregación como `sum(items->price)` se aplica sobre él); en una consulta de jsql es una columna de la consulta, también en `havings`.

```go
conds, _ := et.ToConditions([]et.Json{
    {"spent": et.Json{"more": et.Json{"field": "budget"}}},
    {"or": et.Json{"total": et.Json{"less": et.Json{"field": "sum(items->price)"}}}},
})
ok := et.EvaluateObject(row, conds)

over, _ := budgets.Query(et.Json{
    "selects": []any{"A.id"},
    "where":   []any{et.Json{"A.spent": et.Json{"more": et.Json{"field": "A.budget"}}}},
}).All()
```

En los scripts de jwf y jsql, `field`, `sum`, `count`, `year`… arman la referencia:

```js
evaluateObject(params, [{age: {more_eq: field("min_age")}}, {and: {total: {eq: sum("items->price")}}}])
```

### Validación

```go
ok, err := validator.New().
    Field("email").Required().IsEmail().
    Field("age").Min(18).Max(120).
    Validate(body)
```

Las mismas reglas pueden venir de un JSON (`ByJson`) y guardarse de vuelta con `ToJson`. `values` (`Values(...)` en Go) admite solo esos valores; en una lista, cada elemento. Una condición desconocida o un patrón inválido devuelven un error.

```go
v, err := validator.New().ByJson(et.Json{
    "fields": et.Json{
        "email": et.Json{"required": true, "is_email": true},
        "age":   et.Json{"min": 18, "max": 120},
        "role":  et.Json{"values": []any{"admin", "user"}},
    },
})
ok, err := v.Validate(body)
```

Además de las reglas básicas hay formatos para los datos más comunes y dos detectores:

| Go | JSON | Acepta |
|---|---|---|
| `IsEmail()` | `is_email` | Un correo; rechaza `a..b@x.com`, `.a@x.com`, `a@x..com`, `a@-x.com` |
| `IsMobile()` | `is_mobile` | Un celular colombiano (`3001234567`, `+573001234567`) o `+` y de 8 a 15 dígitos de otro país |
| `IsName()` | `is_name` | Letras de cualquier idioma, espacios, `'` (también `’`), `-` y `.` |
| `IsText()` | `is_text` | Letras, números, espacios, puntuación común (también `“ ” ’ – — …`) y `$` antes de un número (`$50`), sin SQL, código ni comandos |
| `IsUrl()` | `is_url` | Una dirección `http` o `https` |
| `IsUuid()` | `is_uuid` | Un UUID con guiones |
| `IsDate()` | `is_date` | `2006-01-02` o RFC 3339 (`2006-01-02T15:04:05Z`) |
| `IsSlug()` | `is_slug` | `mi-codigo_1` |
| `IsIdentifier()`, `IsTableName()` | `is_identifier`, `is_table_name` | Un nombre de SQL; `IsTableName` también `esquema.tabla` |
| `NoSqlInjection()` | `no_sql_injection` | Todo en lo que `validator.IsSQL(texto)` no encuentra SQL |
| `NoCode()` | `no_code` | Todo en lo que `validator.IsCode(texto)` no encuentra HTML, scripts, plantillas ni comandos |

```go
ok, err := validator.New().Strict(). // rechaza las llaves sin campo
    Field("name").Required().IsName().MaxLength(80).
    Field("mobile").IsMobile().
    Field("filters").NoSqlInjection().NoCode(). // también dentro de listas y objetos
    Validate(body)
```

De `IsMobile` en adelante, los formatos rechazan un valor que no es texto y aceptan uno vacío salvo que el campo sea `Required` o `NotEmpty`; en una lista revisan cada elemento. Los largos cuentan caracteres de un texto y elementos de una lista. En los scripts de jwf las mismas reglas van en camelCase: `validator().strict().field("name").isName().noCode().validate(params)`.

`IsSQL` e `IsCode` buscan los ataques habituales: alguno se les puede escapar y pueden rechazar un texto poco común (`NoCode` rechaza todo `|` o `&&`). Se suman a los parámetros de la consulta, a escapar el HTML y a pasar separados los argumentos de un programa; nunca los reemplazan.

### Cola por lotes

El handler se ejecuta cuando se juntan `maxEvents` elementos o pasa `period`; `Close()` vacía la cola.

```go
q := queue.New[et.Json](1000, 100, 5*time.Second, func(ctx context.Context, batch []et.Json) error {
    return save(batch)
})
q.Push(et.Json{"id": 1})
defer q.Close()
```

### Store binario por id denso (`jstore`)

`jstore` guarda datos por un id denso `uint64`, un store por modelo, sin tener en memoria nada que crezca con los ids: lo único en memoria es un struct de estado de tamaño fijo (F-64, v4). El índice, `<model>.ref`, es un archivo de páginas de 16 KB donde la posición de un id sale de una cuenta, así que una lectura es un `pread` del índice y otro del registro. Los archivos van en `<Dir>/<model>/`: `data/` (`.segment` con los Insert y Update, `.recycle` con los eliminados), `wal/` (un `.wal` por lote hasta que sus datos tienen fsync), `refs/` (`.ref`, `.state` y `.ops`) e `index/` (`<model>.index` con las definiciones, un `.btree`, `.bitmap` o `.raw` por índice).

**Escrituras.** `Insert(data)` recibe su id del store (un contador atómico; los ids no se reusan nunca) y lo devuelve; `Update(id, data)` escribe una versión nueva y es ciego (no comprueba que el id exista); `Delete(id)` copia el registro al `.recycle` y lo marca eliminado. `data` es `any`: `[]byte` y `json.RawMessage` se guardan tal cual, un `string` como texto, `nil` vacío y cualquier otro valor (`et.Json`, un struct) como JSON. `InsertMany(datas)` guarda varios registros en un solo comando —ids consecutivos en el orden de `datas`, un lote, un `.wal`, un fsync— y es todo o nada: si un registro falla (juntos no caben en un segmento vacío, `json.Marshal`, un valor repetido en un índice único, contra lo guardado o entre ellos) no se guarda ninguno; lo que se puede revisar en la goroutine de quien llama se revisa antes de tomar ids, y si lo rechaza el líder sus ids quedan como hueco. Un comando nunca se parte entre dos segmentos, así que tras una caída un `InsertMany` queda entero o no queda. Con un escritor en macOS (Apple M5, registros de 250 B) son ~18.000 registros/s en grupos de 100 y ~85.000 en grupos de 1.000, frente a ~230 `Insert`/s; con 256 escritores, ~150.000–160.000 frente a ~22.000.

**Transacciones y control optimista.** `Batch(ops)` escribe varios `BatchOp{Kind, ID, Data, IfOp}` (`KindInsert`, `KindUpdate`, `KindDelete`) en un solo comando —un lote, un `.wal`, un fsync, nunca partido entre segmentos— y devuelve los ids de sus Insert en orden. Todo o nada: si una op falla no se aplica ninguna y el error es un `*OpError{Index, Err}` que dice cuál (`errors.Is` alcanza `Err`): `json.Marshal`, `ErrTooLarge`, un Update o Delete de un id que no existe o está eliminado (`ErrNotFound`), una versión que no coincide (`ErrConflict`), un valor único repetido contra lo guardado o entre ops del Batch (`ErrDuplicate`), un id repetido entre sus Update y Delete (`ErrRepeated`); más de 65.536 ops es `ErrCount`. Las ops se aplican en orden, así que un valor único que suelta una op lo puede tomar una siguiente. Tras una caída un Batch queda entero o no queda, también en los índices. Cada `Record` trae `Op`, el número de la operación que escribió esa versión: `UpdateIf(id, data, op)` y `DeleteIf(id, op)` (e `IfOp` en un Batch) escriben solo si el id está activo y su `Op` vigente sigue siendo `op`, comparado por el líder bajo su candado; si no, `ErrConflict` —leer, decidir, escribir y reintentar si hay conflicto—. Ninguna lectura de varios registros ve un Batch (o un `InsertMany`) a medias: el líder publica sus `Ref` y las raíces de los índices dentro de la ventana impar de un seqlock, y `ReadMany`, `ReadFrom`, `Find`, `Range` y `Count` repiten si el contador era impar o cambió (tras 4 intentos esperan a que la ventana se cierre en vez de girar); `Read` de un id ve la versión anterior o la nueva entera. Cuando `Batch` responde, se ve entero. En macOS (Apple M5, 250 B, mezcla de 40 % Insert, 40 % Update y 20 % Delete) un `Batch` de 100 ops llega a ~15.700 ops/s con un escritor y ~117.000 con 256, frente a ~230 y ~19.000 con las mismas ops sueltas; `UpdateIf` sin contención cuesta lo mismo que `Update` (~21.000/s con 256 escritores), y 256 escritores sobre un mismo id logran ~220 actualizaciones/s.

**Escrituras concurrentes.** Los comandos esperan en un lote y el primero es el líder: escribe el `.wal` del lote (un `pwrite` por encabezado y otro por datos, sin copiarlos a un búfer), hace un fsync para todo el lote, después escribe los registros y sus `Ref` y responde. Los archivos de datos y el índice se aseguran cada 32 lotes y en `Close`; `Open` rehace los `.wal` que dejó una caída. Con 256 escritores en macOS son unos 20.000 `Insert`/s; con uno, unos 230.

**Lecturas.** `Exists(id)` dice si el id tiene un registro activo. `Len()` da cuántos registros activos hay (insertados y no eliminados) y `Empty()` si no hay ninguno, en O(1): un contador en memoria que cada lote mueve al publicar sus `Ref` (un `Batch` o un `InsertMany` que falla no cuenta; `Compact` no lo cambia). `Close` lo guarda en el `.state` (formato 3, 128 B por copia; un `.state` de formato 2 sigue abriendo); tras una caída, o con un `.state` de antes, `Open` lo cuenta una vez recorriendo el `.ref` (24 B por id, unos 24 MB por millón de ids), y `Doctor` lo cuenta desde el `.ref` que reconstruye. Se llama `Len` porque `Count(name, value)` cuenta un valor de un índice. `Read(id)` devuelve su `Record` (`ErrNotFound` para un hueco o un eliminado). `ReadMany(ids)` lee varios ids (en cualquier orden, con repetidos, a lo más 65.536) y devuelve un `Record` por id en el orden pedido; un id que no existe, un hueco o un eliminado llega con `Status: jstore.Deleted` y `Data: nil`. Lee en un `pread` los `Ref` de ids cercanos, ordena los registros por posición y trae los de un archivo que están a menos de 4 KB en un `pread` de a lo más 1 MB. Con la caché caliente en macOS (Apple M5), 1.000 ids dentro de una ventana de 5.000 se leen 2,7× más rápido que con 1.000 `Read`; 1.000 ids al azar entre 500.000 tardan casi lo mismo (0,9×). `ReadFrom(from, limit)` devuelve una página de activos en orden de id y `next`, el `from` de la página siguiente (0 cuando no hay más). Las lecturas no toman candados: cada registro se verifica contra su `Ref` y, si no coincide, se relee el `Ref`. `ReadMany` y `ReadFrom` leen solo los `Ref` dentro del seqlock y los registros después, así que un Batch concurrente cuesta poco: 1.000 ids al azar entre 100.000 tardan ~1,1 ms solos y ~4,5 ms mientras 16 escritores hacen ~1.800 `Batch` de 10 Update por segundo (5,3 ms antes del seqlock; 14,7 ms cuando toda la lectura iba dentro).

**Índices.** `CreateIndex(IndexDef{Name, Fields, Kind, Unique})` indexa campos del JSON (`Fields` son rutas, `"a.b"`) y lo llena con los registros que ya están sin detener a los escritores, cuyos cambios también entran (sus consultas responden `ErrIndexBuilding` hasta terminar): el ordenado se construye en bloque —las claves se leen en paralelo, se ordenan (en tramos temporales si pasan de 64 MB) y se escriben de abajo hacia arriba en un árbol denso, y después se aplican los cambios que los escritores hicieron mientras tanto— y el bitmap se llena en línea por grupos de 1.000. Un único falla con `ErrDuplicate` si al terminar dos registros tienen el mismo valor, también si un escritor guardó el repetido durante la construcción. Con 706.188 registros de ~250 B, un único con claves al azar tarda 0,34 s (23,6 MB) y un compuesto 0,35 s. Dos tipos, los dos en disco en `<Dir>/<model>/index/`: `IndexSorted`, un B+tree copy-on-write de páginas de 4 KB sobre uno o varios campos (igualdad, un prefijo de los campos, rangos y orden; `Unique` rechaza un valor repetido con `ErrDuplicate`, también entre dos comandos del mismo lote), e `IndexBitmap`, un bloque de bits por valor para un campo de pocos valores distintos (a lo más 256; `Find` y `Count` sin leer registros). `Find(name, value, limit)` da los ids con un valor (`[]any{...}` para los primeros campos de un índice compuesto), `Range(name, from, to, limit, after)` los ids entre dos valores, en orden, con un cursor para la página siguiente, y `Count(name, value)` cuántos hay; `DropIndex(name)` e `Indexes()` completan el juego. Se indexan textos, números y booleanos (las fechas como texto ISO 8601); un campo ausente o `null` no entra. Cada índice tiene en memoria solo su encabezado: `Open` sigue tardando unos milisegundos. La goroutine de quien llama saca los valores indexados antes del lote, y el líder solo revisa los únicos, ordena las claves del lote y las escribe una vez por lote; las lecturas no toman candados (el B+tree publica una raíz nueva con un puntero atómico después de cada lote). Los índices no tienen WAL propio: se aseguran con el `.ref` y `Open` les rehace los `.wal` pendientes; un índice dañado se reconstruye desde los datos y `Doctor` los reconstruye todos. Con 256 escritores en macOS: unos 20.000 `Insert`/s sin índices, 19.000 con un ordenado, 16.500 con un único y 15.000 con tres (compuesto, único y bitmap); `Find` tarda unos 5 µs.

**Cambios para replicar.** `ReadOps(from, limit)` devuelve los cambios con `Op >= from` en orden de `Op` —`Change{Op, ID, Kind, Version, More, Data}` (`Data` nil en un Delete)— y `next`, el `Op` que se pide después (el mismo `from` si no hay nada nuevo). Los lee de los propios archivos de datos, sin guardar los `.wal`: los Insert y Update son registros del `.segment` con su `Op`, un Delete es la copia en el `.recycle` con el `Op` del Delete. Nunca corta un comando: los registros de un `InsertMany` o un `Batch` llevan `More` menos el último, y la página sigue hasta que el comando termina aunque pase de `limit`; solo da lo que las lecturas ya ven. Un índice disperso (`refs/<model>.ops`, una entrada cada 4.096 `Op`) dice desde dónde empezar: una página de 100 desde un `Op` al azar entre 200.000 tarda ~0,2 ms, y leer los 200.000 ~64 ms. `Retain(op)` es un piso persistente (en el `.state`): `Compact` no borra ni mueve ningún registro con `Op >= op`, así una réplica puede seguir desde ahí; `Retain(0)` lo quita. `Gone()` es el primer `Op` que sigue disponible: `Compact` lo sube antes de tocar un archivo, y `ReadOps` (o `Retain`) por debajo es `ErrOpGone`. Un store escrito por una versión anterior abre tal cual: su `.ops` que falta se reconstruye desde los datos, y su historia está entera salvo que ya se hubiera compactado (entonces `Gone` empieza en su último `Op`).

**Índice de claves crudas (`IndexRaw`).** `CreateIndex(IndexDef{Name, Kind: jstore.IndexRaw, Unique})` (sin `Fields`) crea un índice cuyas claves son bytes que calcula quien llama y que jstore no interpreta (ahí van los índices de igualdad, ordenados y únicos de josefina y su llave primaria). Nace vacío y listo (nunca se llena desde los datos). Cada entrada es una clave, un id y un valor opcional; el orden es por los bytes de la clave y luego por el id; con `Unique` una clave tiene un solo dueño. Una entrada cabe en `MaxRawSize` (1.300 B: la clave, más uno por cada byte `0x00` de ella, más el valor; `ErrTooLarge` si pasa). Las escrituras van en el mismo comando que los documentos: `Batch` y `Engine.Batch` aceptan `KindIndexPut` (`Index`, `Key`, `ID`, `Value`: crea la entrada o cambia su valor; en un único `ErrDuplicate` si la clave es de otro id) y `KindIndexDel` (`Index`, `Key`, `ID`: quita la entrada si está; en un único suelta la clave solo si su dueño es `ID`), con `Of: n` para usar el id que el lote le da al Insert de `ops[n-1]`. Son todo o nada con los documentos, también tras una caída: viajan en el `.wal` (una cola `JRAW`) y `Open`/`OpenEngine` las rehacen. `IndexPut` e `IndexDel` (que dice si la entrada estaba) son los atajos de una op. Las lecturas corren dentro del seqlock, como `Find`, y nunca ven un lote a medias: `ScanRaw(name, RawQuery{Ranges, Reverse, Limit, After})` da `RawEntry{Key, ID, Value}` de varios rangos `[From, To)` o `Prefix` (ordenados y juntados, nunca repetidos), hacia adelante o al revés, con cursor; `RawGet(name, key, limit)` las entradas de una clave exacta, `RawValue(name, key, id)` un valor, `RawOwner(name, key)` el dueño y `RawCount(name, ranges...)` cuántas (todas en O(1)). Sus claves no se sacan de los datos, así que un `IndexRaw` dañado (un encabezado roto al abrir) y todo `IndexRaw` después de `Doctor`/`DoctorEngine` quedan vacíos y perdidos: consultas y escrituras responden `ErrIndexLost` hasta que quien llama lo llena de nuevo en línea con `RawReset(name)` (lo vacía y acepta escrituras; las consultas responden `ErrIndexBuilding`), sus `IndexPut` y `RawReady(name)`. `Compact` lo achica como al ordenado y `DropIndex` lo borra. Con 256 escritores en macOS, un documento por `Batch`: ~18.000 `Batch`/s sin claves crudas, ~14.700 con una (única) y ~13.000 con dos, igual en un store de un motor.

**Motor: muchos stores, un `Op`.** `OpenEngine(EngineOptions{Dir, Version, SegmentSize})` abre un `Engine`: varios stores (uno por modelo, cada uno en `<Dir>/<model>/` con los archivos de siempre) que comparten un líder de escritura, un contador de `Op` (el LSN del motor: estrictamente creciente entre stores) y un `.wal` con un fsync por lote, en `<Dir>/wal/` (`engine-<lote>.wal`, registros de varios stores, cada uno con su store); `<Dir>/engine.state` guarda el bloque de `Op` reservado y es el candado del motor. `e.Open(model)` abre o crea un store dentro del motor y devuelve un `*Store` normal (la misma API: `Insert`, `Batch`, `UpdateIf`, índices, `Compact`…, todo por el líder del motor); `Stores()` los lista y `e.Close()` los cierra todos (`Store.Close` de un store del motor es `ErrEngine`). `e.Batch([]jstore.EngineOp{{Store, Kind, ID, Data, IfOp}, ...})` escribe ops de varios stores como un solo comando: todo o nada en todos los stores, también tras una caída (índices y `Len` incluidos), nunca partido entre `.wal`, errores como `*OpError{Index, Err}`. `e.ReadMany([]jstore.Key{{Store, ID}, ...})` y `e.Lens()` leen varios stores en un mismo momento, así nunca ven a medias un lote entre stores. `e.ReadOps(from, limit)` da los cambios de todos los stores en orden del `Op` del motor (`Change.Store` dice el store; un comando entre stores nunca se corta); `Store.ReadOps` sigue dando solo los suyos. `e.Retain(op)` fija el piso en todos los stores y `e.Gone()` es el mayor `Gone` de ellos. `OpenEngine` rehace los `.wal` del motor pendientes en todos los stores que tocan (uno roto se descarta en todos). Un store creado con `Open` sigue funcionando igual (mismo formato, su propio `.wal`); `e.Open` lo adopta (sin vuelta atrás: desde ahí `Open` responde `ErrEngine`). `DoctorEngine(opts, model)` es `Doctor` de un store del motor (`Doctor` responde `ErrEngine`). Con 256 escritores en macOS: ~20.800 `Insert`/s en un store de un motor, ~17.000 repartidos en 4 stores y ~12.000 en 16, frente a ~1.900 con 16 stores abiertos aparte (16 fsync por ronda); un `Batch` entre 3 stores llega a ~4.300/s con 64 escritores frente a ~1.600/s con los mismos tres registros en 3 `Batch` separados (176 frente a 60/s con un escritor).

**Fotos y transacciones.** `e.Snapshot()` (o `s.Snapshot()` para un store) devuelve un `*Snap` fijo en el último `Op` publicado: `Read`, `ReadMany`, `ReadFrom`, `Len`, `Find`, `Range`, `Count`, `ScanRaw`, `RawGet`, `RawValue`, `RawOwner` y `RawCount` (cada uno con el store) responden exactamente lo que había en ese `Op`, mientras siguen los escritores, `Compact`, `CreateIndex` y `DropIndex`. Nada cambia en disco: mientras haya fotos abiertas, el líder guarda en memoria el `Ref` viejo de cada id que pisa (solo los ids que la foto más nueva puede ver), el índice ordenado y el de claves crudas conservan la versión copy-on-write del árbol que la foto adquirió, un bitmap se lee vivo y se corrige con los ids cambiados desde entonces, y `Compact` deja abiertos (ya borrados de la carpeta) los archivos que suelta hasta que esas fotos cierran. Un índice creado después de la foto responde `ErrIndexNotFound`; uno ordenado o de claves crudas borrado después sigue respondiendo desde la versión que conservó (un bitmap: `ErrIndexNotFound`). `Close` (idempotente) suelta todo; una foto que nadie cierra la cierra el recolector de Go, y pasadas `EngineOptions.SnapUndo` entradas guardadas (2^21 por omisión, ~50 B cada una) las fotos más viejas caducan (`ErrSnapExpired`). Sin fotos abiertas las escrituras no pagan nada medible; con una foto larga abierta, 256 escritores en macOS hicieron ~23.300 `Insert`/s frente a ~25.200 sin ella. `e.Begin()` devuelve una `*Txn` que lee de una foto y guarda en un búfer `Insert` (el id se toma ya), `Update`, `Delete`, `IndexPut`, `IndexDel` y `Batch`; sus `Read`, `ReadMany` y lecturas de claves crudas ven lo propio sobre la foto (`Find`/`Range`/`Count` de los índices de campos ven solo la foto). `Mark()`/`RollbackTo(mark)` deshacen parte del búfer. `Commit()` manda un solo comando al líder, que revisa bajo su turno de escritura que cada id actualizado o eliminado siga igual que en la foto (gana la primera que confirma; las demás reciben `ErrConflict`) y luego lo escribe como un `e.Batch`: un `.wal`, un fsync, todo o nada tras una caída, `*OpError` con la posición en el búfer. El aislamiento es por foto (snapshot isolation: puede haber write skew); `e.BeginWith(jstore.TxnOptions{CheckReads: true})` valida además los ids leídos con `Read`/`ReadMany` (las lecturas por rango o índice no se validan). 64 escritores con transacciones de transferencia (2 lecturas + 2 escrituras) llegan a ~3.700/s sobre 1.000 cuentas (15 % de conflictos, reintentados) y ~1.500/s sobre 64 (70 %).

**Escrituras diferidas.** `s.Deferred()` devuelve un `DeferredWriter` con `Insert`, `InsertMany`, `Update`, `UpdateIf`, `Delete`, `DeleteIf` y `Batch`; el motor tiene `e.BatchDeferred(ops)` y la transacción `tx.CommitDeferred()`. Son los mismos comandos (las mismas revisiones, todo o nada) que responden sin esperar el fsync: el comando queda publicado (lo ven las lecturas, `ReadOps` y las fotos) y su `Op` queda pendiente. Los lotes diferidos van como marcos al final de un mismo `.wal` abierto, así un fsync asegura muchos. `WaitDurable()` (de un store o del motor) espera a que todo lo publicado hasta ese momento sea durable, y los que esperan a la vez comparten un fsync; `WaitOp(op)` espera un `Op`; `DurableOp()` da el último `Op` durable (una réplica no debería mandar los que pasan de él, porque `ReadOps` y las fotos sí entregan lo publicado aún no durable). Una espera hace su fsync fuera del turno de escritura: el líder sigue agregando marcos al mismo `.wal` mientras tanto, y una espera nunca lo cierra. `BatchOps`, `BatchDeferredOps` (escritor del store y motor), `CommitOps` y `CommitDeferredOps` dan además `Ops{First, Last}`, los `Op` que tomó el comando (uno por op, en orden): quien llama puede esperar solo lo suyo con `WaitOp(ops.Last)` o anotar cada cambio sin volver a leerlo. Una escritura normal asegura antes todas las diferidas anteriores; también cada 1.024 lotes diferidos, el settle periódico y `Close`. Si cae el proceso no se pierde nada. Si la máquina se queda sin luz, se pueden perder los lotes diferidos cuyo `.wal` no alcanzó su fsync, pero lo que queda es siempre un prefijo en orden de `Op` y ningún lote queda a medias, también entre los stores de un motor y en los índices de claves crudas: `Open` rehace los `.wal` hasta el primer lote roto y corta lo que un lote perdido ya había escrito en los datos (el `.state` guarda desde dónde empezaron las escrituras diferidas). En macOS con registros de 256 B: 1 escritor ~226 `Insert`/s normales frente a ~60.000 diferidos, 16 escritores ~1.860 frente a ~190.000, 256 escritores ~27.000 frente a ~335.000 (2026-12-20).

**Mantenimiento.** `Compact(prune)` deja solo la última versión de cada id con el store en uso (solo por debajo del piso de `Retain`, si hay uno); con `prune = true` descarta también los eliminados del `.recycle` y sus ids quedan como huecos. Además reescribe un índice ordenado que pasó del doble de las páginas que usa (las claves al azar hacen crecer el archivo copy-on-write hasta que se reusan las páginas liberadas). `Doctor(opts)` rehace el `.ref`, el `.state` (conserva `Retain` y `Gone`), el `.ops` y los índices desde los archivos de datos con el store cerrado (`Open` responde `ErrCorrupt` cuando no sirven).

```go
opts := jstore.Options{Dir: "./data", Model: "people", Version: 1}
s, err := jstore.Open(opts)
if err != nil {
	log.Fatal(err)
}
defer s.Close()

_ = s.CreateIndex(jstore.IndexDef{Name: "name", Fields: []string{"name"}, Kind: jstore.IndexSorted, Unique: true})
_ = s.CreateIndex(jstore.IndexDef{Name: "city", Fields: []string{"city"}, Kind: jstore.IndexBitmap})

id, _ := s.Insert(et.Json{"name": "Ana", "age": 31, "city": "Cali"})
_ = s.Update(id, et.Json{"name": "Ana Pérez", "age": 32, "city": "Cali"})
more, _ := s.InsertMany([]any{et.Json{"name": "Beto", "city": "Pasto"}, et.Json{"name": "Carla", "city": "Tunja"}}) // ids consecutivos

cur, _ := s.Read(more[0])
news, err := s.Batch([]jstore.BatchOp{ // todo o nada
	{Kind: jstore.KindUpdate, ID: more[0], Data: et.Json{"name": "Beto", "city": "Cali"}, IfOp: cur.Op},
	{Kind: jstore.KindDelete, ID: more[1]},
	{Kind: jstore.KindInsert, Data: et.Json{"name": "Dora", "city": "Pasto"}},
})
if errors.Is(err, jstore.ErrConflict) {
	// alguien cambió a Beto desde cur: leer de nuevo y reintentar
}
_ = news

r, _ := s.Read(id)
person, _ := et.ToJson(string(r.Data))
fmt.Println(person.Str("name")) // Ana Pérez

ids, _ := s.Find("name", "Ana Pérez", 10) // [id]
n, _ := s.Count("city", "Cali")           // 1
_, _ = ids, n

recs, _ := s.ReadMany([]jstore.ID{more[1], id, 999}) // en este orden; 999 → Status Deleted, Data nil
_ = recs
rows, next, _ := s.ReadFrom(0, 20) // los primeros 20 activos; next = 0 cuando no hay más
_, _ = rows, next
_ = s.Delete(id)

changes, nextOp, _ := s.ReadOps(0, 100) // replicar: aplicar los cambios en orden y pedir desde nextOp
_ = changes
_ = s.Retain(nextOp) // Compact conserva todo desde nextOp
_ = s.Compact(false)

e, _ := jstore.OpenEngine(jstore.EngineOptions{Dir: "./engine"})
defer e.Close()
accounts, _ := e.Open("accounts")
moves, _ := e.Open("moves")
a, _ := accounts.Insert(et.Json{"balance": 100})
b, _ := accounts.Insert(et.Json{"balance": 20})
cur2, _ := e.ReadMany([]jstore.Key{{Store: accounts, ID: a}, {Store: accounts, ID: b}})
_, err = e.Batch([]jstore.EngineOp{ // todo o nada entre stores, un fsync
	{Store: accounts, Kind: jstore.KindUpdate, ID: a, Data: et.Json{"balance": 70}, IfOp: cur2[0].Op},
	{Store: accounts, Kind: jstore.KindUpdate, ID: b, Data: et.Json{"balance": 50}, IfOp: cur2[1].Op},
	{Store: moves, Kind: jstore.KindInsert, Data: et.Json{"from": a, "to": b, "amount": 30}},
})

snap, _ := e.Snapshot() // lecturas fijas en snap.Op()
old, _ := snap.Read(accounts, a)
snap.Close()
_ = old

tx, _ := e.Begin() // aislamiento por foto
cur3, _ := tx.ReadMany([]jstore.Key{{Store: accounts, ID: a}, {Store: accounts, ID: b}})
_ = cur3
_ = tx.Update(accounts, a, et.Json{"balance": 60})
_ = tx.Update(accounts, b, et.Json{"balance": 60})
if _, err := tx.Commit(); errors.Is(err, jstore.ErrConflict) {
	// otra transacción cambió a o b antes: empezar de nuevo
}
```

`go run ./cmd/jstore` recorre toda la API en un directorio temporal (`-dir ./data` lo conserva). `go run ./cmd/jstore -assets` copia la tabla `js_assets.assets` de la base local `josephine` (conexión con los `DB_*` del `.env`) al store `js_asset` (queda en `./data/js_asset`, o bajo `-dir`) con 256 escritores concurrentes e imprime el tiempo de escritura, Insert/s, MB/s y la latencia de Insert (p50, p99, máx); `-db`, `-schema`, `-table`, `-model`, `-workers`, `-page` (bloques de disco por consulta) lo cambian, y `-many N` hace que cada escritor guarde N filas por llamada a `InsertMany`. La tabla se lee primero a memoria (`-preload`, activo por omisión) para medir solo la escritura; `-target postgres` escribe las mismas filas en PostgreSQL (tabla `public.js_asset` de la base `jstore_bench`, que se crea de nuevo en cada corrida, un `INSERT` con autocommit por fila sobre `-pgconns` conexiones) para comparar. `-export filas.jsonl.gz` escribe la tabla en un archivo (una fila JSON por línea) y `-source filas.jsonl.gz` carga desde él, para una máquina sin la base de origen (`test/linuxvm/assets.sh` corre la comparación en la VM Linux de IA). Los formatos de archivo y las reglas están en `jstore/doc.go`.

### Frontend detrás del gateway (`frontend`)

`frontend` sirve un SPA construido (un `go:embed all:dist`: los fragmentos de Module Federation empiezan por `_`) bajo su
ruta base y se registra solo en el apigateway de et (`ettp/v2`) por NATS: `router.PushStatic(Path, HOST:PORT+Path,
"proxy", "index.html")` al arrancar (se vuelve a publicar cuando el gateway se reinicia) y `RemoveApiGateway` al cerrar
(salvo `GATEWAY_KEEP=true`). En local el valor por omisión (`false`) quita la ruta; en Kubernetes el molde
`frontend/deploy/k8s.yaml` pone `GATEWAY_KEEP=true`: en un rolling update o con varias réplicas detrás de un Service, un
pod que se apaga no debe quitar la ruta de los demás (el gateway la vuelve a pedir en su reset; una app retirada se
quita a mano). Sin ingress por app: el gateway es la única entrada
y el navegador ve un solo origen.

```go
//go:embed all:dist
var dist embed.FS

app, _ := fs.Sub(dist, "dist")
srv, err := frontend.New(frontend.Config{
    Name: "shop-web", Path: "/app/shop", Port: 3700, Dist: app, // Vite: base "/app/shop/"
    Proxy: &frontend.Proxy{ // BFF opcional: el navegador nunca ve la llave del servicio
        Upstream: "http://orders:3000/api",          // API_URL
        Origins:  []string{"https://shop.example.com"}, // ORIGINS
        Routes: []frontend.Route{
            {Method: "GET", Path: "/orders/{id}", Group: "read"},
            {Method: "POST", Path: "/payments", Group: "pay", Captcha: true},
        },
        Limits: map[string]frontend.Limit{"read": {Requests: 300, Window: 15 * time.Minute}, "pay": {Requests: 30, Window: 15 * time.Minute}},
    },
})
if err != nil {
    logs.Fatal(err) // sin una configuración obligatoria no arranca: upstream, llave (API_KEY), orígenes, secreto del captcha…
}
srv.Start() // bloquea hasta SIGINT/SIGTERM; luego readyz 503, las rutas salen del gateway y el HTTP se apaga
```

- **Archivos**: los assets con hash `Cache-Control: public, max-age=31536000, immutable`; `index.html`,
  `mf-manifest.json`, `remoteEntry.js` (y los demás) `no-cache` con un ETag sha256; gzip cuando ahorra; una ruta sin
  extensión recibe la página, un archivo que falta un 404 (nunca la página como script); los archivos con punto nunca se
  sirven; `/healthz`, `/readyz`.
- **Headers**: CSP `'self'` (+ `CSP_EXTRA` o `Security.CSPExtra`, o una `CSP` entera), `frame-ancestors 'self'`, HSTS solo
  detrás de https, `nosniff`, `Referrer-Policy`, `Permissions-Policy`; nunca un header de CORS.
- **Proxy**: lista de método + ruta (segmentos `{param}` validados), query reenviado, solo los headers permitidos con
  valores válidos, `MaxBytesReader`, timeouts de servidor y cliente, errores genéricos (un 5xx del upstream → 502), la llave
  solo del entorno y nunca en el log; límites por IP (`X-Forwarded-For` contado desde la derecha, `TRUSTED_PROXY_HOPS`) por
  segundo y por grupo; reCAPTCHA verificado en el servidor. `Handle(method, path, h)` monta más rutas del proceso (fase 2).
- **Configuración**: flag > variable > código > omisión: `-port`/`PORT` (3700), `-host`/`HOST`, `-path_url`/`PATH_URL`,
  `-gateway`/`GATEWAY`; `EnvPrefix: "WEB"` lee `WEB_PORT`… (una carpeta cuyo `.env` es de otro servicio).
- **Despliegue**: `frontend/deploy/` trae el Dockerfile (npm ci → Go + govulncheck → scratch sin root), su dockerignore
  y un manifiesto de Kubernetes (Deployment + Service ClusterIP, `secretKeyRef`, sin Ingress, `GATEWAY_KEEP=true`).
  `--build-arg GOVULNCHECK=off` salta govulncheck (sin red, o un fallo aún sin corrección).

#### Modo sesión

Con `AUTH_MODE=session` el servidor guarda el token de la plataforma y el navegador solo recibe una cookie firmada (`HttpOnly`, `Secure`, `SameSite=Strict`). Tu proyecto implementa `frontend.Authenticator`; la sesión se guarda cifrada en Redis (`CacheStore`, por omisión) o en memoria (`MemoryStore`, una réplica). Necesita `SESSION_SECRET`.

```go
frontend.Config{
    Name: "shop-web", Path: "/app/shop", Dist: app,
    Mode: frontend.ModeSession, // AUTH_MODE; sin él, "token": el servidor no sabe de sesiones
    Session: &frontend.Session{
        Authenticator: platform,                                // el tuyo: Signin, Access, Refresh, Signout → Grant
        Origins:       []string{"https://shop.example.com"},    // ORIGINS
        Proxy: &frontend.Proxy{Upstream: "http://gateway:4040", Routes: []frontend.Route{{Method: "GET", Path: "/orders/{id}"}}},
        Events: &frontend.Events{Patterns: []string{"orders.{user_id}.*"}}, // opcional: NATS por SSE
    },
}
```

Monta `GET auth/session` y `POST auth/signin`, `auth/access` y `auth/signout` bajo la ruta base. Toda escritura necesita el header `X-CSRF-Token` de la sesión y un `Origin` de la lista. Con `Events`, `GET auth/events?subject=…` transmite los temas de NATS que la sesión puede oír, sin darle al navegador ninguna credencial. El flujo, los límites y la configuración están en [`frontend/README.md`](../frontend/README.md).

### Reportes (`report`)

Un reporte es una definición JSON: parámetros, fuentes y una plantilla Handlebars. Se exporta a pdf, xlsx, docx, json, csv o html.

```go
definition, err := report.Definition(et.Json{
    "params":   []any{et.Json{"name": "title", "type": "text", "default": "Sales"}},
    "sources":  []any{et.Json{"name": "rows", "kind": "json", "data": []any{et.Json{"city": "Cali", "total": 120}}}},
    "template": et.Json{"html": `<h1>{{params.title}}</h1>{{#each rows}}<p>{{city}}: {{currency total}}</p>{{/each}}`},
})
file, _, engine, err := report.ExportFile(definition, et.Json{"code": "REP-1", "name": "Sales"}, report.Runner{UserId: userId}, et.Json{}, report.ExportPdf)
```

El pdf sale de Gotenberg (`GOTENBERG_URL`); si no responde, se hace uno simple en Go (`REPORT_PDF_FALLBACK=false` lo apaga). Una fuente rest solo llama a los hosts de `REPORT_REST_HOSTS` y `Runner.Hosts`. Cualquier otro tipo de fuente, como tu base de datos, se agrega con `report.RegisterSource`, y `report.Send` envía el archivo por correo con una función que le das.

### Workflows con `jwf`

`jwf.New` llama a `cache.Load()` y `event.Load()`. El primer paso es el trigger; los siguientes se encadenan en orden. Persiste los flujos mediante `OnChange`.

```go
wf, _ := jwf.New("")
wf.NewFlow("signup", "Sign up", "1.0.0", ownerId, userId).
    Step("signup", "create user", func(i *jwf.Instance, ctx et.Json) (et.Json, error) { return ctx, nil }).
    Step("signup", "send welcome", sendWelcome)

result, err := wf.Run("signup", "signup", "", "", et.Json{"email": "ana@x.com"}, et.Json{}, true, userId)
```

`OnLog` recibe cada línea de `console` de los pasos JavaScript: `{level, message, at, step_id, instance_id}`.

```go
instance, _ := wf.GetInstance("signup", "signup", "", "", et.Json{}, userId)
instance.OnLog(func(line et.Json) { logs.Info(line.ToString()) })
result, err := wf.RunInstance(instance, et.Json{"email": "ana@x.com"}, et.Json{}, true, userId)
```

### Flujos guardados con `jflow`

`jflow` guarda flujos, pasos, scripts y ejecuciones en cuatro modelos de `jsql` y los ejecuta con `jwf`. El proyecto implementa `jflow.Host`: quién hace una petición (`ScopeOf`), el siguiente código de una serie (`Code`) y lo que pueden usar sus scripts (`Bindings`).

```go
store, err := jflow.Define(db, "flows", host) // host: jflow.Host (ScopeOf, Code, Bindings)
if err != nil {
    logs.Fatal(err)
}
store.SeedSteps(steps)      // crea los pasos de tu catálogo que falten y actualiza los más viejos
store.Mount(api)            // /flows, /steps y /hooks, todas con sesión
store.StartTriggers()       // disparadores de cron, programados, de evento y webhook
defer store.StopTriggers()

scope := jflow.Scope{TenantId: tenantId, UserId: userId}
result, err := store.RunFlowByTag(scope, "signup", et.Json{"email": "ana@x.com"})
```

`RunFlow` y `RunFlowByTag` ejecutan solo flujos activos; `TestFlow` también ejecuta un borrador. Un script llama a otro flujo con `flows.run(key, ctx)`, hasta `FLOW_CALL_DEPTH` flujos en cadena. `SetHooks` agrega las reglas propias del proyecto al guardar un flujo; `Hooks.Query` prepara una consulta de flujos (los filtros propios del proyecto) y `Hooks.Detail` completa un flujo que se responde solo. `Define` recibe también las columnas propias del proyecto en `flows` (`jflow.Define(db, schema, host, columnas...)`); `jsql` no agrega columnas a una tabla que ya existe. Los disparadores necesitan NATS (`event.Load()`) y su estado es de cada réplica.

### Crontab

```go
crontab.Load("billing", store) // store implementa crontab.Store
job, err := crontab.CronJob("billing", ownerId, "0 2 * * *", 0, et.Json{},
    func(params et.Json) error { return runBilling() }) // id = tag; registrarlo de nuevo lo reemplaza
crontab.ScheduleJob("billing:once", ownerId, time.Now().Add(time.Hour), et.Json{}, fn)
crontab.RemoveJob("billing")

// Una instancia propia (varias por proceso); las réplicas (procesos) con el mismo tag eligen líder a la más antigua,
// que programa todos los jobs; otra la releva si se detiene. El Store recarga los jobs al arrancar.
c, _ := crontab.New("reports", store)
defer c.Close()
c.CronJob("daily", ownerId, "0 6 * * *", 0, nil, fn, // error o panic de fn → last_run "failed"
    crontab.WithRetries(3, time.Minute))             // hasta 3 reintentos; registrarlo de nuevo conserva su estado
c.StopJob("daily")                                    // → paused; StartJob → scheduled
job, _ := c.GetJob("daily")                           // job.Str("status"), job.Json("last_run")

// Un handler para todos los jobs de la instancia, suscrito antes de que pueda liderar: los jobs recargados del Store
// (y el disparo de catch-up de un schedule atrasado) se atienden sin registrarlos otra vez. fn nil lo usa; sin ninguno, error.
c, _ = crontab.New("engine:"+tenantId, store, crontab.WithHandler(func(params et.Json) error { return run(params) }))
c.ScheduleJob("once", ownerId, at, et.Json{"job": "once"}, nil) // una fecha pasada solo vale si ya existe ese mismo job
```

### Scripts JavaScript e IA

```go
bindings := jwf.Bindings(jsql.Wrapper(db)) // console, fetch, cache… más db, jsql
bindings["NEW"] = record                    // un et.Json: NEW.name = "x" cambia record
result, globals, err := jwf.Run(`NEW.code = NEW.Str("name").toUpperCase(); NEW`, bindings, "NEW")

rag, _ := ia.Load(db, "public", ia.Config{}) // OPENAI_API_KEY
rag.IngestFile(ctx, tenantId, projectId, "manual.pdf", data, userId)
answer, _ := rag.Ask(ctx, tenantId, projectId, conversationId, userId, "How do I reset the router?")

// Solo el índice (sin clave de API): cualquier endpoint /embeddings compatible con OpenAI
index, _ := ia.LoadIndex(db, "public", ia.Config{})
embed := ia.HttpEmbedder("http://localhost:11434/v1", "", "nomic-embed-text")
index.IngestText(ctx, ia.Document{TenantId: tenantId, ProjectId: projectId, Id: "faq-1", Name: "FAQ", Text: text}, embed)
hits, _ := index.Search(ctx, tenantId, projectId, "reset the router", 5, 0.3, embed)
```

## Variables de entorno

| Paquete | Variables |
| --- | --- |
| `jsql` | `DB_DRIVER` (`postgres`), `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `DB_RECORD_LIMIT` (1000), `DB_IS_DEBUG`, `DB_APP_NAME`; postgres `DB_SSLMODE`; oracle `DB_SSL`, `DB_SSL_VERIFY`; toda conexión `DB_POOL_MAX_OPEN`, `DB_POOL_MAX_IDLE`, `DB_POOL_LIFETIME`, `DB_POOL_IDLE_TIME`; búsqueda `DB_SEARCH_LANG` (`spanish`), `DB_SEARCH_INDEXES` (`on`); `DB_DEBUG_VALUES` (`true`); mysql `DB_MULTI_STATEMENTS` (`true`). Las columnas `DATETIME` no guardan la zona: las fechas se guardan, se comparan y se leen en `TIMEZONE`, así que todos los servicios de una misma base necesitan el mismo. |
| `cache` | `REDIS_HOST` (sin él, en memoria), `REDIS_PASSWORD`, `REDIS_DB`, `REDIS_MAX_RETRIES` (1000) |
| `event` | `NATS_HOST` (obligatorio para `Load`), `NATS_USER`, `NATS_PASSWORD` |
| `graph` | `NEO4J_HOST`, `NEO4J_USER`, `NEO4J_PASSWORD` |
| `claim` | `SECRET` (obligatorio: sin él el proceso termina) |
| `jia`, `ia` | `OPENAI_API_KEY` (`ia.LoadIndex` no la necesita); `ia` además `IA_EMBEDDING_MODEL`, `IA_CHAT_MODEL`, `IA_CHUNK_SIZE`, `IA_CHUNK_OVERLAP`, `IA_TOP_K` |
| `dt` | `PRODUCTION` (`true`, por defecto, escribe y lee la caché; `false` ninguna de las dos), `CACHE_DURATION` (`5m`) |
| `jwf`, `jsql` | `MAX_AUDIT_LOG` (1000) |
| `validator` | `LANG` |
| `middleware` | `TELEMETRY_FORMAT` (`text` en una terminal, `json` en otro caso, `off`), `TELEMETRY_LOG` (`all`, `errors`), `LATENCY_LIMIT` (1000 ms, `WARN` por encima), `REQUESTS_LIMIT` (400 por segundo por método y ruta) |
| `router` | `TENANT_ID` (con valor = la instancia dedicada de ese tenant), `RPC_HOST`, `MCP_ORIGINS` |
| `crontab` | `CRONTAB_HEARTBEAT` (1s), `CRONTAB_RUN_TIMEOUT` (1h), `CRONTAB_CATCH_UP` (1h) |
| `jflow` | `FLOW_CALL_DEPTH` (5) |
| `report` | `REPORT_REST_HOSTS` (`localhost,127.0.0.1`), `GOTENBERG_URL` (`http://localhost:3000`), `REPORT_PDF_FALLBACK` (`true`: el PDF simple si Gotenberg no responde) |
| `crypto` | `SECRET` (`FromEnv` sin nombres) |
| `jwt`, `reg` | `JWT_EPHEMERAL_DURATION` (15 minutos); `SID_NODE` (0..1023; sin valor = al azar) |
| `frontend` | `PORT` (3700), `HOST` (`http://localhost`), `PATH_URL`, `GATEWAY` (`true`), `GATEWAY_KEEP` (`false`), `SHUTDOWN_DELAY`, `CSP`, `CSP_EXTRA`, `HSTS_MAX_AGE` (un año); con proxy `API_URL`, `API_KEY`, `ORIGINS`, `API_LIMIT_RATE_PER_SECOND`, `TRUSTED_PROXY_HOPS`, `RECAPTCHA_SECRET`; `AUTH_MODE` (`token` o `session`) y, en modo sesión, `SESSION_SECRET` (obligatoria, 32 bytes o más), `SESSION_SECRET_PREVIOUS`, `SESSION_COOKIE`, `SESSION_INSECURE`, `SESSION_IDLE` (30m), `SESSION_MAX` (12h), `SESSION_PENDING` (2m), `SESSION_REFRESH` (5m), `SIGNIN_LIMIT_REQUESTS` (10), `SIGNIN_LIMIT_WINDOW` (15m), `EVENTS`, `EVENTS_TOPICS`, `EVENTS_MAX_STREAMS` (5), `EVENTS_MAX_TOTAL` (10000), `EVENTS_MAX_SUBJECTS` (64), `EVENTS_HEARTBEAT` (20s), además de `REDIS_*` y, para los eventos, `NATS_*`. `EnvPrefix` va antes de todas menos `API_KEY`, `RECAPTCHA_SECRET`, `REDIS_*` y `NATS_*` |
| `cmd/apigateway` | `GATEWAY_PORT` (4040), `GATEWAY_RPC_PORT` (4400), `GATEWAY_PARENT` (`/api`) |

## Binarios CLI

```bash
go run ./cmd/create      # scaffolding: proyecto, microservicio, modelo, rpc
go run ./cmd/apigateway  # API gateway (ettp/v2): NATS_HOST obligatorio, REDIS_HOST opcional; -port/GATEWAY_PORT 4040
go run ./cmd/server      # nodo TCP (puerto 1377); ./cmd/client se conecta a él
go run ./cmd/ia          # API HTTP de RAG (PORT, por defecto 3300)
go run ./cmd/jstore      # ejemplo de jstore con et.Json: Insert, InsertMany, Update, Delete, Batch, UpdateIf, Exists, Len, Empty, Read, ReadMany, ReadFrom, índices, ReadOps, Retain, Compact, Doctor, Engine
```

También `cmd/et`, `cmd/daemon`, `cmd/jsql`, `cmd/install`, `cmd/watcher`, `cmd/resilience`, `cmd/wsp` y `cmd/jwf`.

## Desarrollo

```bash
gofmt -w .
go build ./... && go vet ./...
go test -race ./et/ ./jsql/ ./jwf/   # núcleo, helpers de jsql y scripts (sin servicios)
cd jsql/drivers/test && go test -v   # jsql contra cada driver disponible
go test -p 1 -race ./jstore         # el store jstore, sin servicios (JSTORE_BENCH=1 además mide Insert/s, con y sin índices, InsertMany/ReadMany, Batch/UpdateIf, ReadMany con Batch concurrentes, ReadOps, el motor, las claves crudas, las fotos, las Txn y las escrituras diferidas)
./version.sh --minor                 # sube el tag de git, actualiza los README y hace push
```

La suite de jsql omite cualquier motor al que no pueda conectarse, así que revisa las líneas `SKIP`. Las pruebas de `cache`, `aws` y `brevo` necesitan servicios en vivo. Cada paquete con spec (`et/spec.md`, `jsql/spec.md`, `tcp/spec.md`, `websocket/spec.md`) se actualiza en el mismo cambio que su código.

## Documentación

Guías adicionales (en español) en [`doc/`](.):

- [`LIBRARY_CONTEXT.md`](LIBRARY_CONTEXT.md) — contexto para asistentes de IA en proyectos que usan `et` (`go run ./cmd/install` lo copia al proyecto).
- [`ARCHITECTURE_SUMMARY.md`](ARCHITECTURE_SUMMARY.md) — capas, dependencias internas, patrones y problemas conocidos.
- [`COMPONENT_CATALOG.md`](COMPONENT_CATALOG.md) — API pública completa, generada desde `go doc`.
- [`AI_USAGE_GUIDE.md`](AI_USAGE_GUIDE.md) — reglas y trampas para asistentes de IA.
- [`NEW_PROJECT_GUIDE.md`](NEW_PROJECT_GUIDE.md) — plantillas para arrancar un proyecto nuevo sobre `et`.
- [`CHANGELOG.md`](CHANGELOG.md) — historial de arreglos: qué cambió, cuándo y cómo se probó.

## Licencia

MIT. Ver [`LICENSE`](../LICENSE).
