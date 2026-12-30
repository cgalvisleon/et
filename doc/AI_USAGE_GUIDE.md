# AI_USAGE_GUIDE.md

> Guía de bolsillo para asistentes de IA que escriben código sobre `github.com/cgalvisleon/et`. Verificada contra el código el 2026-10-27; revisada el 2026-12-26. Firmas exactas en `COMPONENT_CATALOG.md`; arquitectura en `ARCHITECTURE_SUMMARY.md`; contexto general en `LIBRARY_CONTEXT.md`.

## 1. Orden de decisión

1. **Usa** un componente de `et` tal cual. Busca primero en `COMPONENT_CATALOG.md`.
2. **Extiende** un punto de extensión: `jsql.Driver`, un `Store` de paquete, `TriggerFunction`, `CalcFunction`, un middleware.
3. **Adapta**: si la firma no calza (por ejemplo, un `Store`), escribe un adaptador delgado.
4. **Implementa** con la librería estándar, siguiendo los patrones de `et` (`et.Json`, `Load()` idempotente, `msg.go`).
5. **Agrega una dependencia externa** solo con justificación explícita.

Si terminas en 4 o 5, dilo en la respuesta: «No usé `et` para X porque Y».

## 2. Necesito X → uso Y

| Necesito | Paquete | Entrada |
| --- | --- | --- |
| Datos JSON dinámicos | `et` | `et.Json{}`, `.Str(keys...)`, `.ValStr(def, keys...)` |
| Resultado paginado | `et` | `et.List` |
| Filtrar en memoria | `et` | `et.EvaluateObject(obj, conds)`, `et.From(items).Where(...).All()` (mismas reglas que SQL) |
| Comparar con un patrón LIKE | `et` | `et.MatchLike(value, pattern)` |
| Copiar un `Json` con lo anidado | `et` | `data.DeepClone()` (`Clone` es superficial) |
| Conectar a una base | `jsql` | `jsql.Load()` + `import _ ".../jsql/drivers/<driver>"` |
| Probar una conexión sin crear la base | `jsql` | `jsql.TestConnection(ctx, connection, query)` |
| Definir una tabla | `jsql` | `db.Define(jsql.Define{...})` o `db.DefineModel(schema, name, version, userId)` |
| Consultar | `jsql` | `model.Where(jsql.Eq(...)).And(...).Limit(page, rows)` |
| Consulta descrita en JSON | `jsql` | `db.Query(et.Json{"select": ..., "from": ...})` |
| Campo que sale de una API REST | `jsql` | `model.DefineTag(name, jsql.TagConfig{...})`; el select debe nombrarlo y el token va en `Query.Auth(...)` |
| Consulta de solo lectura en ciertos esquemas | `jsql` | `db.QueryRead(def, jsql.ReadPolicy{Schemas, Deny}, jsql.QueryOptions{...})` |
| Registros con reglas, estados y comportamientos | `entity` (sin publicar) | `entity.New(...)` + `Open(table, opts)` + `Create`/`Update`/`Do` |
| Transacción | `jsql` | `tx := jsql.NewTx()` + `ExecTx(tx)` + `tx.Commit()` |
| Consecutivos | `jsql` | `jsql.DefineSeries(db, schema)` + `jsql.UseSeries(series)` + `series.DefineCode(tag, format, model)` |
| API HTTP de un servicio | `router` | `router.NewApi(...)` + `Protected(group, method, path, name, handler)` |
| Servidor HTTP mínimo | `server` | `server.New(name, port)` |
| API gateway | `ettp/v2` | `ettp.New(name, &ettp.Config{...})` (llama tú `cache.Load`/`event.Load`) |
| Servir un SPA detrás del gateway | `frontend` | `frontend.New(frontend.Config{Name, Path, Dist})` + `Start()` |
| Que el navegador no vea el token | `frontend` | `Mode: frontend.ModeSession` + `Session{Authenticator, Proxy, Origins}` + `SESSION_SECRET` |
| Leer el request | `request` | `request.GetBody(r)`, `request.URLParam(r, "id").Str()` |
| Responder | `response` | `response.ITEM/ITEMS/LIST/HTTPError(w, r, status, ...)` |
| Llamar otra API | `request` | `request.Fetch(method, url, header, body, timeout, def)` |
| Validar un payload | `validator` | `validator.New().Field("x").Required()...Validate(body)`; desde un JSON: `validator.New().ByJson(def)` (y `ToJson()` para guardarlo); en un script de jwf: `validator(def?).field("x").required().validate(data)` dentro de `try/catch` |
| Caché / Redis | `cache` | `cache.Set`, `cache.Get` → `(valor, existe, error)` |
| Pub/Sub | `event` | `event.Publish`, `event.Subscribe` |
| JWT | `jwt` | `jwt.NewAuthorization(...)`, `jwt.Validate(token)` |
| IDs | `reg` | `reg.UUID()`, `reg.GetULID(id)` |
| Variables de entorno | `envar` | `envar.GetStr/GetInt/GetBool(name, def)` |
| Logs | `logs` | `logs.Info`, `logs.Errorf`, `logs.Alert` |
| Lotes asíncronos | `queue` | `queue.New[T](size, maxEvents, period, handler)` |
| Cron | `crontab` | `crontab.Load(tag, store)` + `CronJob` / `ScheduleJob` |
| Reintentos | `resilience` | `resilience.New()` + `LoadInstance(Params{...})` + `Run()` |
| Workflow | `jwf` | `jwf.New(id)` + `NewFlow(...).Step(...)` + `wf.Run(...)` |
| Flujos guardados, con disparadores y rutas | `jflow` | `jflow.Define(db, schema, host)` + `Mount(api)` + `StartTriggers()` |
| Script JavaScript | `jwf` | `jwf.Run(code, bindings, reads...)`, `jwf.RunCode(code, ctx, bindings)` (el resultado es el último valor del script; un binding `jwf.Binder` se arma con el runtime) |
| Leer o cambiar `ctx`/`params` en un script | `jwf` | `ctx.user.name`, `ctx.total = 5`, `JSON.stringify(ctx)`, `ctx.set({...})`; lo anidado se cambia reasignando la clave de primer nivel |
| Ver la consola de un script | `jwf` | `instance.OnLog(fn)` o `step.OnLog(fn)`: cada `console.*` llega como `{level, message, at, step_id}` |
| RAG sobre documentos | `ia` | `ia.Load(db, schema, ia.Config{})` + `IngestFile` + `Ask` |
| Agentes OpenAI | `jia` | `jia.New(tag, store, userId)` |
| Email/SMS/WhatsApp por proveedor | `senders` | `senders.New(provider, params)`; buzón IMAP: `senders.NewReceiver("imap", params)` |
| Email/SMS/WhatsApp, clientes sueltos | `brevo`, `infobip`, `aws`, `jwsp`, `service` | ver `COMPONENT_CATALOG.md` |
| Reporte en pdf, xlsx, docx, csv… | `report` | `report.Definition(config)` + `report.ExportFile(...)` |
| Guardar un secreto cifrado | `crypto` | `crypto.FromEnv(crypto.Options{})` + `Encrypt`/`Decrypt` |
| Excel / CSV | `xls`, `csv` | `ReadXls*`, `NewCsv(data).ToHttp(w, name)` |

