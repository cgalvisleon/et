# ET: Go Services and Tools Library

> [Versión en español](doc/README.es.md)

## Installation

Requires Go 1.26. Add the module and import only the packages you use:

```bash
go get github.com/cgalvisleon/et@latest
go get github.com/cgalvisleon/et@v1.0.59
```

To scaffold a new service, run the generator inside a folder that already has its `go.mod` (`go mod init <module>`); it asks what to create (Project, Microservice, Modelo, Rpc) and runs `go mod tidy` at the end:

```bash
go run github.com/cgalvisleon/et/cmd/create@latest go
```

```go
import (
    "github.com/cgalvisleon/et/et"
    "github.com/cgalvisleon/et/jsql"
    _ "github.com/cgalvisleon/et/jsql/drivers/postgres" // SQL drivers register themselves on import
)
```

## What it is

A modular library for Go microservices, CLIs and web apps. Every directory is an independent package; there is no central entry point. Module `github.com/cgalvisleon/et`, MIT license.

`et.Json` (`map[string]interface{}`) is the common currency: almost every API receives or returns it.

Infrastructure packages (`cache`, `event`, `jsql`) read their configuration from environment variables and connect once in `Load()`; later calls are no-ops.

## Upgrading to v1.0.53

- `router.Publish` / `router.With` no longer prefix `Route.PackageName` onto `Route.Path`: put the full path in the route.
- `jsql` models require a schema. On SQLite, MySQL and Oracle the table is `schema_name` (before, SQLite used the bare name), so existing SQLite databases need their tables renamed.
- `cache.Get*` return `(value, exists, error)`; `cache.ErrNotFound` is gone.
- `jwf.New(id)` takes only the id; flows are persisted through `OnChange`.
- jsql scripts (goja): `where` of a model, query or command takes a JSON condition or a list (`[{status: {eq: "active"}}, {and: {age: {more: 18}}}]`); `and`/`or` are gone. A bare object (`{status: {eq: "active"}}`) or one wrapped in `where` both work.
- `router.Api.Public` / `Session` / `Protected` take `group` first.

## Changes after v1.0.53

- Conditions evaluate in memory as in SQL: `AND` binds tighter than `OR`, and a condition without connector after the first one is an `AND` (before, it was ignored in memory). Review in-memory filters that relied on left-to-right order.
- `like` in memory takes `%` and `_` and ignores case; `*` still works as `%`.
- `et.Wheres.AdddResult` is deprecated: use `AddResult`.
- The `router` rate limit keys are `ratelimit:<METHOD>:<path>`; old keys without TTL can be deleted by hand.
- `jsql` has a sixth driver, `josefina`, that connects to Josefina's Postgres protocol.
- `db.Query` with `from` (and join `to`) reaches any table of the database: a model this process did not define is read from the database catalog when the reference has a schema (`schema.model`), for queries and for `insert`/`update`/`delete`/`upsert`/`bulk`.
- `db.Query` runs programs: `{"steps": {"const", "vars", "do": [...]}}` runs a list of descriptors in one transaction with `{{variables}}`, `as`, `set`, `if`/`then`/`else`, Go-like `for` (range, counter, while, `break`, `continue`, with a cap), `{"query": {...}}` subqueries as values, `script` (JavaScript) and `return`/`error`.
- A `select` with two fields that give the same name (`C.name`, `P.name`) now fails instead of one value silently replacing the other: name one with `field:as`.
- Text search: a model declares `searches` (`{"name": "fts", "fields": ["name", "tags"], "lang": "simple"}`, or `model.DefineSearch`) and a where asks `{"fts": {"search": "pump water -diesel"}}` (words, `"phrase"`, `-excluded`, `or`); `"orders": [{"fts": false}]` sorts by relevance. Postgres uses a GIN `tsvector` index and `ts_rank`, MySQL a `FULLTEXT` index and `MATCH`; the other engines search with `LIKE`. The index is also created on a table that already exists. `"indexes": [{"name": "name", "method": "trgm"}]` adds a `pg_trgm` index for `like '%x%'` in Postgres. Details in `jsql/spec.md` §6.1.
- `full_text`, the search of a model: `"full_text": ["code", "name", "description", "tags"]`, `"full_text_lang": "es"`, `"full_text_langs": ["en"]` (or `model.DefineFullText(fields...)`, `DefineFullTextLang(lang, langs...)`), and a JSQL query (the query described in JSON) asks `"search": "pump water"` or `"search": {"text": "pumps", "lang": "en"}` (`Query.Search(text, lang...)`, `.search(text, lang)` in scripts): joined with `AND` to the whole where and, without `orders`, sorted by relevance. Without `full_text` the query fails with `MSG_FULLTEXT_UNDEFINED`. The lang is an ISO code (`es` → `spanish`, `en` → `english`…; an unknown one is `simple`), also in the operator: `{"fts": {"search": {"text": "…", "lang": "en"}}}`.
- **Behavior change:** the default lang of a search is `spanish` (it was `simple`; `DB_SEARCH_LANG` changes it). Postgres builds one GIN index per declared lang, creates and drops them with `CREATE/DROP INDEX CONCURRENTLY` outside a transaction (without blocking writes), rebuilds an invalid one and drops the search indexes jsql made that no search uses any more; MySQL uses `ALGORITHM=INPLACE, LOCK=SHARED` (writes wait while a `FULLTEXT` is built). `DB_SEARCH_INDEXES=off` turns that off at start and `db.ApplySearchIndexes(model)` applies them by hand.
- **Removed:** the `store` engine (F-23), `cmd/store` and `cmd/storecheck`. The store by dense id is `jstore` (v4: `Insert`, `Update`, `Delete`, `Exists`, `Read`, `ReadFrom`, `Compact`, `Doctor`). Code that imports `github.com/cgalvisleon/et/store` needs v1.0.53 or earlier, or a port to `jstore`.
- `jsql` security (F-67): `db.QueryUntrusted(json, jsql.QueryOptions{...})` runs JSQL that comes from a client or an agent under limits (see "Untrusted JSQL" below); `db.Query` is unchanged. Fixes that keep the SQL of valid input: MySQL escapes the backslash in `db.Sql` arguments and in `drop`/`create`/`alter` of users and databases; INT/FLOAT values that are not numbers are quoted instead of written raw; an aggregate value only takes a field; DDL names must be letters, digits and `_` and defaults are quoted by type; `ReadOnlyQuery` refuses `query_to_xml`, `set_config`, `pg_advisory_*`, `dblink*`, `lo_*`… and takes `ReadOnly.Role`; postgres and josefina connect with `standard_conforming_strings=on`; `DB.ToJson()` and the scripts' `getParams()` show the password as `***`.
- **Breaking:** `cache.New(Params)` and `event.New(Params)`, which open a connection of their own, are now `cache.LoadTo(Params)` and `event.LoadTo(Params)`.
- **Removed:** `stores` (instances, authorization, per-tenant config, form state); no replacement in `et`: define your own `jsql` models.
- **Behavior change:** `cache.Load()` returns an error when `REDIS_HOST` is empty (v1.0.54 to v1.0.57 only: after v1.0.57 it uses the memory of the process again and warns in the log, for one replica). `event.Load()` also needs `NATS_HOST`.
- `jsql` tag fields: a column whose value comes from a REST call built with the row (see "Tag fields" below).
- `jflow` (new): flows, steps, scripts and runs stored with `jsql` and run by `jwf`, with cron, event and webhook triggers.
- `frontend` (new, v1.0.55): secure server of a built SPA that registers itself in the gateway.
- **Go 1.26** (v1.0.55): `go.mod` asks for `go 1.26.0` because of `excelize/v2` v2.11.1. Projects and images on Go 1.25 have to move to an up-to-date Go 1.26.
- v1.0.56 (F-89): `report` (new: the report engine of core-studio and cstudio — contract v1, Handlebars, SVG charts and barcodes, pdf/xlsx/docx/json/csv/html, sources by interface); `crypto` (new: AES-256-GCM secrets from `SECRET`, `v1:`/`enc:` + base64, `KeyHint`); `jsql` process series (`UseSeries`, `NewSerie`, `GenSerie`, `GenSerieTx`, `Series.DefineCode`/`SyncSeries`/`CodeOnInsert`) and read policies (`QueryRead`, `ReadPolicy`); `utility` versions (`Semver`, `NextVersion`, `NextPatch`, `CompareVersion`, `ValidVersion`) and user data (`NormalizeEmail`, `NormalizePhone`, `HashPassword`, `CheckPassword`).
- **Behavior change** (v1.0.56, F-89): `Series.GenSerie`/`GenValue` lock the row of the tag before incrementing it; before, concurrent calls could return the same code.
- `frontend` session mode (v1.0.56, F-87): the browser holds a signed `HttpOnly` cookie instead of the token, and NATS events reach it by SSE (see "Session mode" below). The default mode (`token`) is unchanged.
- `ettp/v2` (v1.0.56): the gateway forwards each `Set-Cookie` once (before, twice) and no longer cuts an event stream (`text/event-stream`) at its timeouts.
- **Security** (v1.0.57): the `Deny` list of the `frontend` proxy could be skipped with a doubly encoded path (`%2561uth`). If you use `Deny` with v1.0.56, upgrade.
- Unreleased fixes: `jstore` could lose the keys of a raw index after two crashes in a row, in a store of an engine that only receives index keys (published versions up to v1.0.57); `jwt.RenewToken` returns an error for an expired or deleted token instead of a panic, and keeps the tenant and role; `dt` reads every type back as it was stored and reports a failed write (`Up` now returns `(*Object, error)`; `GetObject` and `Object.ToString` are gone); a failed `jwf` instance shows `FAILED` and its error at the same time.
- Unreleased, `envar`: `Load` now takes a map that replaces the values in memory, so call it at start-up, before any `Set*` or `Arg*`; `List` returns the values in memory; the `Store` interface and `GetConfig` are gone; `Get` returns its default for a missing or empty variable; `GetDuration` reads a number without unit as seconds (`SHUTDOWN_DELAY=30`).
- Unreleased, `jflow`: steps and scripts can change their `module_id`, checked with `Hooks.Module`; `RunFlowByTag` returns an error if the flow has no Dispatcher (`flow:dispacher:trigger`). `jsql` on PostgreSQL: creating a database that another process has just created is no longer an error.
- Unreleased (F-92): `entity` (new): records of a `jsql` model with attributes, conditions, states, behaviors, calculated attributes, expiration and plugin processes defined as data (see "Business entities" below). Also `jflow.Store.CallFlow` (runs another flow from a host binding, with the call chain) and `DB.ForgetModel` of `jsql` (drops a model from memory without touching its table).

## Packages

Each table lists the main public API of every package. `go doc github.com/cgalvisleon/et/<package>` shows the full list.

### Core data

