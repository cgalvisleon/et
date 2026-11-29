# ET: Go Services and Tools Library

> [Versión en español](doc/README.es.md)

## Installation

Requires Go 1.25. Add the module and import only the packages you use:

```bash
go get github.com/cgalvisleon/et@latest
go get github.com/cgalvisleon/et@v1.0.53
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

## Packages

Each table lists the main public API of every package. `go doc github.com/cgalvisleon/et/<package>` shows the full list.

### Core data

| Package     | Public API                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | Example                                            |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| `et`        | `Json` (`Str`, `Int`, `Bool`, `Num`, `Time`, `Json`, `ArrayStr`, `ArrayJson`, `ValStr`, `ValInt`, `Set`, `Put`, `Clear`, `Get`, `Update`, `Clone`, `DeepClone`, `ToString`, `ToObject`), `ToJS`/`FromJS`/`JsonOf`/`GoArg` (a `Json` in goja scripts: an object over the same map, keys as properties and its methods by their Go names), `Item`, `Items`, `List`, conditions (`Eq`, `More`, `In`, `Between`, `ToCondition`, `AddCondition`, `EvaluateObject`, `EvaluateValue`, `Fld` (a field reference, `{field: "name"}` in JSON)), `From(items).Where(...).All()`            | `data.ValStr("Cali", "user", "city")`              |
| `jsql`      | `Load`, `LoadTo`, `ConnectTo`, `CreateDB`, `DropDB`, `TestConnection`; `DB.Define`, `DefineModel`, `Query` (JSQL, queries and commands in JSON: queries, commands, `define`, and `drop`/`truncate`/`create`/`alter` of models, schemas, databases and users), `Sql`; `Model.Insert`, `Update`, `Upsert`, `Delete`, `Bulk`, `Select`, `Where`, `WhereByJson`; `Query.All`, `One`, `Limit`, `Count`; `NewTx`, `DefineSeries` (`GenSerie`, `GenSerieTx`, `GenValue`, `GenValueTx`); `Bind(source, vars)` (`{{name}}` variables); `Wrapper`, `BindWrapper`, `ToJsMapWrapper` (goja) | `users.Where(jsql.Eq("id", id)).One()`             |
| `stores`    | `DefineInstance` (`Set`, `Get`, `Delete`, `Query`), `DefineAuthorization` (`SetAuthor`, `Author`, `RemoveAuthor`), `DefineConfig` (`SetConfig`, `Get`), `DefineFormState`                                                                                                                                                                                                                                                                                                                                                                                                       | `ok, _ := auth.Author(profileId, "GET", "/users")` |
| `mem`       | `Set`, `Get`, `GetStr`, `GetInt`, `GetJson`, `Delete`, `Exists`, `Keys`, `Clear`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | `mem.Set("k", "v", time.Minute)`                   |
| `ephemeral` | `NewInstance(expiration)`, `Set`, `Get`, `Del`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | `e := ephemeral.NewInstance(time.Minute)`          |
| `dt`        | `Up(key, data)`, `Get(key).Json()`, `GetObject`, `Drop`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | `dt.Up("cfg", et.Json{"a": 1})`                    |
| `race`      | `NewValue(v)`, `Get`, `Set`, `Int`, `Increase`, `Map`, `Range`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | `c := race.NewValue(0); c.Increase(1)`             |

### HTTP and RPC

| Package      | Public API                                                                                                                                                                                                | Example                                                                                 |
| ------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| `router`     | `NewApi(name, path, host, port, rpc, version)`, `Api.Public`, `Protected`, `Session`, `Item`, `Items`, `List`, `UseAuthentication`, `UseAuthorization`, `UseLimitRate`                                    | `api.Protected("users", router.GET, "/users/{id}", "Get user", api.Item(200, getUser))` |
| `server`     | `New(name, port)` → `Ettp` (`Mount`, `HandleFunc`, `Use`, `Start`, `Close`); `NewApi`                                                                                                                     | `srv := server.New("api", 3000); srv.Start()`                                           |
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
| `cache`      | `Load`, `Set`, `Get`, `GetStr`, `GetInt`, `GetJson`, `GetObject`, `SetObject`, `Delete`, `DeleteByPrefix`, `Incr`, `Exists`, `Expire`, `LPush`, `LRange`, `ObjectSet`/`ObjectGet`, `CollectionPut`/`CollectionFind`                                                                                                            | `v, ok, err := cache.Get("key", "")`                                       |
| `event`      | `Load`, `Publish`, `Subscribe`, `Queue`, `Stack`, `Source`, `On`, `Unsubscribe`, `SubscribeWith`, `QueueWith`, `StackWith` (by key: several listeners per channel), `UnsubscribeKey`, `HasKey`, `Close`                                                                                                                        | `event.Publish("user:created", data)`                                      |
| `graph`      | `Load()` → `Conn` (`HealthCheck`, `Close`)                                                                                                                                                                                                                                                                                     | `conn, _ := graph.Load()`                                                  |
| `queue`      | `New[T](size, maxEvents, period, handler)`, `Push`, `Len`, `Close`                                                                                                                                                                                                                                                             | `q.Push(item)`                                                             |
| `crontab`    | `New(tag, store, opts...)` (instance; `WithHandler`) or `Load` (global), `CronJob`, `ScheduleJob`, `StopJob`, `StartJob`, `RemoveJob`, `GetJob`, `Http*`; states `pending`→`scheduled`⇄`running`→`finished`/`failed`, `paused`, `missed`, `canceled`; `LastRun`, `WithRetries`, `WithTimeout`; replicas with the same tag elect a leader and fail over | `crontab.CronJob(tag, owner, "0 * * * *", 0, nil, fn)`                     |
| `resilience` | `New()`, `LoadInstance(Params)`, `Instance.Run`, `IsDone`, `IsFailed`, `Stop`                                                                                                                                                                                                                                                  | `inst, _ := r.LoadInstance(resilience.Params{Fn: send, TotalAttempts: 3})` |
| `store`      | `Open(dir)` → `Engine` (`Store`, `DropStore`, `Stores`, `Checkpoint`, `Vacuum`, `NewBatch`, `Snapshot`, `SnapshotFor`, `WaitDurable`, `Verify`, `Repair`, `Stats`, `OnStats`, `Pressure`, `DirUsage`, `StoreIn`, `DropStoreIn`, `Backup`, `BackupTo`, `PendingArchive`, `SetArchived`, `SwitchWAL`, `WalSince`, `ApplyWal`, `ReplayLSN`, `Promote`, `CreateSlot`, `CreateLogicalSlot`, `DropSlot`, `Slots`, `AdvanceSlot`, `AdvanceLogicalSlot`, `Changes`, `ChangesWith`, `ChangesFrom`, `ChangeHead`, `Close`; `OpenWith(dir, Options)`, `OpenAt(dir, lsn)`, `OpenAtTime(dir, t)`, `OpenReplica(dir)`, `OpenReplicaWith(dir, Options)`) → `Store` (`Name`, `Put`, `Remove`, `Insert`, `Update`, `Delete`, `Read`, `GetVersion`, `Exists`, `Count`, `Empty`, `Deferred`, `DirUsage`, `Keys`, `KeysAfter`, `KeysPrefix`, `ForEach`, `ForEachPrefix`, `ForEachRange`, `ForEachBorrowed`, their `…In(batch, …)` forms, `ReadAt`/`GetVersionAt`/`ExistsAt`/`ForEachAt`/`CountAt(snapshot, …)`); `Batch` (`Commit`, `CommitDeferred`, `Rollback`, `SetOrigin`, `CommitLSN`); PostgreSQL-style engine with MVCC (F-23) | `s, _ := e.Store("users"); s.Put("id", data)` |
| `jstore`     | `Open(Options)` → `Store` (`Put`, `Set`, `Remove`, `Restore`, `Get(id, n, status)`, `Read(offset, rows, stop)` with `offset` = position among active records, `Compact(backup)`, `Recover`, `Close`); binary data by dense id with the index on disk (paged `refs`), append-only segments that are also the WAL, blind writes grouped by page, several write nodes on one machine (F-64) | `id, _ := s.Put(et.Json{...})` |

### Security

| Package   | Public API                                                                                                                                         | Example                             |
| --------- | -------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------- |
| `jwt`     | `NewToken`, `NewAuthentication`, `NewAuthorization`, `NewAppToken`, `NewEphemeralToken`, `Validate`, `RenewToken`, `DeleteToken`                   | `claim, err := jwt.Validate(token)` |
| `claim`   | `NewToken`, `NewAuthenticationToken`, `ParseToken`, `Claim.ToJson`                                                                                 | `c, _ := claim.ParseToken(token)`   |
| `senders` | Send providers moved from core-studio: `New(provider, params)` → `Sender` (`SendSMS`, `SendEmail`, `SendWhatsApp`) for `infobip`, `labsmobile` (SMS), `meta` (WhatsApp Cloud over `jwsp`, plus its webhook reader), `resend` (email) and `mock` (records in the tenant cache, sends nothing); `TemplateManager` for WhatsApp templates | `s, _ := senders.New("infobip", params); s.SendSMS(senders.SMS{To: to, Text: text})` |
| `service` | `LoadSend(tenantId, name, email)` → `Send` (`SendOTPEmail`, `SendOTPSMS`, `VerifyOTP`, `SendEmail`, `SendSMS`, `SendWhatsapp`); `LoadLocalStorage` | `ok, _ := send.VerifyOTP(key, otp)` |
| `utility` | `Hash`/`Match` (bcrypt), `EncryptAES`/`DecryptAES`, `HashSHA256`, `GetOTP`, `ValidEmail`, `ValidPhone`, `ToBase64`                                 | `h, _ := utility.Hash(password)`    |

### Scripting, workflows and AI

| Package | Public API                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | Example                                                        |
| ------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------- |
| `jwf`   | `New(id)` → `WorkFlow` (`NewFlow`, `Run`, `GetInstance`, `RunInstance`, `StopInstance`, `OnChange`); `Flow.Step`, `Error`, `AddStep`; `LoadFlow`, `Run` (code, bindings, reads → last value and the globals read back), `RunCode`, `RunScripts`, `Bindings` (the standard bindings: console, fetch, cache, event, jrpc…), `Binder`, `GoValue` (a Go value for scripts); `Instance.OnLog` / `Step.OnLog` (console); script `ctx`/`params` (`set`, `put`, `view`, `omit`, `get`…) and status bindings (`statusActive`, `statusList()`…); `evaluateObject`/`evaluateValue` and field references (`field`, `sum`, `year`…) | `wf.Run("signup", "signup", "", "", ctx, nil, true, userId)`   |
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
| `envar`            | `GetStr`, `GetInt`, `GetInt64`, `GetBool`, `GetFloat`, `GetDuration`, `Set*`, `Arg*`, `Validate`                                                                                                                       | `port := envar.GetInt("PORT", 3000)`                                 |
| `logs`             | `Info`, `Infof`, `Debug`, `Warn`, `Alert`, `Alertf`, `Error`, `Errorf`, `Fatal`, `Panic`                                                                                                                               | `logs.Errorf("failed: %v", err)`                                     |
| `stdrout`, `color` | `Printl`, `Traces`, `SetStdout`; `Red`, `Green`, `Yellow`, `Blue`…                                                                                                                                                     | `fmt.Println(color.Green("ok"))`                                     |
| `validator`        | `New()`, `Field`, `Required`, `NotEmpty`, `Min`, `Max`, `Between`, `MinLength`, `MaxLength`, `Pattern`, `Values`, `IsEmail`, `IsPhone`, `Validate`, `ByJson`, `ToJson`, `Wrapper` (goja)                               | `validator.New().Field("email").Required().IsEmail().Validate(body)` |
| `reg`              | `UUID` (v7, ordered), `ULID`, `XID`, `SID` (11 chars, sortable; node from `SID_NODE`), `SIDInt`, `EncodeSID`/`DecodeSID`/`SIDParts`, `NewSIDGenerator(node)`, `GenSnowflake` (the SID as 19 digits), `GetUUID(id)`, `GenULID(tag)`, `TagULID` | `id := reg.SID() // "0S2ZTw7OCm0"`                                   |
| `strs`             | `Format`, `Parse`, `Titlecase`, `Lowcase`, `RemoveAccents`, `Split`, `IsEmpty`, `HtmlToText`                                                                                                                           | `strs.Parse("Hi {{name}}", vars)`                                    |
| `timezone`         | `Now`, `NowStr`, `Add`, `Format`, `Parse`, `Location`                                                                                                                                                                  | `t := timezone.Now()`                                                |
| `units`            | `NewQuantity(val, unit)`, `Load`, `To`, `ToStr`                                                                                                                                                                        | `q.To(units.UnityKilometer)`                                         |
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