## 3. Trampas verificadas

- **`cache.Get` devuelve tres valores** `(valor, existe, error)`; `cache.ErrNotFound` ya no existe. Una clave inexistente es `def, false, nil`.
- **`jwf.New(id)`** recibe solo el id. No hay `jwf.Load`, `jwf.Store` ni `DefineStore`: persiste con `OnChange`. El método es `NewFlow` (ya no `NewFloW`) y recibe `ownerId`.
- **`resilience.New()`** no recibe store.
- **`router.Api.Public/Session/Protected`** reciben `group` primero: `(group, method, path, name, handler)`.
- **`jsql` acepta seis drivers**: `postgres`, `sqlite`, `mysql`, `mssql`, `oracle` y `josefina` (no crea ni elimina bases). Hay que importar el driver por efecto lateral.
- **Condiciones**: `AND` liga más que `OR` (en memoria y en SQL); una condición sin conector después de la primera es `AND`; `like` usa `%`/`_` sin distinguir mayúsculas; `between` acepta `[min, max]` o `{min, max}`. En memoria, `neg`/`not_in`/`is_not` con nil dan `true` (en SQL no).
- **Tablas sin esquema**: en sqlite, mysql y oracle la tabla se llama `schema_nombre`. El SQL crudo debe usar ese nombre (`main_tasks`).
- **`router.Publish`/`router.With`** ya no anteponen `Route.PackageName` al `Path`: la ruta debe venir completa.
- **`jsql` exige esquema** (`MSG_SCHEMA_REQUIRED`); en sqlite las tablas son `schema_nombre` desde v1.0.36.
- **`jsql.LoadTo(dbName, hostName...)`**, no `LoadTo(name)` a secas.
- **`jsql.Define`** es el struct de definición (no `jsql.Def`).
- **No existen** `jval/`, `stores/`, `store/`, `jsql.Store`, `ws/`, `wsp/`, `jtcp/`, `jws/`, `jrex/`, `jcli/`, `workflow/`, `instances/`.
- **`cache.Load()`** sin `REDIS_HOST` usa la memoria del proceso y lo avisa en el log (solo con una réplica); **`event.Load()`** falla sin `NATS_HOST`. Una conexión propia se abre con `LoadTo(Params)`, no `New`.
- **Un campo `tag`** no sale con el select vacío ni con `*`, y no se filtra ni se ordena por él.
- **`entity`**: el estado y el discriminador no cambian con `Update`, solo con `Do`; `Do` no corre el flujo del comportamiento (usa `Entity.Flow(name)` después de guardar). Los atributos `calculated` no se guardan ni filtran; uno que falla queda nulo y se nombra en `_errors`. El vencimiento no corre solo: quien usa la entidad llama `Expired` y `Expire`.
- **`jsql`**: `DB.RemoveModel` borra la tabla; para olvidar solo la definición usa `DB.ForgetModel` (sin publicar).
- **`jwt.Validate`** da `(nil, nil)` si el token ya no está en la caché: revisa el `nil`. Hasta la v1.0.57, `RenewToken` entra en pánico en ese caso.
- **`dt`**: lee con el método del tipo guardado (`dt.Get(key).Item()`); `Json` sirve también para un struct y `Array` para cualquier lista. Hasta la v1.0.57 solo volvían bien `String`, `Float`, `Bool`, `Byte`, `Json` y `Array`, y `Up` no devolvía error.
- **`frontend` con `Proxy.Deny`**: en v1.0.56 se puede saltar con doble codificación; usa v1.0.57.
- **`report.ExportFile`** devuelve `(archivo, datos, motor del pdf, error)`: el nombre del archivo lo da `report.FileName`.
- **`dt` con `PRODUCTION=false`** no guarda ni lee la caché: `Get` siempre da `Ok` falso.
- **`cmds.RunSSH`** ejecuta localmente.
- **`jsql.LoadDb`** reconstruye la `DB` sin conectarla: llama `Init` después.
- **`DB_POOL_*`** ajusta el pool en las cinco conexiones (sin ellos, sqlite usa 10 y los demás 3/1/30/2). `DB_TENANT_ID` ya no existe.
- **`conn.id`** del `jsql.Wrapper` existe en los cinco drivers (es una función; B11 cerrada el 2026-10-12).
- **`validator.Pattern`** compila la regex una vez; una inválida hace fallar cada validación de ese campo (sin pánico) y `ByJson` la rechaza con error.
- **`resilience.Instance.Run`** es síncrono: espera los reintentos y devuelve el resultado del último intento.

## 4. Reglas

1. Los datos dinámicos son `et.Json`, no `map[string]interface{}`.
2. Los handlers responden con `response.*`, nunca `json.Marshal` + `w.Write`.
3. Las consultas usan el builder de `jsql` o su JSON, no SQL concatenado (salvo dentro de un driver).
4. Un `Store` inyectado implementa la interfaz exacta del paquete que lo recibe.
5. `cache.Load()` y `event.Load()` se llaman una vez al arrancar.
6. Los mensajes de error van en un `msg.go` local.
7. En desarrollo, `.Debug()` registra el SQL y `.Test()` lo genera sin ejecutarlo.
8. Si una firma de este documento no compila, confía en el código (`go doc`) y corrige el documento.
9. El código debe poder entenderlo, mantenerlo y extenderlo un humano; los comentarios son resumidos (una o dos líneas, sin narrar el código).