| Package     | Public API                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | Example                                            |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| `et`        | `Json` (`Str`, `Int`, `Bool`, `Num`, `Time`, `Json`, `ArrayStr`, `ArrayJson`, `ValStr`, `ValInt`, `Set`, `Put`, `Clear`, `Get`, `Update`, `Clone`, `DeepClone`, `ToString`, `ToObject`), `ToJS`/`FromJS`/`JsonOf`/`GoArg` (a `Json` in goja scripts: an object over the same map, keys as properties and its methods by their Go names), `Item`, `Items`, `List`, conditions (`Eq`, `More`, `In`, `Between`, `ToCondition`, `AddCondition`, `EvaluateObject`, `EvaluateValue`, `Fld` (a field reference, `{field: "name"}` in JSON)), `From(items).Where(...).All()`            | `data.ValStr("Cali", "user", "city")`              |
| `jsql`      | `Load`, `LoadTo`, `ConnectTo`, `CreateDB`, `DropDB`, `TestConnection`; `DB.Define`, `DefineModel`, `Query` (JSQL, queries and commands in JSON: queries, commands, `define`, and `drop`/`truncate`/`create`/`alter` of models, schemas, databases and users), `Sql`; `Model.Insert`, `Update`, `Upsert`, `Delete`, `Bulk`, `Select`, `Where`, `WhereByJson`, `DefineValidate`, `DefineTag`; `Query.All`, `One`, `Limit`, `Count`; `NewTx`, `DefineSeries` (`GenSerie`, `GenSerieTx`, `GenValue`, `GenValueTx`); `Bind(source, vars)` (`{{name}}` variables); `Wrapper`, `BindWrapper`, `ToJsMapWrapper` (goja) | `users.Where(jsql.Eq("id", id)).One()`             |
| `entity`    | `Normalize`, `ModelOf(definition)`, `Validate(definition, model)` → `Report`; `New(name, version, definition, model)` → `Entity` (`Check`, `CheckDo`, `Sample`, `View`, `Flow`, `Params`, `Open`); `DefineHistory`; `RelatedModels`; `Records` (`Create`, `Update`, `Delete`, `Do`, `Get`, `Query`, `History`, `Processes`, `CountExpired`, `Expired`, `Expire`); `InvalidError` with one `Failure` per broken rule | `leads.Do(id, "win", params, actor)` |
| `mem`       | `Set`, `Get`, `GetStr`, `GetInt`, `GetJson`, `Delete`, `Exists`, `Keys`, `Clear`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | `mem.Set("k", "v", time.Minute)`                   |
| `ephemeral` | `NewInstance(expiration)`, `Set`, `Get`, `Del`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | `e := ephemeral.NewInstance(time.Minute)`          |
| `dt`        | `Up(key, value)` → `(*Object, error)`, `Get(key)` + the method of the stored type (`Json`, `Item`, `Int`, `Time`…), `Drop`                                                                                                                                                                                                                                                                                                                                                                                                                                                      | `_, err := dt.Up("cfg", et.Json{"a": 1})`          |
| `race`      | `NewValue(v)`, `Get`, `Set`, `Int`, `Increase`, `Map`, `Range`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | `c := race.NewValue(0); c.Increase(1)`             |

### HTTP and RPC

| Package      | Public API                                                                                                                                                                                                | Example                                                                                 |
| ------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| `router`     | `NewApi(name, path, host, port, rpc, version)`, `Api.Public`, `Protected`, `Session`, `Item`, `Items`, `List`, `UseAuthentication`, `UseAuthorization`, `UseLimitRate`                                    | `api.Protected("users", router.GET, "/users/{id}", "Get user", api.Item(200, getUser))` |
| `server`     | `New(name, port)` → `Ettp` (`Mount`, `HandleFunc`, `Use`, `Start`, `Close`); `NewApi`                                                                                                                     | `srv := server.New("api", 3000); srv.Start()`                                           |
| `frontend`   | `New(Config{Name, Path, Port, Host, Dist, Proxy, Security…})` → `Server` (`Start`, `Listen`, `Close`, `Handle`, `Handler`); `MemoryLimiter`, `CacheLimiter`; session mode: `Session`, `Authenticator`, `Grant`, `CacheStore`, `MemoryStore`, `Events` | `frontend.New(frontend.Config{Name: "shop-web", Path: "/app/shop", Dist: dist})`         |
| `ettp/v2`    | `New(name, *Config)` → `Server` (`Public`, `Private`, `SetRouter`, `Use`, `Start`, `Save`, `Reset`)                                                                                                       | `ettp.New("gateway", &ettp.Config{Port: 3300})`                                         |
| `ettp/v1`    | Older gateway: `New(*Config)`, `SetRouter`, `SetProxy`, `SetPortForward`, `PublicRoute`, `PrivateRoute`                                                                                                   | —                                                                                       |
| `middleware` | `Authentication`, `Logger`, `Recoverer`, `RequestID`, `AllowAll`, `GetBearerToken`, `NewMetric`, `SetTelemetryOutput`                                                                                     | `r.Use(middleware.Logger)`                                                              |
| `request`    | Inbound: `GetBody`, `URLParam`, `Query`, `UserID`, `TenantID`; outbound: `Get`, `Post`, `Put`, `Delete`, `Fetch`, `…WithTimeout`, `…WithTls`                                                              | `body, status := request.Get(url, header)`                                              |
| `response`   | `ITEM`, `ITEMS`, `LIST`, `JSON`, `RESULT`, `HTTPError`, `Unauthorized`, `Forbidden`, `Stream`                                                                                                             | `response.ITEM(w, r, 200, item)`                                                        |
| `jrpc`       | `Mount(host, port, services, packageName)`, `Start`, `Call`, `CallJson`, `CallItem`, `CallItems`                                                                                                          | `jrpc.CallJson("Users.Get", et.Json{"id": id})`                                         |
| `tcp`        | `NewServer(id, name)` / `NewClient(id, name)` (`Listen`, `ConnectTo`, `Send`, `Request`, streams), `NewHub(id, name)` (`LoadServer`, `ConnectTo`, `Send`, `SendTo`, `Heartbeat`), `SetSecurity`, `NewTLS` | `srv, _ := tcp.NewServer("", "api"); srv.Listen(":1377")`                               |
| `websocket`  | `NewServer()` (topics, queues, `OnConnect`/`OnSubscribe` with rejection), `NewClient`/`Connect` → `Client` (`Subscribe`, `Publish`)                                                                       | `srv.Publish("orders", msg)`                                                            |

### Infrastructure

| Package      | Public API                                                                                                                                                                                                                                                                                                                     | Example                                                                    |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------- |
| `cache`      | `Load`, `LoadTo(Params)` (a connection of its own), `Set`, `SetText` (reports the failure), `Get`, `GetStr`, `GetInt`, `GetJson`, `GetObject`, `SetObject`, `Delete`, `DeleteByPrefix`, `Incr`, `Exists`, `Expire`, `LPush`, `LRange`, `ObjectSet`/`ObjectGet`, `CollectionPut`/`CollectionFind`                                                                                                            | `v, ok, err := cache.Get("key", "")`                                       |
| `event`      | `Load`, `LoadTo(Params)` (a connection of its own), `Publish`, `Subscribe`, `Queue`, `Stack`, `Source`, `On`, `Unsubscribe`, `SubscribeWith`, `QueueWith`, `StackWith` (by key: several listeners per channel), `UnsubscribeKey`, `HasKey`, `Close`                                                                                                                        | `event.Publish("user:created", data)`                                      |
| `graph`      | `Load()` → `Conn` (`HealthCheck`, `Close`)                                                                                                                                                                                                                                                                                     | `conn, _ := graph.Load()`                                                  |
| `queue`      | `New[T](size, maxEvents, period, handler)`, `Push`, `Len`, `Close`                                                                                                                                                                                                                                                             | `q.Push(item)`                                                             |
| `crontab`    | `New(tag, store, opts...)` (instance; `WithHandler`) or `Load` (global), `CronJob`, `ScheduleJob`, `StopJob`, `StartJob`, `RemoveJob`, `GetJob`, `Http*`; states `pending`→`scheduled`⇄`running`→`finished`/`failed`, `paused`, `missed`, `canceled`; `LastRun`, `WithRetries`, `WithTimeout`; replicas with the same tag elect a leader and fail over | `crontab.CronJob(tag, owner, "0 * * * *", 0, nil, fn)`                     |
| `resilience` | `New()`, `LoadInstance(Params)`, `Instance.Run`, `IsDone`, `IsFailed`, `Stop`                                                                                                                                                                                                                                                  | `inst, _ := r.LoadInstance(resilience.Params{Fn: send, TotalAttempts: 3})` |
| `jstore`     | `Open(Options{Dir, Model, Version})` → `Store` (`Insert`, `InsertMany`, `Update`, `Delete`, `Batch(ops)`, `UpdateIf`, `DeleteIf`, `Exists`, `Len`, `Empty`, `Read(id)`, `ReadMany(ids)`, `ReadFrom(from, limit)`, `ReadOps(from, limit)`, `Retain(op)`, `Gone()`, `Compact(prune)`, `Close`) and `Doctor(opts)`; binary data by dense id, one store per model, index on disk (paged `.ref`), one `.wal` per batch with one fsync, only a fixed-size state in memory, `Insert`/`Update` take `any`; field indexes on disk: sorted (copy-on-write B+tree, one or more fields, optionally unique) and bitmap (`CreateIndex`, `DropIndex`, `Indexes`, `Find`, `Range`, `Count`) (F-64 v4); raw-key indexes (`IndexRaw`: `IndexPut`, `IndexDel`, `KindIndexPut`/`KindIndexDel` in `Batch`, `ScanRaw`, `RawGet`, `RawValue`, `RawOwner`, `RawCount`, `RawReset`, `RawReady`) (F-65); `OpenEngine(EngineOptions{Dir})` → `Engine` (`Open(model)`, `Stores`, `Batch(ops)` across stores, `ReadMany(keys)`, `Lens`, `ReadOps`, `Retain`, `Gone`, `Close`) and `DoctorEngine`: many stores with one writer, one global `Op` and one `.wal` + fsync per batch (F-65); `Snapshot()` → `Snap` (reads fixed at one `Op`) and `Begin()` → `Txn` (snapshot isolation, buffered writes, `Mark`/`RollbackTo`, `Commit` as one command) (F-65); deferred writes that do not wait for the fsync (`Deferred()`, `BatchDeferred`, `CommitDeferred`, `WaitDurable`, `WaitOp`, `DurableOp`) (F-65); the `Op`s a command took (`BatchOps`, `BatchDeferredOps`, `CommitOps`, `CommitDeferredOps` → `Ops{First, Last}`) (F-65) | `id, _ := s.Insert(et.Json{...})` |

### Security

| Package   | Public API                                                                                                                                         | Example                             |
| --------- | -------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------- |
| `jwt`     | `NewToken`, `NewAuthentication`, `NewAuthorization`, `NewAppToken`, `NewEphemeralToken`, `Validate`, `RenewToken`, `DeleteToken`                   | `claim, err := jwt.Validate(token)` |
| `claim`   | `NewToken`, `NewAuthenticationToken`, `ParseToken`, `Claim.ToJson`                                                                                 | `c, _ := claim.ParseToken(token)`   |
| `senders` | Send providers moved from core-studio: `New(provider, params)` → `Sender` (`SendSMS`, `SendEmail`, `SendWhatsApp`) for `infobip`, `labsmobile` (SMS), `meta` (WhatsApp Cloud over `jwsp`, plus its webhook reader), `gupshup` (WhatsApp), `resend` (email) and `mock` (records in the tenant cache, sends nothing); `TemplateManager` for WhatsApp templates; `NewReceiver("imap", params)` reads a mailbox | `s, _ := senders.New("infobip", params); s.SendSMS(senders.SMS{To: to, Text: text})` |
| `service` | `LoadSend(tenantId, name, email)` → `Send` (`SendOTPEmail`, `SendOTPSMS`, `VerifyOTP`, `SendEmail`, `SendSMS`, `SendWhatsapp`); `LoadLocalStorage` | `ok, _ := send.VerifyOTP(key, otp)` |
| `utility` | `Hash`/`Match` (bcrypt), `EncryptAES`/`DecryptAES`, `HashSHA256`, `GetOTP`, `ValidEmail`, `ValidPhone`, `ToBase64`; `NormalizeEmail`, `NormalizePhone`, `HashPassword`/`CheckPassword`; `Semver`, `NextVersion`, `NextPatch`, `CompareVersion` | `h, _ := utility.HashPassword(password)` |
| `crypto`  | `New(secret, Options{Prefix, Passthrough})` / `FromEnv(opts, names...)` → `Cipher` (`Encrypt`, `Decrypt`, `IsEncrypted`); `Encrypt`/`Decrypt` (`v1:`); `KeyHint`, `Hint` | `c, _ := crypto.FromEnv(crypto.Options{}); s, _ := c.Encrypt(pwd)` |