### Batching queue

The handler runs when `maxEvents` items gather or `period` elapses; `Close()` flushes.

```go
q := queue.New[et.Json](1000, 100, 5*time.Second, func(ctx context.Context, batch []et.Json) error {
    return save(batch)
})
q.Push(et.Json{"id": 1})
defer q.Close()
```

### Embedded key/value store

`store` is a storage engine for building databases on, modeled on PostgreSQL's storage (F-23): a B+tree on disk in 8 KB pages, a fixed-size page cache (nothing of the index lives in RAM), a page-level WAL with full-page images after each checkpoint, MVCC with 64-bit transaction ids, background checkpoints, and a recovery that only replays the WAL since the last checkpoint. An engine is a directory (one process at a time) holding several stores of `(id string, data []byte)`; ids are 1 to 2,000 bytes and values up to 64 MiB (large ones go to overflow pages). Design, formats and lock order: [`store/doc.go`](store/doc.go). Operations manual (sizing, durability, backup and PITR, replicas, Verify/Repair, what to do on each error): [`store/MANUAL.md`](store/MANUAL.md), in Spanish.

**Single operations.** `Put` and `Remove` are blind; `Insert`, `Update` and `Delete` return whether they wrote; `Read`, `Exists` (without reading the value), `Count` (a counter, O(1)) and `Empty` (O(1), like `TRUNCATE`; `ErrBusy` while batches or snapshots are open). Each one is its own transaction: it reads the newest committed version (Read Committed), waits up to `LOCK_TIMEOUT` for another writer of the same id (then `ErrConflict`) and, with `SYNC_ON_WRITE` (default), returns once the WAL is on disk; writers share each fsync.