### Scripting, workflows and AI

| Package | Public API                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | Example                                                        |
| ------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------- |
| `jwf`   | `New(id)` → `WorkFlow` (`NewFlow`, `Run`, `GetInstance`, `RunInstance`, `StopInstance`, `OnChange`); `Flow.Step`, `Error`, `AddStep`; `LoadFlow`, `Run` (code, bindings, reads → last value and the globals read back), `RunCode`, `RunScripts`, `Bindings` (the standard bindings: console, fetch, cache, event, jrpc…), `Binder`, `GoValue` (a Go value for scripts); `Instance.OnLog` / `Step.OnLog` (console); script `ctx`/`params` (`set`, `put`, `view`, `omit`, `get`…) and status bindings (`statusActive`, `statusList()`…); `evaluateObject`/`evaluateValue` and field references (`field`, `sum`, `year`…) | `wf.Run("signup", "signup", "", "", ctx, nil, true, userId)`   |
| `jflow` | `Define(db, schema, Host)` → `Store` (`SetHooks`, `Mount`, `SeedSteps`, `NewFlow`, `UpdateFlow`, `RunFlow`, `RunFlowByTag`, `TestFlow`, `StartTriggers`, `StopTriggers`); `ValidateFlow`, `ComposeFlow` | `store.RunFlowByTag(scope, "signup", ctx)` |
| `jia`   | `New(tag, store, userId)`, `Load(id, store)` → `Ia` (`SetModelAgent`, `SetContextAgent`, `SetSkillAgent`, `Conversation`, `Embed`, `LoadRouter`); `NewApiSkill`                                                                                                                                                                                                                                                                                                                                                                                                                                                        | `conv, _ := ai.Conversation(ctx, "support", to, name, prompt)` |
| `ia`    | `Load(db, schema, Config)` → `Rag` (`IngestFile`, `IngestSQL`, `Ask`, `ListDocuments`, `DeleteDocument`, `ListMessages`, `LoadRouter`); `LoadIndex` → `IngestText`, `Search`, `DeleteDocumentsOf`, `DeleteProject` with an `Embedder` (`HttpEmbedder`); `ExtractFile`, `RowsText`                                                                                                                                                                                                                                                                                                                                      | `rag.Ask(ctx, tenant, project, conv, user, "question")`        |
| `cmds`  | `NewStage`, `NewStep`, `AppendCmd`, `RunOS`, `RunSSH`, `Load(file)`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | `cmds.NewStep("build", "").AppendCmd("go build ./...")`        |

### Messaging

| Package   | Public API                                                                                                                                                                                                                                                               | Example                                                                 |
| --------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------- |
| `aws`     | `NewS3AWS(Params)` (`Uploader`, `UploaderB64`, `UploaderFile`, `Download`, `Delete`; `UploadStream`, `List` and `Open` for large files in a stream; `Params.Endpoint`/`PathStyle` for S3-compatible services such as MinIO or SeaweedFS), `NewSenderAWS(Params).SendSMS` | `s3.Uploader(bucket, name, "image/png", data)`                          |
| `brevo`   | `SendEmail…`, `SendSms…`, `SendWhatsapp…` (`Transactional` / `Promotional`)                                                                                                                                                                                              | `brevo.SendEmailTransactional(sender, to, subject, html, params)`       |
| `infobip` | `NewSenderInfobip(Params)` (`SendSMS`, `SendEmail`, `SendWhatsApp`)                                                                                                                                                                                                      | `s.SendSMS([]string{"+57..."}, "Hi {{name}}", params, "Transactional")` |
| `jwsp`    | `New(token, phoneNumberId)` → `*Client` (v25.0): `Send(ctx, Message)` (text, media by id/link, template with real components, buttons, list, cta_url, location, contacts, reaction, `ReplyTo`, `CallbackData`), `MarkRead`, `Templates`/`CreateTemplate`/`UpdateTemplate`/`DeleteTemplate`, `UploadMedia`/`GetMedia`/`DeleteMedia`, `*Error` (`IsReengagement`, `IsRateLimit`), webhooks `VerifyHandler`, `ParseWebhook`, `Handler` (HMAC-SHA256) | `c.Send(ctx, jwsp.TextMessage("57300...", "Hello"))` |

### Utilities

| Package            | Public API                                                                                                                                                                                                             | Example                                                              |
| ------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------- |
| `envar`            | `GetStr`, `GetInt`, `GetInt64`, `GetBool`, `GetFloat`, `GetDuration`, `Set*`, `Arg*`, `Load`, `List`, `Validate`                                                                                                                       | `port := envar.GetInt("PORT", 3000)`                                 |
| `logs`             | `Info`, `Infof`, `Debug`, `Warn`, `Alert`, `Alertf`, `Error`, `Errorf`, `Fatal`, `Panic`                                                                                                                               | `logs.Errorf("failed: %v", err)`                                     |
| `stdrout`, `color` | `Printl`, `Traces`, `SetStdout`; `Red`, `Green`, `Yellow`, `Blue`…                                                                                                                                                     | `fmt.Println(color.Green("ok"))`                                     |
| `validator`        | `New()`, `Field`, `Required`, `NotEmpty`, `Min`, `Max`, `Between`, `MinLength`, `MaxLength`, `Pattern`, `Values`, `IsEmail`, `IsPhone`, `IsMobile`, `IsName`, `IsText`, `IsUrl`, `IsUuid`, `IsDate`, `IsSlug`, `IsIdentifier`, `IsTableName`, `NoSqlInjection`, `NoCode`, `Strict`, `IsSQL`, `IsCode`, `Validate`, `ValidateFields`, `ByJson`, `ToJson`, `Wrapper` (goja)                               | `validator.New().Field("email").Required().IsEmail().Validate(body)` |
| `reg`              | `UUID` (v7, ordered), `ULID`, `XID`, `SID` (11 chars, sortable; node from `SID_NODE`), `SIDInt`, `EncodeSID`/`DecodeSID`/`SIDParts`, `NewSIDGenerator(node)`, `GenSnowflake` (the SID as 19 digits), `GetUUID(id)`, `GenULID(tag)`, `TagULID` | `id := reg.SID() // "0S2ZTw7OCm0"`                                   |
| `strs`             | `Format`, `Parse`, `Titlecase`, `Lowcase`, `RemoveAccents`, `Split`, `IsEmpty`, `HtmlToText`                                                                                                                           | `strs.Parse("Hi {{name}}", vars)`                                    |
| `timezone`         | `Now`, `NowStr`, `Add`, `Format`, `Parse`, `Location`                                                                                                                                                                  | `t := timezone.Now()`                                                |
| `units`            | `NewQuantity(val, unit)`, `Load`, `To`, `ToStr`                                                                                                                                                                        | `q.To(units.UnityKilometer)`                                         |
| `report`           | `Definition(config)`, `Data`, `ParamsOf`, `RenderHtml`, `Export`/`ExportFile` (pdf, xlsx, docx, json, csv, html), `Render`, `Document`, `SimplePdf`, `HtmlPdf`, `RowsXlsx`, `RegisterSource`, `Send(…, Sender)`, `CanRun`, `Due`, `JsqlQueryOk`, `BindSql` | `report.Export(def, rep, report.Runner{}, params, "pdf")` |
| `xls`, `csv`       | `ReadXls*` / `ReadCsv*` (`GetSheet`, `GetData`, `GetRows`); `NewXls` / `NewCsv` (`ToFile`, `ToWriter`, `ToHttp`)                                                                                                       | `csv.NewCsv(rows).ToHttp(w, "report.csv")`                           |
| `file`             | `Load[T]`, `Save`, `LoadOrSave[T]`, `MakeFile`, `MakeFolder`, `NewWatcher` (`OnWrite`, `OnCreate`, `Load`)                                                                                                             | `file.Save("cfg.json", cfg)`                                         |
| `iterate`          | `Start`, `Segment`, `End` (timings)                                                                                                                                                                                    | `iterate.Start("load")`                                              |
| `msg`              | Shared message constants                                                                                                                                                                                               | —                                                                    |

## Usage examples

### `et.Json`

Typed accessors walk nested keys; the `Val*` variants take a default.

```go
data := et.Json{"user": et.Json{"name": "Ana", "age": 30}}
name := data.Str("user", "name")            // "Ana"
age := data.Int("user", "age")              // 30
city := data.ValStr("Cali", "user", "city") // default when missing
data.Set("active", true)
```

JSON text is read leniently: `et.ToJson`, `Scan`, `Json(key)`, `Array`/`ArrayJson` also accept raw line breaks inside strings, text escaped once more (`{\"a\":1}`) or encoded twice. Numbers keep their form: `Str` gives `"1"` for an integer and `"3.1"` for `3.10` (no added or lost decimals), integers beyond 2^53 stay exact (`int64`), and `ArrayInt`, `MapInt`… read any number or numeric text. `Bool` takes `true`/`false`, `1`/`0` and `yes`/`no`, `si`/`no`, `on`/`off` texts.

```go
j, _ := et.ToJson("{\"note\": \"line 1\nline 2\", \"id\": 9007199254740993, \"price\": 3.10, \"active\": \"1\"}")
j.Str("id")      // "9007199254740993"
j.Str("price")   // "3.1"
j.Bool("active") // true
```

### `jsql`: models and queries

A model creates its table on `Init()`. Keys without a column are stored in the JSON `_source` column and can be queried like any column.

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

A column or attribute can declare the data it accepts with the rules of [`validator`](#validation) (the keys of `ByJson`), in `Column.Validate` or with `DefineValidate`:

```go
users.DefineValidate("email", et.Json{"not_empty": true, "is_email": true, "max_length": 120})

// or in a JSON definition, also in the columns of a detail
{"name": "email", "type_column": "column", "type_data": "text", "validate": {"is_email": true}}

_, err := users.Insert(et.Json{"id": "u2", "email": "ana"}).One()
errors.Is(err, jsql.ErrInvalidData) // true: invalid data: the field email must be a valid email
```

`insert`, `bulk`, `update` and `upsert` check them after the `before` triggers and write nothing when a value fails. A field that does not come is not checked (for that, `DefineRequired`), and an update checks only the fields that change, so an old row with invalid data can still be edited. An unknown rule, an invalid pattern or `required` fails when the model is defined. `db.Sql` and the rows already stored are not checked.

Queries and commands can also be described in JSON (the **JSQL** format: a JSQL query, a JSQL command):

```go
items, _ := db.Query(et.Json{
    "select":   []any{"U.name", "count(O.id):orders"},
    "from":     "public.users:U",
    "left join": []any{et.Json{"to": "public.orders:O", "on": []any{et.Json{"O.user_id": et.Json{"eq": "U.id"}}}}},
    "group by": []any{"U.name"},
    "limit":    20,
})
```

`from` and the join `to` can name any table of the database, defined in this process or not: with a schema (`"sales.clients:C"`), a table the process did not define is read from the database catalog, its `_source` attributes included, and it can also be the target of `insert`, `update`, `delete`, `upsert` and `bulk`. Two selected fields cannot give the same name in the result; use `field:as` (`"P.name:product"`).

Several descriptors can run as one program, in one transaction (see [`jsql/spec.md`](jsql/spec.md) §8.4):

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

Drivers: `postgres`, `sqlite` (no CGO), `oracle` 19c+, `mysql` 8.0+, `mssql` 2022+ and `josefina` (Josefina's Postgres protocol; it does not create databases, and it keeps a model's attributes at the root of the document instead of in `_source`). The full behavior is in [`jsql/spec.md`](jsql/spec.md); the public API is gathered in [`jsql/catalog.go`](jsql/catalog.go).

### Tag fields (`DefineTag`)

A tag field is not stored: its value comes from a REST call built with the data of the row. The url, `Params`, `Headers` and `Body` take `{{field}}` (a column or attribute of the model) and `{{auth.x}}` (a value given with `Auth`).

```go
orders.DefineTag("state", jsql.TagConfig{
    Method:  "GET",
    Url:     "https://billing.example.com/orders/{{id}}",
    Headers: et.Json{"Authorization": "{{auth.Authorization}}"},
    Result:  "result.state", // path of the value in the JSON response
    Timeout: 5,              // seconds: 10 by default, 60 at most
    Default: "unknown",      // value when the call fails
})

items, _ := orders.Select("id", "total", "state").
    Auth(et.Json{"Authorization": "Bearer " + token}).
    Where(jsql.Eq("client_id", "c1")).
    All()
```

The call runs only when the select names the field, never with an empty select or `*`. A query makes up to 8 calls at once; one that fails gives `Default` and is logged, and the query goes on. A tag cannot be used in `where` or `orders`. `Model.TestTag(name, values, auth)` runs it with test values and keeps the outcome in the definition. Details in [`jsql/spec.md`](jsql/spec.md) §7.

### Untrusted JSQL (`QueryUntrusted`)

`db.Query` trusts its caller: a descriptor can run scripts, administration (`drop`, `truncate`…), `define` and programs. JSQL that comes from a client or an agent goes through `db.QueryUntrusted` (or `QueryUntrustedTx`):

```go
items, err := db.QueryUntrusted(body, jsql.QueryOptions{
    Schemas:   []string{"sales"}, // tables not defined in this process: only these schemas
    MaxRows:   200,               // limit <= 0 or larger becomes 200; update/delete touch at most 200
    Authorize: func(model *jsql.Model, op string) error { return canAccess(user, model, op) },
})
```

By default it refuses `before_*`/`after_*` scripts and `script` steps (`AllowScripts`), administration (`AllowAdmin`), `define` (`AllowDefine`, never over an existing model) and programs (`AllowPrograms`); never reads a system schema (`pg_*`, `information_schema`, `mysql`, `sys`…); refuses a hidden field of the model in select, where, order and group, and in the data of insert, update, upsert and bulk (also `hidden->…` and inside `_source`) unless `AllowHiddenWrite`; caps the `validate` rules of a `define` (`values` up to `MaxIn` items, `pattern` up to 1000 characters); requires a `where` in `update` and `delete`; caps `in` lists (`MaxIn`), search texts (`MaxSearch`), steps and `for` turns (`MaxSteps`) and the time of a program (`Timeout`); resolves at most `MaxRelations` details, masters and rollups per select (10), `MaxDepth` levels deep (2), loading at most `MaxDetailRows` rows per parent (100) and calling `Authorize` for their models; answers a database error as "the database could not run the request (ref …)" without table or column names (the full error goes to the log with that reference, and `errors.Unwrap` gives it to the service); and treats a table that an earlier `Query` read from the catalog as undefined. Other settings: `DB_REFLECT_TTL` (seconds, or `db.SetReflectTTL`) reads a catalog table again once older, and `db.ForgetReflected(schema)` drops those models; `create`/`alter user` on Postgres sends the SCRAM-SHA-256 verifier instead of the password, so the server log never holds it; `DB_DEBUG_VALUES=false` hides the text values in the debug log, `JWF_SCRIPT_TIMEOUT` (ms, or `jwf.SetScriptTimeout`) interrupts long scripts, `DB_MULTI_STATEMENTS=false` turns off MySQL's multi-statements (commands that return rows need them). TLS stays off by default: turn it on with `DB_SSLMODE=verify-full` (postgres, josefina) and `DB_SSL=true` with `DB_SSL_VERIFY=true` (oracle).

### Read-only queries and series (`QueryRead`, `UseSeries`)

```go
// A view or a report source: only select, on the project's schemas, never its configs table
policy := jsql.ReadPolicy{Schemas: []string{"app", "sales"}, Deny: []string{"app.configs"}}
rows, err := db.QueryRead(definition, policy, jsql.QueryOptions{MaxRows: 1000})

// Every code comes from a series: raise it to the highest code and fill it on insert
series, _ := jsql.DefineSeries(db, "app")
jsql.UseSeries(series)
err = series.DefineCode("team", "TEA-%08d", teams) // teams *jsql.Model
code, _ := jsql.GenSerie("team")                  // TEA-00000002
```

### Business entities (`entity`)

An entity describes, as data, something of the business stored in a `jsql` model: which records are its own (`kind`), its attributes, the conditions they must meet, its states and the behaviors that move it from one to another.

```go
definition, err := et.ToJson(`{
    "kind": {"field": "kind", "value": "lead"},
    "attributes": [
        {"name": "name", "type_data": "text", "required": true},
        {"name": "email", "type_data": "text", "unique": true},
        {"name": "amount", "type_data": "float"}
    ],
    "conditions": [{"name": "amount", "on": ["create", "update"], "where": [{"amount": {"more_eq": 0}}], "message": "The amount cannot be negative"}],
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

- A record that breaks the rules gives an `*entity.InvalidError` with every failure (`field`, `rule`, `message`); `Check` and `CheckDo` apply the rules without a database.
- The state and the discriminator never change through `Update`, only through a behavior. `Do` checks the role, the state it starts from and the params. It does not run the flow of the behavior: `lead.Flow(name)` gives its tag for the caller to run it.
- `Query` filters and sorts only by the fields it returns, and an `or` cannot bring records of another entity.
- The history is written in the same transaction and must be in the same database; `OnChange` runs after the commit.
- Unique attributes hold across replicas only in PostgreSQL; in the other engines, only inside one process.
- `Actor{System: true}` (a cron, an event: nobody behind it) skips the role check of a behavior, never its rules.

Three more keys of the definition are optional (here with one more state, `lost`, and a behavior `lose` from `open` to `lost`):

```json
"calculated": [
    {"name": "orders", "type": "rollup", "model": "sales.orders", "field": "customer_id", "agg": "count"},
    {"name": "score", "type": "tag", "tag": {"method": "GET", "url": "https://api.example.com/score/{{id}}", "params": {"id": "{{id}}"}, "result": "score"}}
],
"expiration": {"behavior": "lose", "days": 30},
"processes": [{"name": "quote", "plugin": "quotes", "roles": ["seller"], "from": ["open"], "params": {"customer": "{{id}}"}}]
```

- `calculated` attributes are read with the record; they are never stored, written, filtered or sorted. A `rollup` (`count`, `sum`, `avg`, `min`, `max`) groups another model, whose table comes from `Options.Table`; a `tag` is a REST call, only in `Get`, with `Options.Auth` as its `{{auth.x}}`. One that fails does not fail the read: it is null (or the `default` of the tag) and is named in `_errors`.
- `expiration` applies a behavior to the records whose date (`field`, `updated_at` by default) is that many days old. The behavior must go from some states to a different one and have no required params. The caller decides when: `Expired(after, limit)` gives the ids and `Expire(id)` checks again, inside the transaction, that the record is still overdue.
- `processes`: `Processes(id, roleId)` gives what a plugin can do with the record for that role and state, with its `params` bound; opening them belongs to the UI.

### HTTP API with `router`

```go
api := router.NewApi("users", "/api/users", "localhost", 3000, 4000, 1)
api.UseAuthentication(middleware.Authentication)
api.Public("version", router.GET, "/version", "Get the version", api.Item(http.StatusOK, getVersion))
api.Protected("users", router.POST, "/query", "Query users", api.List(queryUsers))
http.ListenAndServe(":3000", api.Router)
```

A plain handler uses `request` to read and `response` to write:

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

### Request telemetry and Grafana

`middleware.Logger` (used by `router` and `server`) writes one line per request to stdout. `TELEMETRY_FORMAT` picks it: `text` (the colored line), `json` (one JSON object per request, for Loki/Grafana) or `off`; unset, it is `text` on a terminal and `json` elsewhere (a container). `TELEMETRY_LOG=errors` writes only the failed or slow requests (status ≥ 500 or latency ≥ `LATENCY_LIMIT` ms; default `all`). `SetTelemetryOutput(w, format, filter)` changes the writer, format and filter at runtime (empty = the variable). The query string is never written. With `off` and no NATS the middleware does nothing (no metric, no `ServiceId` header); the request counters of `cache.CallMetrics` run only for the text line, NATS or `NewMetric` (the 429 of `ettp`).

```json
{
  "time": "2026-10-29T15:04:05.123-05:00",
  "level": "INFO",
  "msg": "http.request",
  "http.request.method": "GET",
  "http.route": "/users/{id}",
  "url.path": "/users/123",
  "url.scheme": "http",
  "http.response.status_code": 200,
  "duration_ms": 12.84,
  "response_time_ms": 11.9,
  "search_time_ms": 0,
  "http.request.body.size": 0,
  "http.response.body.size": 2048,
  "client.address": "10.0.0.4",
  "server.address": "pod-1",
  "user_agent.original": "curl/8.7.1",
  "trace_id": "",
  "service_id": "…",
  "app_name": "…"
}
```

`level` is `ERROR` for a 5xx, `WARN` for a 4xx or a latency over `LATENCY_LIMIT` ms. `http.route` is the route pattern (chi's, or the one set by `ettp`), so it does not grow with ids. Grafana Alloy or Promtail ship the container's stdout to Loki; keep the Loki labels to the service and `level`, and query the rest from the JSON (the `json` parser turns dots into `_`):

```logql
sum by (http_route) (rate({service="tenants"} | json [1m]))                                        # requests per second
quantile_over_time(0.95, {service="tenants"} | json | unwrap duration_ms [5m]) by (http_route)     # p95 latency
sum(rate({service="tenants"} | json | http_response_status_code >= 500 [5m]))                      # 5xx per second
```

With NATS connected, the `telemetry`, `telemetry:log` and `telemetry:overflow` events are still published.

### Cache and events

`cache.Get` returns `(value, exists, error)`: a missing key is `def, false, nil`.

```go
cache.Load() // REDIS_HOST
cache.Set("session:u1", "token", time.Hour)
token, ok, _ := cache.Get("session:u1", "")

event.Load() // NATS_HOST
event.Subscribe("user:created", func(m event.Message) { logs.Info(m.ToString()) })
event.Publish("user:created", et.Json{"id": "u1"})
```

### Conditions in memory and in SQL

**A where gives the same rows in memory as in the database.** `et.EvaluateObject`, `et.EvaluateValue` and `et.From(...).Where(...)` follow SQL: `AND` binds tighter than `OR`, a condition without connector after the first one is an `AND`, integers compare exactly (also IDs beyond 2^53), `like` takes `%` and `_` without telling case apart, and `between` takes `[min, max]` or `{min, max}`. The rules are in `et/spec.md`.

```go
conds, _ := et.ToConditions([]et.Json{
    {"name": et.Json{"like": "%maria%"}},
    {"or": et.Json{"vip": et.Json{"eq": true}}},
    {"and": et.Json{"age": et.Json{"between": []any{18, 65}}}},
})
ok := et.EvaluateObject(row, conds) // name LIKE '%maria%' OR (vip AND age BETWEEN 18 AND 65)
```

### Conditions with field references

**Compare against another field, not a literal.** A condition value `{"field": "name"}` names a field: in memory it is another attribute of the evaluated object (an aggregate such as `sum(items->price)` applies to it); in a jsql query it is a column of the query, also in `havings`.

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

In jwf and jsql scripts, `field`, `sum`, `count`, `year`… build the reference:

```js
evaluateObject(params, [
  { age: { more_eq: field("min_age") } },
  { and: { total: { eq: sum("items->price") } } },
]);
```

### Validation

```go
ok, err := validator.New().
    Field("email").Required().IsEmail().
    Field("age").Min(18).Max(120).
    Validate(body)
```

The same rules can come from JSON (`ByJson`) and be saved back with `ToJson`. `values` (`Values(...)` in Go) allows only those values; on a list, each item. An unknown condition or an invalid pattern returns an error.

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

Beyond the basic rules there are formats for common data and two detectors:

| Go | JSON | Accepts |
|---|---|---|
| `IsEmail()` | `is_email` | An email; rejects `a..b@x.com`, `.a@x.com`, `a@x..com`, `a@-x.com` |
| `IsMobile()` | `is_mobile` | A Colombian mobile (`3001234567`, `+573001234567`) or `+` and 8 to 15 digits of another country |
| `IsName()` | `is_name` | Letters of any language, spaces, `'` (also `’`), `-` and `.` |
| `IsText()` | `is_text` | Letters, numbers, spaces, common punctuation (also `“ ” ’ – — …`) and `$` before a number (`$50`), without SQL, code or commands |
| `IsUrl()` | `is_url` | An `http` or `https` address |
| `IsUuid()` | `is_uuid` | A UUID with hyphens |
| `IsDate()` | `is_date` | `2006-01-02` or RFC 3339 (`2006-01-02T15:04:05Z`) |
| `IsSlug()` | `is_slug` | `my-code_1` |
| `IsIdentifier()`, `IsTableName()` | `is_identifier`, `is_table_name` | A SQL name; `IsTableName` also `schema.table` |
| `NoSqlInjection()` | `no_sql_injection` | Anything in which `validator.IsSQL(text)` finds no SQL |
| `NoCode()` | `no_code` | Anything in which `validator.IsCode(text)` finds no HTML, scripts, templates or commands |

```go
ok, err := validator.New().Strict(). // rejects keys without a field
    Field("name").Required().IsName().MaxLength(80).
    Field("mobile").IsMobile().
    Field("filters").NoSqlInjection().NoCode(). // also inside lists and objects
    Validate(body)
```

From `IsMobile` on, the formats reject a value that is not a text and accept an empty one unless the field is `Required` or `NotEmpty`; on a list they check each item. Lengths count characters of a text and items of a list. In jwf scripts the same rules are camelCase: `validator().strict().field("name").isName().noCode().validate(params)`.

`IsSQL` and `IsCode` look for usual attacks, so they can miss one or reject an unusual text (`NoCode` rejects any `|` or `&&`). They add to, and never replace, query parameters, HTML escaping and separate program arguments.

### Batching queue

The handler runs when `maxEvents` items gather or `period` elapses; `Close()` flushes.

```go
q := queue.New[et.Json](1000, 100, 5*time.Second, func(ctx context.Context, batch []et.Json) error {
    return save(batch)
})
q.Push(et.Json{"id": 1})
defer q.Close()
```

### Binary store by dense id (`jstore`)

`jstore` stores data by a dense `uint64` id, one store per model, without keeping anything that grows with the ids in memory: the only thing in memory is a fixed-size state struct (F-64, v4). The index, `<model>.ref`, is a file of 16 KB pages where the position of an id is a computation, so a read is one `pread` of the index and one of the record. Files live in `<Dir>/<model>/`: `data/` (`.segment` for inserts and updates, `.recycle` for deleted records), `wal/` (one `.wal` per batch until its data is fsynced), `refs/` (`.ref`, `.state` and `.ops`) and `index/` (`<model>.index` with the definitions, one `.btree`, `.bitmap` or `.raw` per index).

**Writes.** `Insert(data)` gets its id from the store (an atomic counter; ids are never reused) and returns it; `Update(id, data)` writes a new version and is blind (it does not check that the id exists); `Delete(id)` copies the record to the `.recycle` and marks it deleted. `data` is `any`: `[]byte` and `json.RawMessage` are stored as is, a `string` as text, `nil` as empty, anything else (`et.Json`, a struct) as JSON. `InsertMany(datas)` stores several records as one command — consecutive ids in the order of `datas`, one batch, one `.wal`, one fsync — all or nothing: if one record fails (too large together for an empty segment, `json.Marshal`, a repeated value on a unique index, against the store or among themselves) none is stored; the checks that can run in the caller's goroutine run before taking ids, and when the leader rejects it its ids stay as a hole. A command is never split between two segments, so after a crash an `InsertMany` is either whole or absent. With one writer on macOS (Apple M5, 250 B records) that is ~18,000 records/s with groups of 100 and ~85,000 with groups of 1,000, against ~230 `Insert`/s; with 256 writers, ~150,000–160,000 against ~22,000.

**Transactions and optimistic control.** `Batch(ops)` writes several `BatchOp{Kind, ID, Data, IfOp}` (`KindInsert`, `KindUpdate`, `KindDelete`) as one command — one batch, one `.wal`, one fsync, never split between segments — and returns the ids of its inserts in order. All or nothing: if one op fails none is applied and the error is an `*OpError{Index, Err}` naming the op (`errors.Is` reaches `Err`): `json.Marshal`, `ErrTooLarge`, an update or delete of a missing or deleted id (`ErrNotFound`), a version that does not match (`ErrConflict`), a repeated unique value against the store or between ops of the batch (`ErrDuplicate`), an id repeated among its updates and deletes (`ErrRepeated`); more than 65,536 ops is `ErrCount`. Ops apply in order, so a unique value released by an op can be taken by a later one. After a crash a batch is whole or absent, indexes included. Every `Record` carries `Op`, the number of the operation that wrote that version: `UpdateIf(id, data, op)` and `DeleteIf(id, op)` (and `IfOp` in a batch) write only if the id is active and its current `Op` is still `op`, compared by the leader under its lock, otherwise `ErrConflict` — read, decide, write, retry on conflict. No multi-record read sees a batch (or an `InsertMany`) half applied: the leader publishes its `Ref`s and index roots inside the odd window of a seqlock, and `ReadMany`, `ReadFrom`, `Find`, `Range` and `Count` retry if the counter was odd or moved (after 4 tries they wait for the window to close instead of spinning); `Read` of one id sees the old or the new version whole. Once `Batch` returns, all of it is visible. On macOS (Apple M5, 250 B, mixed 40 % insert, 40 % update, 20 % delete) a `Batch` of 100 ops reaches ~15,700 ops/s with one writer and ~117,000 with 256, against ~230 and ~19,000 for the same ops one by one; `UpdateIf` without contention costs the same as `Update` (~21,000/s with 256 writers), and 256 writers on one id land ~220 updates/s.

**Concurrent writes.** Commands wait in a batch and the first one leads: it writes the batch's `.wal` (one `pwrite` per header and per data slice, no buffer copy), runs one fsync for the whole batch, then writes the records and their `Ref`s and answers. The data files and the index are fsynced every 32 batches and on `Close`; `Open` replays the `.wal` files left by a crash. With 256 writers on macOS that is about 20,000 `Insert`/s; with one writer, about 230.

**Reads.** `Exists(id)` says whether the id has an active record. `Len()` returns how many active records there are (inserted and not deleted) and `Empty()` whether there are none, in O(1): a counter in memory that each batch moves when it publishes its `Ref`s (a failed `Batch` or `InsertMany` does not count; `Compact` does not change it). `Close` saves it in the `.state` (format 3, 128 B per copy; a format 2 `.state` still opens); after a crash, or with an older `.state`, `Open` counts it once by walking the `.ref` (24 B per id, about 24 MB per million ids), and `Doctor` counts it from the rebuilt `.ref`. It is named `Len` because `Count(name, value)` counts a value of an index. `Read(id)` returns its `Record` (`ErrNotFound` for a hole or a deleted id). `ReadMany(ids)` reads several ids (any order, repeats allowed, at most 65,536) and returns one `Record` per id in the requested order; a missing, hole or deleted id comes back with `Status: jstore.Deleted` and `Data: nil`. It reads the `Ref`s of nearby ids in one `pread`, sorts the records by position and fetches the ones of a file that are less than 4 KB apart in one `pread` of at most 1 MB. With a warm cache on macOS (Apple M5), 1,000 ids within a window of 5,000 read 2.7× faster than 1,000 `Read`s; 1,000 ids spread at random over 500,000 take about the same (0.9×). `ReadFrom(from, limit)` returns a page of active records in id order and `next`, the `from` of the next page (0 when there are no more). Reads take no locks: each record is checked against its `Ref` and the `Ref` is read again on a mismatch. `ReadMany` and `ReadFrom` read only the `Ref`s inside the seqlock and the records after it, so a concurrent batch costs little: 1,000 random ids out of 100,000 take ~1.1 ms alone and ~4.5 ms while 16 writers run ~1,800 `Batch`es of 10 updates per second (5.3 ms before the seqlock; 14.7 ms when the whole read was inside it).

**Indexes.** `CreateIndex(IndexDef{Name, Fields, Kind, Unique})` indexes fields of the JSON (`Fields` are paths, `"a.b"`) and fills it from the records already stored without stopping writers, whose changes also enter (its queries answer `ErrIndexBuilding` until it is done): a sorted index is built in bulk — the keys are read in parallel, sorted (in temporary runs when they pass 64 MB) and written bottom-up into a dense tree, then the changes writers made meanwhile are applied — and a bitmap is filled online in groups of 1,000. A unique index fails with `ErrDuplicate` if, when it finishes, two records hold the same value, also when a writer stored the repeat during the build. With 706,188 records of ~250 B, a unique index on random keys takes 0.34 s (23.6 MB) and a composite one 0.35 s. Two kinds, both on disk in `<Dir>/<model>/index/`: `IndexSorted`, a copy-on-write B+tree of 4 KB pages over one or more fields (equality, a prefix of the fields, ranges and order; `Unique` rejects a repeated value with `ErrDuplicate`, also between two commands of the same batch), and `IndexBitmap`, one block of bits per value for a field with few distinct values (at most 256; `Find` and `Count` without reading records). `Find(name, value, limit)` returns the ids with a value (`[]any{...}` for the first fields of a composite index), `Range(name, from, to, limit, after)` the ids between two values in order with a cursor for the next page, `Count(name, value)` how many there are; `DropIndex(name)` and `Indexes()` complete the set. Indexed values are text, numbers, booleans (dates as ISO 8601 text); a missing or `null` field does not enter. Each index keeps only its header in memory: `Open` still takes a few milliseconds. The caller's goroutine extracts the indexed values before the batch, and the leader only checks unique values, sorts the batch's keys and writes them once per batch; readers take no locks (the B+tree publishes a new root atomically after each batch). There is no index WAL: indexes are fsynced with the `.ref` and `Open` replays the pending `.wal` files into them; a damaged index is rebuilt from the data, and `Doctor` rebuilds them all. With 256 writers on macOS: about 20,000 `Insert`/s without indexes, 19,000 with one sorted index, 16,500 with one unique index and 15,000 with three (composite, unique and bitmap); `Find` takes about 5 µs.

**Changes for replication.** `ReadOps(from, limit)` returns the changes with `Op >= from` in `Op` order — `Change{Op, ID, Kind, Version, More, Data}` (`Data` is nil for a delete) — and `next`, the `Op` to ask for next (the same `from` when there is nothing new). It reads them from the data files themselves, no `.wal` is kept: inserts and updates are records in the `.segment` with their `Op`, a delete is the copy in the `.recycle` with the delete's `Op`. It never cuts a command: records of an `InsertMany` or a `Batch` carry `More` but the last, and the page goes on until the command ends even past `limit`; it only returns what readers can already see. A sparse index (`refs/<model>.ops`, one entry per 4,096 `Op`s) finds where to start: a page of 100 from a random `Op` among 200,000 takes ~0.2 ms, and reading all 200,000 ~64 ms. `Retain(op)` is a persistent floor (in the `.state`): `Compact` does not drop or move any record with `Op >= op`, so a replica can resume from there; `Retain(0)` removes it. `Gone()` is the first `Op` still available: `Compact` raises it before touching a file, and `ReadOps` (or `Retain`) below it is `ErrOpGone`. A store written by an earlier version opens as is: its missing `.ops` is rebuilt from the data, and its history is complete unless it was already compacted (then `Gone` starts at its last `Op`).

**Raw-key index (`IndexRaw`).** `CreateIndex(IndexDef{Name, Kind: jstore.IndexRaw, Unique})` (no `Fields`) creates an index whose keys are bytes computed by the caller, which jstore does not interpret (josefina's equality, ordered and unique indexes and its primary key go here). It is born empty and ready (it is never filled from the data). Each entry is a key, an id and an optional value; entries sort by the key bytes and then by id; with `Unique` a key has one owner. An entry fits in `MaxRawSize` (1,300 B: the key, plus one per `0x00` byte of it, plus the value; `ErrTooLarge` above). Writes go in the same command as the documents: `Batch` and `Engine.Batch` take `KindIndexPut` (`Index`, `Key`, `ID`, `Value`: creates the entry or changes its value; in a unique index `ErrDuplicate` if the key belongs to another id) and `KindIndexDel` (`Index`, `Key`, `ID`: removes the entry if it is there; in a unique index it releases the key only if its owner is `ID`), with `Of: n` to use the id the batch gives to the insert in `ops[n-1]`. They are all or nothing with the documents, also after a crash: they travel in the `.wal` (a `JRAW` trailer), and `Open`/`OpenEngine` replay them. `IndexPut` and `IndexDel` (which says whether the entry was there) are the one-op shortcuts. Reads run inside the seqlock, like `Find`, and never see a batch half applied: `ScanRaw(name, RawQuery{Ranges, Reverse, Limit, After})` returns `RawEntry{Key, ID, Value}` of several `[From, To)` ranges or `Prefix`es (sorted and merged, never repeated), forwards or backwards, with a cursor; `RawGet(name, key, limit)` the entries of an exact key, `RawValue(name, key, id)` one value, `RawOwner(name, key)` the owner and `RawCount(name, ranges...)` how many (all of them in O(1)). Its keys cannot be derived from the data, so a damaged `IndexRaw` (a bad header when opening) and every `IndexRaw` after `Doctor`/`DoctorEngine` are left empty and lost: queries and writes answer `ErrIndexLost` until the caller fills it again online with `RawReset(name)` (empties it and accepts writes; queries answer `ErrIndexBuilding`), its `IndexPut`s and `RawReady(name)`. `Compact` shrinks it like the sorted index and `DropIndex` removes it. With 256 writers on macOS, one document per `Batch`: ~18,000 `Batch`/s without raw keys, ~14,700 with one (unique) and ~13,000 with two, the same in a store of an engine.

**Engine: many stores, one `Op`.** `OpenEngine(EngineOptions{Dir, Version, SegmentSize})` opens an `Engine`: several stores (one per model, each in `<Dir>/<model>/` with the same files as ever) that share one write leader, one `Op` counter (the engine's LSN: strictly increasing across stores) and one `.wal` with one fsync per batch, in `<Dir>/wal/` (`engine-<batch>.wal`, records of several stores, each tagged with its store); `<Dir>/engine.state` holds the reserved `Op` block and is the engine's lock. `e.Open(model)` opens or creates a store inside the engine and returns a normal `*Store` (same API: `Insert`, `Batch`, `UpdateIf`, indexes, `Compact`…, all through the engine's leader); `Stores()` lists them and `e.Close()` closes them all (`Store.Close` of an engine store is `ErrEngine`). `e.Batch([]jstore.EngineOp{{Store, Kind, ID, Data, IfOp}, ...})` writes ops of several stores as one command: all or nothing in every store, also after a crash (indexes and `Len` included), never split between `.wal` files, errors as `*OpError{Index, Err}`. `e.ReadMany([]jstore.Key{{Store, ID}, ...})` and `e.Lens()` read several stores at one moment, so they never see a cross-store batch half applied. `e.ReadOps(from, limit)` gives the changes of every store in engine `Op` order (`Change.Store` names the store; a cross-store command is never cut); `Store.ReadOps` keeps giving only its own. `e.Retain(op)` sets the floor in every store and `e.Gone()` is the highest `Gone` of them. `OpenEngine` replays the pending engine `.wal` files into every store they touch (a torn one is dropped in all of them). A store created with `Open` keeps working as before (same format, its own `.wal`); `e.Open` adopts it (one-way: `Open` then answers `ErrEngine`). `DoctorEngine(opts, model)` is `Doctor` for an engine store (plain `Doctor` answers `ErrEngine`). With 256 writers on macOS: ~20,800 `Insert`/s in one store of an engine, ~17,000 spread over 4 stores and ~12,000 over 16, against ~1,900 for 16 stores opened apart (16 fsyncs per round); one `Batch` across 3 stores reaches ~4,300/s with 64 writers against ~1,600/s for the same three records as 3 separate `Batch`es (176 vs 60/s with one writer).

**Snapshots and transactions.** `e.Snapshot()` (or `s.Snapshot()` for one store) returns a `*Snap` fixed at the last published `Op`: `Read`, `ReadMany`, `ReadFrom`, `Len`, `Find`, `Range`, `Count`, `ScanRaw`, `RawGet`, `RawValue`, `RawOwner` and `RawCount` (each taking the store) answer exactly what was there at that `Op`, while writers, `Compact`, `CreateIndex` and `DropIndex` go on. Nothing changes on disk: while snapshots are open, the leader keeps in memory the old `Ref` of each id it overwrites (only ids the newest snapshot can see), the sorted and raw indexes keep the copy-on-write tree version the snapshot acquired, a bitmap is read live and corrected with the ids changed since, and `Compact` keeps the files it drops open (unlinked) until those snapshots close. An index created after the snapshot answers `ErrIndexNotFound`; a sorted or raw index dropped after it is still answered from the kept version (a bitmap: `ErrIndexNotFound`). `Close` (idempotent) frees it all; a snapshot nobody closes is closed by the Go garbage collector, and past `EngineOptions.SnapUndo` kept `Ref`s (2^21 by default, ~50 B each) the oldest snapshots expire (`ErrSnapExpired`). Without open snapshots writes pay nothing measurable; with one long snapshot open, 256 writers on macOS did ~23,300 `Insert`/s against ~25,200 without it. `e.Begin()` returns a `*Txn` that reads from a snapshot and buffers `Insert` (the id is taken at once), `Update`, `Delete`, `IndexPut`, `IndexDel` and `Batch`; its `Read`, `ReadMany` and raw-index reads see its own writes over the snapshot (field-index `Find`/`Range`/`Count` see only the snapshot). `Mark()`/`RollbackTo(mark)` undo part of the buffer. `Commit()` sends one command to the leader, which checks under its write turn that every updated or deleted id is unchanged since the snapshot (first committer wins, the others get `ErrConflict`) and then writes it like an `e.Batch`: one `.wal`, one fsync, all or nothing after a crash, `*OpError` with the buffer position. The isolation is snapshot isolation (write skew is possible); `e.BeginWith(jstore.TxnOptions{CheckReads: true})` also validates the ids read with `Read`/`ReadMany` (range and index reads are not validated). 64 writers doing transfer transactions (2 reads + 2 writes) reach ~3,700/s over 1,000 accounts (15% conflicts, retried) and ~1,500/s over 64 (70%).

**Deferred writes.** `s.Deferred()` returns a `DeferredWriter` with `Insert`, `InsertMany`, `Update`, `UpdateIf`, `Delete`, `DeleteIf` and `Batch`; an engine has `e.BatchDeferred(ops)` and a transaction `tx.CommitDeferred()`. They are the same commands (same checks, all or nothing) that return without waiting for the fsync: the command is published (reads, `ReadOps` and snapshots see it) and its `Op` stays pending. Deferred batches are appended as frames to one open `.wal`, so one fsync makes many of them durable. `WaitDurable()` (on a store or the engine) waits until everything published so far is durable, and callers waiting at the same time share one fsync; `WaitOp(op)` waits for one `Op`; `DurableOp()` returns the last durable `Op` (a replica should not ship past it, because `ReadOps` and snapshots do return what is published but not yet durable). A wait does its fsync outside the write turn: the leader keeps appending frames to the same `.wal` meanwhile, and a wait never closes it. `BatchOps`, `BatchDeferredOps` (store writer and engine), `CommitOps` and `CommitDeferredOps` also return `Ops{First, Last}`, the `Op`s the command took (one per op, in order), so a caller can wait for its own command with `WaitOp(ops.Last)` or label each change without reading it back. A normal write first makes every earlier deferred write durable; so do every 1,024 deferred batches, the periodic settle and `Close`. If the process dies nothing is lost. If the machine loses power, the deferred batches whose `.wal` was not fsynced may be lost, but what remains is always a prefix in `Op` order and no batch is left half applied, across the stores of an engine and in raw-key indexes too: `Open` replays the `.wal` files up to the first broken batch and cuts whatever data a lost batch had already written (the `.state` keeps where deferred writes started). On macOS with 256 B records: 1 writer ~226 `Insert`/s normal vs ~60,000 deferred, 16 writers ~1,860 vs ~190,000, 256 writers ~27,000 vs ~335,000 (2026-12-20).

**Maintenance.** `Compact(prune)` keeps only the last version of each id while the store is in use (only below the `Retain` floor, if there is one); with `prune = true` deleted records are also dropped from the `.recycle` and their ids become holes. It also rewrites a sorted index that grew past twice the pages it uses (random keys grow the copy-on-write file until freed pages are reused). `Doctor(opts)` rebuilds `.ref`, `.state` (keeping `Retain` and `Gone`), `.ops` and the indexes from the data files with the store closed (`Open` returns `ErrCorrupt` when they are unusable).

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
more, _ := s.InsertMany([]any{et.Json{"name": "Beto", "city": "Pasto"}, et.Json{"name": "Carla", "city": "Tunja"}}) // consecutive ids

cur, _ := s.Read(more[0])
news, err := s.Batch([]jstore.BatchOp{ // all or nothing
	{Kind: jstore.KindUpdate, ID: more[0], Data: et.Json{"name": "Beto", "city": "Cali"}, IfOp: cur.Op},
	{Kind: jstore.KindDelete, ID: more[1]},
	{Kind: jstore.KindInsert, Data: et.Json{"name": "Dora", "city": "Pasto"}},
})
if errors.Is(err, jstore.ErrConflict) {
	// someone changed Beto since cur: read again and retry
}
_ = news

r, _ := s.Read(id)
person, _ := et.ToJson(string(r.Data))
fmt.Println(person.Str("name")) // Ana Pérez

ids, _ := s.Find("name", "Ana Pérez", 10) // [id]
n, _ := s.Count("city", "Cali")           // 1
_, _ = ids, n

recs, _ := s.ReadMany([]jstore.ID{more[1], id, 999}) // in this order; 999 → Status Deleted, Data nil
_ = recs
rows, next, _ := s.ReadFrom(0, 20) // the first 20 active records; next = 0 when there are no more
_, _ = rows, next
_ = s.Delete(id)

changes, nextOp, _ := s.ReadOps(0, 100) // replicate: apply changes in order, then ask from nextOp
_ = changes
_ = s.Retain(nextOp) // Compact keeps everything from nextOp on
_ = s.Compact(false)

e, _ := jstore.OpenEngine(jstore.EngineOptions{Dir: "./engine"})
defer e.Close()
accounts, _ := e.Open("accounts")
moves, _ := e.Open("moves")
a, _ := accounts.Insert(et.Json{"balance": 100})
b, _ := accounts.Insert(et.Json{"balance": 20})
cur2, _ := e.ReadMany([]jstore.Key{{Store: accounts, ID: a}, {Store: accounts, ID: b}})
_, err = e.Batch([]jstore.EngineOp{ // all or nothing across stores, one fsync
	{Store: accounts, Kind: jstore.KindUpdate, ID: a, Data: et.Json{"balance": 70}, IfOp: cur2[0].Op},
	{Store: accounts, Kind: jstore.KindUpdate, ID: b, Data: et.Json{"balance": 50}, IfOp: cur2[1].Op},
	{Store: moves, Kind: jstore.KindInsert, Data: et.Json{"from": a, "to": b, "amount": 30}},
})

snap, _ := e.Snapshot() // reads fixed at snap.Op()
old, _ := snap.Read(accounts, a)
snap.Close()
_ = old

tx, _ := e.Begin() // snapshot isolation
cur3, _ := tx.ReadMany([]jstore.Key{{Store: accounts, ID: a}, {Store: accounts, ID: b}})
_ = cur3
_ = tx.Update(accounts, a, et.Json{"balance": 60})
_ = tx.Update(accounts, b, et.Json{"balance": 60})
if _, err := tx.Commit(); errors.Is(err, jstore.ErrConflict) {
	// another transaction changed a or b first: begin again
}
```

`go run ./cmd/jstore` runs the whole API in a temporary directory (`-dir ./data` keeps it). `go run ./cmd/jstore -assets` copies the table `js_assets.assets` of the local `josephine` database (connection from `DB_*` in `.env`) into the store `js_asset` (kept in `./data/js_asset`, or under `-dir`) with 256 concurrent writers and prints the write time, Insert/s, MB/s and the Insert latency (p50, p99, max); `-db`, `-schema`, `-table`, `-model`, `-workers`, `-page` (disk blocks per query) change it, and `-many N` makes each writer store N rows per `InsertMany` call. The table is read into memory first (`-preload`, on by default) so only the writes are timed; `-target postgres` writes the same rows to PostgreSQL instead (table `public.js_asset` of the database `jstore_bench`, recreated each run, one autocommit `INSERT` per row over `-pgconns` connections) to compare. `-export rows.jsonl.gz` writes the table to a file (one JSON row per line) and `-source rows.jsonl.gz` loads from it, for a machine without the source database (`test/linuxvm/assets.sh` runs the comparison in the Linux VM on IA). The file formats and rules are in `jstore/doc.go`.

### Frontend behind the gateway (`frontend`)

`frontend` serves a built SPA (a `go:embed all:dist`, Module Federation chunks start with `_`) under its base path and
registers itself in the et apigateway (`ettp/v2`) over NATS: `router.PushStatic(Path, HOST:PORT+Path, "proxy",
"index.html")` when it starts (published again when the gateway restarts) and `RemoveApiGateway` when it closes (unless
`GATEWAY_KEEP=true`). Locally the default (`false`) removes the route; in Kubernetes the mold `frontend/deploy/k8s.yaml`
sets `GATEWAY_KEEP=true`: in a rolling update or with several replicas behind one Service, a pod that shuts down must
not remove the route of the others (the gateway asks for it again on its reset; a retired app is removed by hand). No ingress per app: the gateway is the only entry and the
browser sees one origin.

```go
//go:embed all:dist
var dist embed.FS

app, _ := fs.Sub(dist, "dist")
srv, err := frontend.New(frontend.Config{
    Name: "shop-web", Path: "/app/shop", Port: 3700, Dist: app, // Vite: base "/app/shop/"
    Proxy: &frontend.Proxy{ // optional BFF: the browser never sees the service key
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
    logs.Fatal(err) // a missing or invalid setting stops it: no upstream, key (API_KEY), origins, captcha secret…
}
srv.Start() // blocks until SIGINT/SIGTERM; then readyz 503, routes out of the gateway, HTTP shutdown
```

- **Files**: hashed assets `Cache-Control: public, max-age=31536000, immutable`; `index.html`, `mf-manifest.json`,
  `remoteEntry.js` (and the rest) `no-cache` with a sha256 ETag; gzip when it pays; a route without extension gets the
  page, a missing file a 404 (never the page as a script); dot files are never served; `/healthz`, `/readyz`.
- **Headers**: CSP `'self'` (+ `CSP_EXTRA` or `Security.CSPExtra`, or a whole `CSP`), `frame-ancestors 'self'`, HSTS only
  behind https, `nosniff`, `Referrer-Policy`, `Permissions-Policy`; never a CORS header.
- **Proxy**: list of method + route (`{param}` segments validated), query forwarded, only allowed headers with valid
  values, `MaxBytesReader`, server and client timeouts, generic errors (5xx of the upstream → 502), the key only from the
  environment, never logged; limits per IP (`X-Forwarded-For` counted from the right, `TRUSTED_PROXY_HOPS`) per second and
  per group; reCAPTCHA verified on the server. `Handle(method, path, h)` mounts more routes of the process (phase 2).
- **Config**: flag > variable > code > default: `-port`/`PORT` (3700), `-host`/`HOST`, `-path_url`/`PATH_URL`,
  `-gateway`/`GATEWAY`; `EnvPrefix: "WEB"` reads `WEB_PORT`… (a folder whose `.env` belongs to another service).
- **Deploy**: `frontend/deploy/` has the Dockerfile (npm ci → Go + govulncheck → scratch, non-root), its dockerignore
  and a Kubernetes manifest (Deployment + ClusterIP Service, `secretKeyRef`, no Ingress, `GATEWAY_KEEP=true`).
  `--build-arg GOVULNCHECK=off` skips govulncheck (offline, or a finding with no fix yet).

#### Session mode

With `AUTH_MODE=session` the server keeps the token of the platform and the browser only gets a signed cookie (`HttpOnly`, `Secure`, `SameSite=Strict`). Your project implements `frontend.Authenticator`; the session is stored encrypted in Redis (`CacheStore`, the default) or in memory (`MemoryStore`, one replica). It needs `SESSION_SECRET`.

```go
frontend.Config{
    Name: "shop-web", Path: "/app/shop", Dist: app,
    Mode: frontend.ModeSession, // AUTH_MODE; without it, "token": the server knows nothing about sessions
    Session: &frontend.Session{
        Authenticator: platform,                                // yours: Signin, Access, Refresh, Signout → Grant
        Origins:       []string{"https://shop.example.com"},    // ORIGINS
        Proxy: &frontend.Proxy{Upstream: "http://gateway:4040", Routes: []frontend.Route{{Method: "GET", Path: "/orders/{id}"}}},
        Events: &frontend.Events{Patterns: []string{"orders.{user_id}.*"}}, // optional: NATS over SSE
    },
}
```

It mounts `GET auth/session` and `POST auth/signin`, `auth/access` and `auth/signout` under the base path. Every write needs the `X-CSRF-Token` header of the session and an `Origin` of the list. With `Events`, `GET auth/events?subject=…` streams the NATS subjects the session may hear, without giving the browser any credential. Flow, limits and configuration in [`frontend/README.md`](frontend/README.md).

### Reports (`report`)

A report is a JSON definition: params, sources and a Handlebars template. It exports to pdf, xlsx, docx, json, csv or html.

```go
definition, err := report.Definition(et.Json{
    "params":   []any{et.Json{"name": "title", "type": "text", "default": "Sales"}},
    "sources":  []any{et.Json{"name": "rows", "kind": "json", "data": []any{et.Json{"city": "Cali", "total": 120}}}},
    "template": et.Json{"html": `<h1>{{params.title}}</h1>{{#each rows}}<p>{{city}}: {{currency total}}</p>{{/each}}`},
})
file, _, engine, err := report.ExportFile(definition, et.Json{"code": "REP-1", "name": "Sales"}, report.Runner{UserId: userId}, et.Json{}, report.ExportPdf)
```

The pdf comes from Gotenberg (`GOTENBERG_URL`); if it does not answer, a simple one is made in Go (`REPORT_PDF_FALLBACK=false` turns that off). A rest source only calls the hosts of `REPORT_REST_HOSTS` and `Runner.Hosts`. Any other kind of source, such as your database, is added with `report.RegisterSource`, and `report.Send` mails the file through a function you give.

### Workflows with `jwf`

`jwf.New` calls `cache.Load()` and `event.Load()`. The first step is the trigger; the next ones chain in order. Persist flows through `OnChange`.

```go
wf, _ := jwf.New("")
wf.NewFlow("signup", "Sign up", "1.0.0", ownerId, userId).
    Step("signup", "create user", func(i *jwf.Instance, ctx et.Json) (et.Json, error) { return ctx, nil }).
    Step("signup", "send welcome", sendWelcome)

result, err := wf.Run("signup", "signup", "", "", et.Json{"email": "ana@x.com"}, et.Json{}, true, userId)
```

`OnLog` receives each `console` line of the JavaScript steps: `{level, message, at, step_id, instance_id}`.

```go
instance, _ := wf.GetInstance("signup", "signup", "", "", et.Json{}, userId)
instance.OnLog(func(line et.Json) { logs.Info(line.ToString()) })
result, err := wf.RunInstance(instance, et.Json{"email": "ana@x.com"}, et.Json{}, true, userId)
```

### Stored flows with `jflow`

`jflow` stores flows, steps, scripts and runs in four `jsql` models and runs them with `jwf`. The project implements `jflow.Host`: who makes a request (`ScopeOf`), the next code of a series (`Code`) and what its scripts can use (`Bindings`).

```go
store, err := jflow.Define(db, "flows", host) // host: jflow.Host (ScopeOf, Code, Bindings)
if err != nil {
    logs.Fatal(err)
}
store.SeedSteps(steps)      // creates the missing steps of your catalog and updates the older ones
store.Mount(api)            // /flows, /steps and /hooks, all with session
store.StartTriggers()       // cron, scheduled, event and webhook triggers
defer store.StopTriggers()

scope := jflow.Scope{TenantId: tenantId, UserId: userId}
result, err := store.RunFlowByTag(scope, "signup", et.Json{"email": "ana@x.com"})
```

`RunFlow` and `RunFlowByTag` run only active flows; `TestFlow` also runs a draft. A script calls another flow with `flows.run(key, ctx)`, up to `FLOW_CALL_DEPTH` flows in a chain. `SetHooks` adds the project's own rules to saving a flow; `Hooks.Query` prepares a query of flows (the project's own filters) and `Hooks.Detail` completes a flow returned by itself. `Define` also takes the project's own columns of `flows` (`jflow.Define(db, schema, host, columns...)`); `jsql` does not add columns to a table that already exists. The triggers need NATS (`event.Load()`) and their state belongs to each replica.

### Crontab

```go
crontab.Load("billing", store) // store implements crontab.Store
job, err := crontab.CronJob("billing", ownerId, "0 2 * * *", 0, et.Json{},
    func(params et.Json) error { return runBilling() }) // id = tag; registering it again replaces it
crontab.ScheduleJob("billing:once", ownerId, time.Now().Add(time.Hour), et.Json{}, fn)
crontab.RemoveJob("billing")

// An instance of its own (several per process); replicas (processes) with the same tag elect the oldest as leader,
// which schedules every job; another one takes over if it stops. The Store reloads the jobs on start.
c, _ := crontab.New("reports", store)
defer c.Close()
c.CronJob("daily", ownerId, "0 6 * * *", 0, nil, fn, // fn's error or panic → last_run "failed"
    crontab.WithRetries(3, time.Minute))             // retried up to 3 times; registering it again keeps its state
c.StopJob("daily")                                    // → paused; StartJob → scheduled
job, _ := c.GetJob("daily")                           // job.Str("status"), job.Json("last_run")

// One handler for every job of the instance, subscribed before it can lead: the jobs reloaded from the Store (and a
// late schedule's catch-up fire) are served without registering them again. fn nil uses it; neither → error.
c, _ = crontab.New("engine:"+tenantId, store, crontab.WithHandler(func(params et.Json) error { return run(params) }))
c.ScheduleJob("once", ownerId, at, et.Json{"job": "once"}, nil) // a past at is accepted only if that same job exists
```

### JavaScript scripts and AI

```go
bindings := jwf.Bindings(jsql.Wrapper(db)) // console, fetch, cache… plus db, jsql
bindings["NEW"] = record                    // an et.Json: NEW.name = "x" changes record
result, globals, err := jwf.Run(`NEW.code = NEW.Str("name").toUpperCase(); NEW`, bindings, "NEW")

rag, _ := ia.Load(db, "public", ia.Config{}) // OPENAI_API_KEY
rag.IngestFile(ctx, tenantId, projectId, "manual.pdf", data, userId)
answer, _ := rag.Ask(ctx, tenantId, projectId, conversationId, userId, "How do I reset the router?")

// Index only (no API key): any OpenAI-compatible /embeddings endpoint
index, _ := ia.LoadIndex(db, "public", ia.Config{})
embed := ia.HttpEmbedder("http://localhost:11434/v1", "", "nomic-embed-text")
index.IngestText(ctx, ia.Document{TenantId: tenantId, ProjectId: projectId, Id: "faq-1", Name: "FAQ", Text: text}, embed)
hits, _ := index.Search(ctx, tenantId, projectId, "reset the router", 5, 0.3, embed)
```

## Environment variables

| Package       | Variables                                                                                                                                                                                                                                                                                                                                                               |
| ------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `jsql`        | `DB_DRIVER` (`postgres`), `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `DB_RECORD_LIMIT` (1000), `DB_IS_DEBUG`, `DB_APP_NAME`; postgres `DB_SSLMODE`; oracle `DB_SSL`, `DB_SSL_VERIFY`; every connection `DB_POOL_MAX_OPEN`, `DB_POOL_MAX_IDLE`, `DB_POOL_LIFETIME`, `DB_POOL_IDLE_TIME`; search `DB_SEARCH_LANG` (`spanish`), `DB_SEARCH_INDEXES` (`on`); `DB_DEBUG_VALUES` (`true`); mysql `DB_MULTI_STATEMENTS` (`true`). `DATETIME` columns keep no zone: dates are written, compared and read in `TIMEZONE`, so every service on the same database needs the same one. |
| `cache`       | `REDIS_HOST` (without it, in memory), `REDIS_PASSWORD`, `REDIS_DB`, `REDIS_MAX_RETRIES` (1000)                                                                                                                                                                                                                                                                                                                              |
| `event`       | `NATS_HOST` (required by `Load`), `NATS_USER`, `NATS_PASSWORD`                                                                                                                                                                                                                                                                                                                               |
| `graph`       | `NEO4J_HOST`, `NEO4J_USER`, `NEO4J_PASSWORD`                                                                                                                                                                                                                                                                                                                            |
| `claim`       | `SECRET` (required: the process stops without it)                                                                                                                                                                                                                                                                                                                                             |
| `jia`, `ia`   | `OPENAI_API_KEY` (not needed by `ia.LoadIndex`); `ia` also `IA_EMBEDDING_MODEL`, `IA_CHAT_MODEL`, `IA_CHUNK_SIZE`, `IA_CHUNK_OVERLAP`, `IA_TOP_K`                                                                                                                                                                                                                       |
| `dt`          | `PRODUCTION` (`true`, the default, writes and reads the cache; `false` does neither), `CACHE_DURATION` (`5m`)                                                                                                                                                                                                                                                                                                                                   |
| `jwf`, `jsql` | `MAX_AUDIT_LOG` (1000)                                                                                                                                                                                                                                                                                                                                                  |
| `validator`   | `LANG`                                                                                                                                                                                                                                                                                                                                                                  |
| `middleware`  | `TELEMETRY_FORMAT` (`text` on a terminal, `json` elsewhere, `off`), `TELEMETRY_LOG` (`all`, `errors`), `LATENCY_LIMIT` (1000 ms, `WARN` above it), `REQUESTS_LIMIT` (400 per second per method and path)                                                                                                                                                                |
| `router` | `TENANT_ID` (set = the dedicated instance of that tenant), `RPC_HOST`, `MCP_ORIGINS` |
| `crontab` | `CRONTAB_HEARTBEAT` (1s), `CRONTAB_RUN_TIMEOUT` (1h), `CRONTAB_CATCH_UP` (1h) |
| `jflow` | `FLOW_CALL_DEPTH` (5) |
| `report` | `REPORT_REST_HOSTS` (`localhost,127.0.0.1`), `GOTENBERG_URL` (`http://localhost:3000`), `REPORT_PDF_FALLBACK` (`true`: the simple PDF when Gotenberg does not answer) |
| `crypto` | `SECRET` (`FromEnv` with no names) |
| `jwt`, `reg` | `JWT_EPHEMERAL_DURATION` (15 minutes); `SID_NODE` (0..1023; unset = random) |
| `frontend` | `PORT` (3700), `HOST` (`http://localhost`), `PATH_URL`, `GATEWAY` (`true`), `GATEWAY_KEEP` (`false`), `SHUTDOWN_DELAY`, `CSP`, `CSP_EXTRA`, `HSTS_MAX_AGE` (a year); with a proxy `API_URL`, `API_KEY`, `ORIGINS`, `API_LIMIT_RATE_PER_SECOND`, `TRUSTED_PROXY_HOPS`, `RECAPTCHA_SECRET`; `AUTH_MODE` (`token` or `session`) and, in session mode, `SESSION_SECRET` (required, 32 bytes or more), `SESSION_SECRET_PREVIOUS`, `SESSION_COOKIE`, `SESSION_INSECURE`, `SESSION_IDLE` (30m), `SESSION_MAX` (12h), `SESSION_PENDING` (2m), `SESSION_REFRESH` (5m), `SIGNIN_LIMIT_REQUESTS` (10), `SIGNIN_LIMIT_WINDOW` (15m), `EVENTS`, `EVENTS_TOPICS`, `EVENTS_MAX_STREAMS` (5), `EVENTS_MAX_TOTAL` (10000), `EVENTS_MAX_SUBJECTS` (64), `EVENTS_HEARTBEAT` (20s), plus `REDIS_*` and, for the events, `NATS_*`. `EnvPrefix` goes before all but `API_KEY`, `RECAPTCHA_SECRET`, `REDIS_*` and `NATS_*` |
| `cmd/apigateway` | `GATEWAY_PORT` (4040), `GATEWAY_RPC_PORT` (4400), `GATEWAY_PARENT` (`/api`) |

## CLI binaries

```bash
go run ./cmd/create      # scaffolding: project, microservice, model, rpc
go run ./cmd/apigateway  # API gateway (ettp/v2): NATS_HOST required, REDIS_HOST optional; -port/GATEWAY_PORT 4040
go run ./cmd/server      # TCP node (port 1377); ./cmd/client connects to it
go run ./cmd/ia          # RAG HTTP API (PORT, default 3300)
go run ./cmd/jstore      # jstore example with et.Json: Insert, InsertMany, Update, Delete, Batch, UpdateIf, Exists, Len, Empty, Read, ReadMany, ReadFrom, indexes, ReadOps, Retain, Compact, Doctor, Engine
```

Also `cmd/et`, `cmd/daemon`, `cmd/jsql`, `cmd/install`, `cmd/watcher`, `cmd/resilience`, `cmd/wsp` and `cmd/jwf`.

## Development

```bash
gofmt -w .
go build ./... && go vet ./...
go test -race ./et/ ./jsql/ ./jwf/   # core, jsql helpers and scripts (no services)
cd jsql/drivers/test && go test -v   # jsql against every available driver
go test -p 1 -race ./jstore         # the jstore store, offline (JSTORE_BENCH=1 also measures Insert/s, with and without indexes, InsertMany/ReadMany, Batch/UpdateIf, ReadMany under concurrent batches, ReadOps, the Engine, raw keys, snapshots, Txn and deferred writes)
./version.sh --minor                 # bump the git tag, update the READMEs and push
```

The jsql suite skips any engine it cannot reach, so check the `SKIP` lines. `cache`, `aws` and `brevo` tests need live services. Each package with a spec (`et/spec.md`, `jsql/spec.md`, `tcp/spec.md`, `websocket/spec.md`) is updated in the same change as its code.

## Documentation

More guides (in Spanish) in [`doc/`](doc/):

- [`LIBRARY_CONTEXT.md`](doc/LIBRARY_CONTEXT.md) — context for AI assistants in projects that use `et` (`go run ./cmd/install` copies it into the project).
- [`ARCHITECTURE_SUMMARY.md`](doc/ARCHITECTURE_SUMMARY.md) — layers, internal dependencies, patterns and known issues.
- [`COMPONENT_CATALOG.md`](doc/COMPONENT_CATALOG.md) — full public API, generated from `go doc`.
- [`AI_USAGE_GUIDE.md`](doc/AI_USAGE_GUIDE.md) — rules and pitfalls for AI assistants.
- [`NEW_PROJECT_GUIDE.md`](doc/NEW_PROJECT_GUIDE.md) — templates for starting a new project on `et`.
- [`CHANGELOG.md`](doc/CHANGELOG.md) — history of fixes: what changed, when and how it was tested.

## License

MIT. See [`LICENSE`](LICENSE).