**Batches and snapshots.** A batch (`NewBatch`, the `…In` methods, `Commit`/`Rollback`) is atomic across stores, sees its own changes and reads from its snapshot (Repeatable Read: writing an id someone committed after the batch began gives `ErrSerialization`; retry the batch). A `Snapshot` gives consistent reads with `ReadAt`, `ExistsAt`, `GetVersionAt`, `ForEachAt` and `CountAt` (O(n)). Both end after `TRANSACTION_TIMEOUT` (`ErrTimeout`). Old versions are removed in the background (`VACUUM_INTERVAL`, `VACUUM_THRESHOLD`; `Close` also cleans when at least `VACUUM_THRESHOLD` writes are pending, so a process that restarts often does not grow the disk) or with `Vacuum()`, which also deletes the tree pages left empty (like PostgreSQL's nbtree) and returns them to the free space: with a load that replaces and deletes, the disk settles at about 1.4 × the live data (`Stats.PagesDeleted`, `Stats.PagesRecycled`). A leaf that receives keys growing at the end of a group (an index of value + id) splits at the insertion point, leaving the left page nearly full, and a write that does not fit first prunes the versions no snapshot can see, like nbtree.

**Scans.** They walk the leaves in id order, ascending or descending, with offset and limit, by prefix or range `[from, to)`: `ForEach`, `ForEachPrefix`, `ForEachRange`, `Keys`, `KeysPrefix` and `KeysAfter` (paging) take their own snapshot; the `…At` forms use yours. The callback holds nothing while it runs (it may use the engine), `ForEachBorrowed` lends `data` only inside the callback, and large scans use a buffer ring instead of flushing the cache.

**Deferred writes and versions.** `store.Deferred()` (`Put`, `Remove`, `Insert`, `Update`, `Delete`) and `batch.CommitDeferred()` commit without waiting for the fsync, like PostgreSQL's `synchronous_commit = off`: visible at once, lost whole (never half) by a crash until `engine.WaitDurable()` returns. A background WAL writer makes them durable within `WAL_WRITER_DELAY` anyway, and `SYNC_ON_WRITE=false` defers every commit. `GetVersion`, `GetVersionIn` and `GetVersionAt` return the value with its version (the LSN that wrote it, 0 if missing); the conditional write is a batch, which gives `ErrSerialization` if the id changed after it began.

**Transactional DDL.** `engine.StoreIn(tx, name)` opens a store for a batch or creates it inside the batch, and `engine.DropStoreIn(tx, name)` drops it when the batch commits, so a catalog and its stores are born or die together. Until `Commit` only the batch sees a store it created (`Store(name)` from outside waits up to `LOCK_TIMEOUT`, then `ErrStorePending`). `Rollback`, a timeout or a crash leave no trace. A batch with DDL always waits for the fsync, also with `CommitDeferred`.

**Check and repair.** `engine.Verify()` checks the open engine without changing anything (control, catalog, orphan files and, one store at a time, its tree, overflow chains, free list, visibility map, frozen XIDs and `Count`) and returns a `Report`. `engine.Repair()` also fixes, through the WAL, what can be fixed without losing anything healthy (orphan files, pages without an owner, orphan chains, wrong visibility bits, a wrong `Count`, a page deletion cut by a crash) and reports the rest. `go run ./cmd/storecheck -dir <dir> [-repair]` prints the report.

**Stats, pressure and disk usage.** `engine.Stats()` is a cheap snapshot of atomic counters: cache, WAL, checkpoints, vacuum, open batches and snapshots, XIDs, reads, writes, commits, disk state, archive state, pressure, and p50/p99 latencies of commits, point reads and WAL fsyncs. `engine.OnStats(interval, fn)` sends one every interval until its `stop` or `Close`. `engine.Pressure()` says how close the engine is to braking writers (0 = none, ≥ 1 = braking): the largest of five ratios (WAL not yet recycled, WAL waiting for the archiver, WAL held by the slowest slot, WAL records without fsync, dirty pages), or 1 when read-only or failed; `Stats.PressureCause` names it. `engine.DirUsage()` and `store.DirUsage()` give the bytes on disk, from file lengths.

**Full or slow disk.** WAL segments are preallocated with zeros and data files grow by writing the new page first (and zeros in every block in between, never leaving a hole the filesystem would not reserve), so a full disk almost always shows up before anything is written: `ErrDiskFull` (check with `errors.Is`), nothing changed, and writes come back by themselves once there is space. Where it can no longer back out (a failed fsync) the engine becomes read-only: reads go on, writes return `ErrDiskFull` with `ErrFailed`, and `Close` plus `Open` recovers everything committed. A slow disk brakes writers instead of growing: past 2 × `MAX_WAL_SIZE` of WAL not yet recycled they wait for a checkpoint (then `ErrThrottled`), and deferred commits wait for an fsync once 8,192 records are not durable.

**Hot backup and restore.** `engine.Backup(dir)` copies the open engine to an empty directory while writes, batches and DDL go on, like `pg_basebackup`, and `store.Open(dir)` restores the copy: it first checks that the copied WAL reaches the backup end (`ErrBackupIncomplete` otherwise), then replays it, so the copy holds exactly what was committed at the end of the backup. `BackupInfo` reports the LSNs, files, bytes and time. `engine.BackupTo(sink)` does the same into a stream: a `BackupSink` gets each file once with its size (`File(name, size) (io.WriteCloser, error)`, what a tar needs), with no intermediate directory; restoring is extracting the files and opening the directory. Its `backup_label` comes twice, «in progress» first and the final one last, so a cut stream cannot be opened.

**WAL archiving and point-in-time recovery.** With `WAL_ARCHIVE=on`, no sealed WAL segment is recycled until your archiver calls `engine.SetArchived(seg)`; `engine.PendingArchive()` lists the sealed segments not yet archived (with `Size`, the bytes worth copying) and `engine.SwitchWAL()` seals the active one early. A late archiver throttles writers, unless `WAL_ARCHIVE_MAX_SIZE` caps the retained WAL (the break shows in `Stats.ArchiveGap`). A `Backup` copy plus the archived segments copied into its `wal/` restores up to the end of the archive with `Open`, up to an LSN with `store.OpenAt(dir, lsn)`, or up to a time with `store.OpenAtTime(dir, t)` (it stops before the first batch commit, checkpoint or backup end stamped after `t`; single writes carry no time and go with what surrounds them). `ErrRecoveryTarget` if the target cannot be reached.

**Replication.** A replica starts from a `Backup` copy opened with `store.OpenReplica(dir)`: it is read-only for users (`ErrReadOnly`) and applies the primary's WAL byte for byte, `primary.WalSince(replica.ReplayLSN())` → `Next` → `replica.ApplyWal`, then `replica.WaitDurable()` and `primary.AdvanceSlot(name, replica.ReplayLSN())`. The transport is yours. A slot (`CreateSlot`, before the backup) keeps the WAL the replica still needs until `MAX_SLOT_WAL_KEEP_SIZE` (then it is invalidated and the replica needs a new backup; `Stats` and `Pressure` show slots, lag and retained WAL). For a change feed by id, `CreateLogicalSlot` + `engine.Changes(slot)` delivers each committed transaction in commit order (put, delete, create, drop, empty), never an aborted one; large transactions spill to disk. `ChangesWith(slot, ChangeFilter{Store, ID, Origin})` filters it, `ChangesFrom(pos, filter)` reads from a position without a slot (no WAL retained; also on a replica; `ErrWalRemoved` once recycled), `ChangeHead()` is the current position without waiting for open batches, `reader.Pos()` the position after what was delivered, and `AdvanceLogicalSlot(name, pos)` moves a slot to the slowest consumer. `batch.SetOrigin(n)` stamps a batch (it is in its commit record and comes out as `TxInfo.Origin`, so a multi-master node skips what it applied from another), and `batch.CommitLSN()` is its `TxInfo.CommitLSN`. A slot limit of 16 covers one physical slot per replica plus one logical slot per node. `replica.Promote()` turns a replica into a primary without closing it (what was in flight on the old primary is aborted; open snapshots go on); `Open` on its directory also promotes it.

**Configuration.** The environment variables (sizes in MB, times in seconds unless noted) are in the `store` row of [Environment variables](#environment-variables); they are read when the engine opens. `store.OpenWith(dir, store.Options{CacheMB, WALSegmentMB, MaxWALMB, WALBuffersKB, SyncOnWrite, CheckpointTimeout, …})` and `OpenReplicaWith` give one engine its own settings, so a process can open several (a zero field keeps the variable; a negative one turns off what 0 turns off).

**On-disk format.** The control file, the catalog, `backup_label`, `archive_status` and `slots` carry the format version, and so does the 32-byte header at the start of every WAL segment (an archived, copied or streamed segment states its own version); pages carry theirs in `pd_pagesize_version` and each store's meta page its own; the transaction status files are covered by the control file. `Open` checks those versions before reading or changing anything: one it cannot read gives `ErrFormatVersion` (naming the file and the version) and leaves the directory untouched. Damage that the WAL finds (a cut sealed segment, a broken segment header) satisfies `errors.Is(err, store.ErrCorrupt)`. Format 1 is frozen since 2026-11-21 (task 54 of F-23; reference directory `store/testdata/format-v1`). **Format 2** (tasks 132 and 134, 2026-11-22): this binary writes version 2 and reads 1 and 2; `Open` migrates a format-1 directory by itself (no tool, no data rewrite: the active WAL segment, the control file and the catalog move to 2), and a format-1 binary can no longer open it (take a `Backup` first; upgrade replicas before the primary). Format 2 adds **value compression**: values of `STORE_COMPRESSION_MIN` bytes or more (256) that shrink by at least an eighth are stored compressed with `STORE_COMPRESSION` (`s2` by default, `zstd`, `auto` = S2 below 2 KB and zstd above, or `off`; `Options.Compression`/`CompressionMin`), before deciding between in-line and overflow; readers, scans, replicas and the logical change feed always get the original bytes. With josefina-like JSON documents the documents store goes from 1.64 × the JSON to 1.10 × with S2 (0.94 × with zstd, at 5 × the CPU of a full scan). It also adds **leaves of form 2**: each leaf stores once the prefix its ids share (up to 255 B) and every version keeps only the rest of its id behind a 20-byte header (12 bytes once frozen; it was 28), so josefina-like index stores take ~25 % less disk and a whole model ~21 % less (`TestIndexHeaderShare`), with faster point reads and writes. Leaves are migrated lazily: a format-1 leaf is rewritten in form 2 when a write changes it, and vacuum finishes the rest (it visits every leaf of a store that is not migrated yet, then marks the store); `Stats.LeafForm1Stores`, `Stats.LeafRewrites` and Verify's `Report.LeavesForm1` say how much is left, and `Engine.Vacuum()` forces it. Format 2 is frozen since 2026-11-22 (reference directory `store/testdata/format-v2`) (design in `store/doc.go`, «Formato 2»; table and rule in «Versiones del formato»). Directories written before 2026-11-21 (WAL segments without a header) do not open: `ErrFormatVersion`, migrate with the old binary.

**Write throughput.** Concurrent durable commits share each fsync (group commit; one leader at a time, the others wait on one wake-up). Records wait in a WAL buffer (`WAL_BUFFERS`, 1 MB) and go out in one write per batch of records, at the commit, at the next fsync or when the buffer fills, instead of one `pwrite` per record. A leaf split asks for its new page before locking the leaf (the file grows by 1/64 of its size, up to 16 pages, with its pages in the free list), so the rightmost leaf of a time-ordered id is never locked while the file grows; on macOS a write to a data file waits for any `F_FULLFSYNC` in progress. Creating a store costs one WAL fsync (shared by concurrent creators; a batch with `StoreIn` shares one for all), and the catalog and `data/` are synced at the next checkpoint. The background writer also cleans dirty pages when they pass half the cache, without waiting for evictions.

```go
engine, err := store.Open("./data")
if err != nil {
    return err
}
defer engine.Close() // final checkpoint

customers, err := engine.Store("customers") // opens or creates it
err = customers.Put("c-001", []byte(`{"name":"Ana"}`))
data, found, err := customers.Read("c-001")
created, err := customers.Insert("c-002", []byte(`{"name":"Luis"}`)) // false if c-002 already exists
changed, err := customers.Update("c-001", []byte(`{"name":"Ana M."}`)) // false if missing or unchanged
deleted, err := customers.Delete("c-002")                             // false if missing
err = customers.Remove("c-003")                                       // blind delete
n := customers.Count()

// A batch: atomic across stores, one fsync on Commit
orders, _ := engine.Store("orders")
tx := engine.NewBatch()
_ = customers.PutIn(tx, "c-001", []byte(`{"name":"Ana","orders":1}`))
_, _ = orders.InsertIn(tx, "o-001", []byte(`{"customer":"c-001"}`))
if err := tx.Commit(); err != nil { // ErrSerialization: retry the batch
    return err
}

// A snapshot: consistent reads while others write
view := engine.Snapshot()
defer view.Close()
data, found, err = customers.ReadAt(view, "c-001")

// Scans: ids in order on a snapshot; return false to stop
err = customers.ForEach(func(id string, data []byte) (bool, error) {
    fmt.Println(id, string(data))
    return true, nil
}, true, 0, 100) // ascending, offset 0, at most 100
page, err := customers.KeysAfter("", 50) // next page: KeysAfter(page[len(page)-1], 50)
exists, err := customers.Exists("c-001")

// Deferred writes: no fsync per write; one WaitDurable for the whole group
deferred := customers.Deferred()
for _, ev := range events {
    _ = deferred.Put(ev.ID, ev.Data) // visible now, durable after WaitDurable
}
err = engine.WaitDurable()

// Versions: the LSN of the visible version (0 if missing)
data, version, found, err := customers.GetVersion("c-001")

// Transactional DDL: a store created and filled in one batch, an old one dropped with it
tx = engine.NewBatch()
v2, err := engine.StoreIn(tx, "customers_v2") // only tx sees it until Commit
_ = v2.PutIn(tx, "c-001", []byte(`{"name":"Ana"}`))
_ = engine.DropStoreIn(tx, "orders") // dropped when tx commits
if err := tx.Commit(); err != nil { // on error or Rollback: no customers_v2, orders intact
    return err
}

// Verify (read-only) or Repair (fixes what it can, crash-safe); the damage goes in the report
report, err := engine.Verify()
fmt.Print(report.String()) // totals and one line per finding
if !report.Clean() {
    report, err = engine.Repair() // report.Pending(): what is still left
}

// Stats: a cheap snapshot; OnStats sends one every interval until stop() or Close
st := engine.Stats()
fmt.Println(st.CacheDirty, st.WALSinceCheckpoint, st.CommitLatency.P99, st.FsyncLatency.P50)
stop := engine.OnStats(10*time.Second, func(st store.Stats) { log.Printf("reads %d, commits %d", st.Reads, st.Commits) })
defer stop()

// Pressure and disk usage: back off before a bulk load when the engine is close to braking
if engine.Pressure() >= 0.8 {
    time.Sleep(100 * time.Millisecond)
}
usage, _ := engine.DirUsage()
fmt.Println(usage.Total, usage.WAL, usage.Stores["customers"])

// Hot backup: writes go on while it copies; Open on the copy restores it
info, err := engine.Backup("/backups/2026-11-20")
if err != nil {
    return err
}
fmt.Println(info.EndLSN, info.Bytes, info.Took)
restored, err := store.Open("/backups/2026-11-20") // replays its WAL up to the backup end

// Archiver (WAL_ARCHIVE=on): copy each sealed segment, then mark it archived
segments, err := engine.PendingArchive()
for _, seg := range segments {
    if err := copyFile(seg.Path, filepath.Join("/archive", seg.Name), seg.Size); err != nil {
        break // retried next round: SetArchived only after the copy is safe
    }
    _ = engine.SetArchived(seg.Segment)
}
// Point in time: the backup copy plus the archived segments in its wal/, replayed up to an LSN
pitr, err := store.OpenAt("/backups/2026-11-20", targetLSN)

// Replication: slot first, then the backup the replica starts from
_, _ = primary.CreateSlot("replica-1")
_, _ = primary.Backup("/replica")
replica, err := store.OpenReplica("/replica")
reader, _ := primary.WalSince(replica.ReplayLSN())
for {
    entries, err := reader.Next(1 << 20) // durable records only; ErrWalRemoved = new backup needed
    if err != nil || len(entries) == 0 {
        break // ask again later
    }
    _ = replica.ApplyWal(entries) // ships over your transport in a real setup
}
_ = replica.WaitDurable()
_ = primary.AdvanceSlot("replica-1", replica.ReplayLSN())

// Logical change feed: committed transactions, in commit order
_, _ = primary.CreateLogicalSlot("search-index")
feed, _ := primary.Changes("search-index")
_, err = feed.Next(0, func(tx store.TxInfo, c store.Change) error {
    fmt.Println(tx.CommitLSN, c.Op, c.Store, c.ID, len(c.Data))
    return nil
})
_ = feed.Confirm() // the next reader of the slot resumes here

// Without a slot, from a saved position, filtered: skip what came from another node
pos, _ := primary.ChangeHead()
live, _ := primary.ChangesFrom(pos, store.ChangeFilter{Origin: func(o uint16) bool { return o == 0 }})
_, _ = live.Next(0, func(tx store.TxInfo, c store.Change) error { return nil })
pos = live.Pos() // save it; ChangesFrom(pos, …) resumes without repeating or skipping

// Failover without closing the replica
_ = replica.Promote()

// Two engines in one process, each with its own cache and WAL
local, _ := store.OpenWith("/data/local", store.Options{CacheMB: 4, WALSegmentMB: 4})
```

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
| `jsql`        | `DB_DRIVER` (`postgres`), `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `DB_RECORD_LIMIT` (1000), `DB_IS_DEBUG`, `DB_APP_NAME`; postgres `DB_SSLMODE`; oracle `DB_SSL`, `DB_SSL_VERIFY`; every connection `DB_POOL_MAX_OPEN`, `DB_POOL_MAX_IDLE`, `DB_POOL_LIFETIME`, `DB_POOL_IDLE_TIME`; search `DB_SEARCH_LANG` (`spanish`), `DB_SEARCH_INDEXES` (`on`) |
| `cache`       | `REDIS_HOST`, `REDIS_PASSWORD`, `REDIS_DB`                                                                                                                                                                                                                                                                                                                              |
| `event`       | `NATS_HOST`, `NATS_USER`, `NATS_PASSWORD`                                                                                                                                                                                                                                                                                                                               |
| `graph`       | `NEO4J_HOST`, `NEO4J_USER`, `NEO4J_PASSWORD`                                                                                                                                                                                                                                                                                                                            |
| `claim`       | `SECRET` (default `"1977"`)                                                                                                                                                                                                                                                                                                                                             |
| `jia`, `ia`   | `OPENAI_API_KEY` (not needed by `ia.LoadIndex`); `ia` also `IA_EMBEDDING_MODEL`, `IA_CHAT_MODEL`, `IA_CHUNK_SIZE`, `IA_CHUNK_OVERLAP`, `IA_TOP_K`                                                                                                                                                                                                                       |
| `dt`          | `PRODUCTION` (`true` stores in Redis)                                                                                                                                                                                                                                                                                                                                   |
| `jwf`, `jsql` | `MAX_AUDIT_LOG` (1000)                                                                                                                                                                                                                                                                                                                                                  |
| `store`       | `STORE_CACHE_SIZE` (MB, 128), `WAL_SEGMENT_SIZE` (MB, 128), `SYNC_ON_WRITE` (true), `CHECKPOINT_TIMEOUT` (s, 300), `MAX_WAL_SIZE` (MB, 1024), `LOCK_TIMEOUT` (s, 5), `TRANSACTION_TIMEOUT` (s, 600; 0 = no limit), `VACUUM_INTERVAL` (s, 60; 0 = off), `VACUUM_THRESHOLD` (writes, 1000), `WAL_WRITER_DELAY` (ms, 200; 0 = off), `WAL_ARCHIVE` (`off`; `on`/`true`/`1`/`yes` turn it on), `WAL_ARCHIVE_MAX_SIZE` (MB, 0 = no cap: throttle), `MAX_SLOT_WAL_KEEP_SIZE` (MB, 4096; 0 = no cap: throttle), `WAL_BUFFERS` (KB, 1024; 0 = a write per record)                                                                                                                                                                                                                                                                               |
| `validator`   | `LANG`                                                                                                                                                                                                                                                                                                                                                                  |
| `middleware`  | `TELEMETRY_FORMAT` (`text` on a terminal, `json` elsewhere, `off`), `TELEMETRY_LOG` (`all`, `errors`), `LATENCY_LIMIT` (1000 ms, `WARN` above it), `REQUESTS_LIMIT` (400 per second per method and path)                                                                                                                                                                |

## CLI binaries

```bash
go run ./cmd/create      # scaffolding: project, microservice, model, rpc
go run ./cmd/apigateway  # API gateway (ettp)
go run ./cmd/server      # TCP node (port 1377); ./cmd/client connects to it
go run ./cmd/ia          # RAG HTTP API (PORT, default 3300)
go run ./cmd/store       # store example: Open, Store, Put, Read, Insert, Update, Delete, Remove, batch, snapshot, Vacuum, Close
go run ./cmd/storecheck -dir <dir> [-repair]  # checks (or repairs) a store engine and prints the report
```

Also `cmd/et`, `cmd/daemon`, `cmd/jsql`, `cmd/install`, `cmd/watcher`, `cmd/resilience`, `cmd/wsp` and `cmd/jwf`.

## Development

```bash
gofmt -w .
go build ./... && go vet ./...
go test -race ./et/ ./jsql/ ./jwf/   # core, jsql helpers and scripts (no services)
cd jsql/drivers/test && go test -v   # jsql against every available driver
go test -p 1 ./store/...             # the store engine, offline (one test binary at a time)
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
