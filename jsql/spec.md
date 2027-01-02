# Especificación del paquete `jsql`

> Este documento especifica `jsql/` y sus drivers (`jsql/drivers/`) y lo contrasta con el código actual. La sección [Brechas](#12-brechas-entre-la-especificación-y-el-código) lista lo que la especificación pide y el código todavía no cumple.

## 1. Objetivo

El objetivo de `jsql` es ser un **SQL builder que recibe estructuras JSON (`et.Json`) como parámetros de entrada** y las traduce a SQL del motor configurado. Debe interpretar las cláusulas:

| Consulta         | Uniones                                        | Filtros              | Agrupación / orden               | Paginación        | Comandos                                          |
| ---------------- | ---------------------------------------------- | -------------------- | -------------------------------- | ----------------- | ------------------------------------------------- |
| `select`, `from` | `join`, `left join`, `right join`, `full join` | `where`, `and`, `or` | `group by`, `having`, `order by` | `limit`, `offset` | `insert`, `update`, `delete` (+ `upsert`, `bulk`) |

Además, cubre la **definición y creación (DDL)** de base de datos, esquema y tablas a partir de modelos.

El SQL concreto lo genera un `Driver` por motor (ver §9); el núcleo de `jsql` solo arma estructuras (`Model`, `Query`, `Command`) independientes del motor.

## 2. Conceptos

| Concepto      | Tipo Go                                                     | Descripción                                                                                                                                                                   |
| ------------- | ----------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Base de datos | `*jsql.DB` (`db.go`)                                        | Conexión (`*sql.DB`), driver, esquemas y límite de registros (`RecordLimit`).                                                                                                 |
| Esquema       | `*jsql.Schema` (`db.go`)                                    | Agrupa modelos por nombre.                                                                                                                                                    |
| Modelo        | `*jsql.Model` (`model.go`)                                  | Definición de una tabla: columnas, índices, llaves, `SourceField`, relaciones y triggers.                                                                                     |
| Columna       | `*jsql.Column` (`define.go`)                                | `Name`, `TypeColumn`, `TypeData` (`et.TypeData`), `Default`, `Template` (solo `TEMPLATE`) y `Validate` (reglas de sus datos, §4.1).                                       |
| Origen        | `*jsql.From` (`query.go`)                                   | Ubicación de un modelo (`Database`, `Schema`, `Name`, `Table`) y su **alias** `As`.                                                                                           |
| Campo         | `et.Field` (`et/condition.go`) / `*jsql.Field` (`query.go`) | `et.Field` es la referencia sintáctica (`Source`, `Name`, `As`, `Agg`, `Page`), sin modelo. `jsql.Field` la embebe y le agrega el `From` resuelto, `TypeColumn` y `TypeData`. |
| Consulta      | `*jsql.Query` (`query.go`)                                  | SQL de tipo consulta (`SELECT`).                                                                                                                                              |
| Comando       | `*jsql.Command` (`command.go`)                              | SQL de tipo comando: `INSERT`, `UPDATE`, `DELETE`, `UPSERT`, `BULK`.                                                                                                          |
| Transacción   | `*jsql.Tx` (`db.go`)                                        | Envoltura de `*sql.Tx`; `nil` = transacción propia con auto-commit.                                                                                                           |

Archivos del paquete (18) y qué contiene cada uno:

| Archivo | Contenido |
|---|---|
| `catalog.go` | Toda la API pública, como envolturas delgadas sobre las funciones privadas, por secciones (ver su encabezado). |
| `connection.go` | Interfaz `Driver` y `Tester`, conexiones por motor (`PgConection`, `SqliteConection`, …), `ConnectionFromJson`, `Load`/`LoadTo`, `CreateDB`/`DropDB`, `TestConnection`/`Probe`, `TimeoutContext`. |
| `db.go` | `DB`, `Schema`, `Tx`; `define` desde `Define`; `LoadDb`. |
| `define.go` | `Column`, `Index`, `TypeColumn`, `Define`, `DefIndex`; definición de columnas, índices, llaves, hiddens, triggers por script. |
| `model.go` | `Model` (con su bloque `Concurrency`); `Init`, `Replace`, triggers por defecto, `getIdx`, `omit_updates`, auditoría del modelo. |
| `relation.go` | `Detail`, `Master`, `Rollups`, `QueryDetail`/`QueryRollups`, resolución de relaciones por lotes y joins. |
| `query.go` | `Query`, `From`, `Field`, `JoinType`, armado y ejecución de consultas. |
| `command.go` | `Command`: insert/update/delete/upsert/bulk, triggers y `runTrigger`. |
| `jquery.go` | Consultas y comandos JSQL (descritos en JSON) y definiciones sobre la `DB`. |
| `admin.go` | Administración en JSON (`drop`, `truncate`, `create`, `alter`) en el dialecto de cada motor (§8.3). |
| `program.go` | Programas `steps` (§8.4): pasos, variables, `if`, `for`, subconsultas como valor y `script`. |
| `describe.go` | Modelos leídos del catálogo de la base (`reflectModel`, `typeDataOf`, `DescribeRows`) para un `from` de una tabla que el proceso no definió. |
| `template.go` | Columnas `TEMPLATE`: plantillas `{{campo|formato}}` armadas al consultar. |
| `validate.go` | Reglas de los datos de las columnas (`Column.Validate`): `defineValidate`, `compileRules`, `checkRules`. |
| `helpers.go` | Constructores de condiciones (`Eq`, `More`, …), `Quoted`, `Bind`, `ArgWithAs`/`ArgWithSchema`, `addAuditLog`. |
| `series.go` | `Series`: generador de series y códigos. |
| `wrapper.go` | `Wrapper(db)`, `BindWrapper`, `ToJsMapWrapper`: jsql para los scripts de goja (`jsql.d.ts` lo declara). |
| `msg.go` | Mensajes `MSG_*` en inglés y español. |

### 2.1 Tipos de columna (`TypeColumn`)

| Constante  | Valor       | Persistencia                                                                                                                                                                                                                             |
| ---------- | ----------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `COLUMN`   | `column`    | Columna que se crea en la tabla.                                                                                                                                                                                                         |
| `ATTRIB`   | `atrib`     | Atributo sin columna propia, que se guarda dentro del campo `SourceField`.                                                                                                                                                               |
| `DETAIL`   | `detail`    | Relación maestro-detalle: el modelo del detalle, las keys que unen el maestro con el detalle, los campos que se muestran y cuántos registros se muestran. Se resuelve con una sub-consulta por fila.                                     |
| `MASTER`   | `master`    | Relación a través de una tabla intermedia: el modelo destino, el modelo puente, las keys del maestro al puente y del puente al destino, los campos que se muestran y cuántos registros se muestran; con un registro es 1 a 1 (ver §2.3). |
| `ROLLUP`   | `rollup`    | Consulta hacia otro modelo que devuelve un solo registro (`row`, `object`) o un agregado (`count`, `sum`, `avg`, `min`, `max`) y lo asigna al atributo del rollup (ver §2.3).                                                            |
| `CALCFUNC` | `calc_func` | Función de Go (`CalcFunction`) que se ejecuta sobre cada fila cuando la columna está incluida en el select.                                                                                                                              |
| `CALC`     | `calc`      | Script de JavaScript que se ejecuta con goja (`jwf`) sobre cada fila cuando la columna está incluida en el select.                                                                                                                      |
| `TEMPLATE` | `template`  | Texto armado con otros campos de la fila (`Column.Template`, `{{campo\|formato:arg}}`); no se guarda en la tabla (ver «Campos de agrupación»).                                                                                          |
| `TAG`      | `tag`       | Valor que sale de un consumo REST armado con la fila (`Column.Tag`, `TagConfig`); no se guarda en la tabla y solo se calcula si el select lo nombra (ver «Campos tag»).                                                                 |

Una columna `TEMPLATE` sale con el select vacío y cuando se pide; una `TAG`, solo cuando el select la nombra (nunca con el select vacío ni con `*`); las columnas `DETAIL`, `MASTER`, `ROLLUP`, `CALCFUNC` y `CALC` solo se ejecutan si se incluyen de manera literal en el select (o con `Query.Detail`, `Query.Master` y `Query.Calc`). Con el select vacío solo se incluyen las columnas `COLUMN` y, si el modelo tiene `SourceField`, sus atributos (§5.3).

Estructura de una columna (`define.go`):

```go
type Column struct {
    Name       string      `json:"name"`
    TypeColumn TypeColumn  `json:"type_column"`
    TypeData   et.TypeData `json:"type_data"`
    Default    any         `json:"default"`
    Template   string      `json:"template,omitempty"` // TEMPLATE: el texto con {{campo|formato}}
    Tag        *TagConfig  `json:"tag,omitempty"`      // TAG: el consumo REST de su valor, con su última prueba
    Validate   et.Json     `json:"validate,omitempty"` // COLUMN, ATTRIB: reglas de validator.ByJson (§4.1)
    model      *Model      `json:"-"`
}
```

### 2.2 Columnas estándar (`define.go`)

`id`, `_idx`, `_source`, `status`, `version`, `tenant_id`, `project_id`, `created_at`, `updated_at` y `result` (alias de la columna JSON devuelta por los `SELECT` con `SourceField`).

**Fechas** (2026-12-30, `zone.go`): una columna `DATETIME` no guarda la zona: queda la hora de `TIMEZONE` (`America/Bogota` por omisión). Al guardar o comparar, un `time.Time` o un texto RFC 3339 con zona se convierte a ella (el texto, solo en columnas `DATETIME`); un texto sin zona ya está en ella. Al leer, la fecha de una columna sin zona sale en esa zona (`10:00-05:00`, antes `10:00Z`); las `timestamptz` no cambian. Con `SourceField` la fila es un JSON y sus fechas son textos sin zona. Todos los servicios de una misma base necesitan el mismo `TIMEZONE`.

### 2.3 Relaciones

| Relación | Definición                                                                                                                                                                                                                                             | Resultado en la fila                                                                                                                                                                                                                                                                                        |
| -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Detalle  | `model.DefineDetail(name, keys, rows, selects...)` crea el modelo `<modelo>_<name>` con la llave foránea. `keys` va del campo del maestro al del detalle, `rows` es cuántos registros se muestran y `selects` (opcional) los campos que se muestran.   | `name` es la lista de registros del detalle (hasta `rows`), con los campos de `selects` o, sin ellos, todos.                                                                                                                                                                                                |
| Maestro  | `model.DefineMaster(name, to, keys, toKeys, selects, rows...)` crea el modelo puente `<modelo>_<to>`. `keys` va del maestro al puente, `toKeys` del destino al puente, `selects` son los campos que se muestran y `rows` (opcional) cuántos registros. | Con `rows = 1` la relación es 1 a 1 y `name` es el registro enlazado como objeto (o `null`). Con `rows > 1`, o sin `rows`, `name` es la lista de registros enlazados (hasta `rows` o `DB_RECORD_LIMIT`). `Model.Bridge(name)` devuelve el puente para crear los enlaces y `Model.Master(name)` la consulta. |
| Rollup   | `model.DefineRollup(name, to, keys, selects, operation, where...)`. `keys` va del campo de la fila al campo de `to`; `where` (opcional, `*et.Condition`) filtra `to` (ver abajo).                                                                     | Depende de la operación (tabla siguiente).                                                                                                                                                                                                                                                                  |

| Operación                  | Resultado                                                                                                                                           |
| -------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `count`                    | Cantidad de registros de `to` (sin `selects`).                                                                                                      |
| `sum`, `avg`, `min`, `max` | El agregado del campo de `selects` sobre el modelo `to`, asignado a `name`.                                                                         |
| `row`                      | La consulta con `limit 1` del campo de `selects`, cuyo valor se asigna a `name`. Con varios campos en `selects`, se asigna el registro como objeto. |
| `object`                   | El primer registro con los campos de `selects`, como objeto asignado a `name`.                                                                      |

No hace falta seleccionar los campos llave de una relación: si la consulta pide un detalle, un maestro o un rollup y no incluye sus llaves (por ejemplo `tp_documento`), `jsql` las agrega para resolver la relación y las quita del resultado.

**Resolución por lotes.** Con más de una fila, cada detalle, maestro y rollup de una sola llave se resuelve con una consulta por cada 500 filas padre (`WHERE fk IN (...)`, `setRelations` en `relation.go`) en lugar de una por fila; los agregados se agrupan por la llave (`GROUP BY`) y los registros de cada padre se reparten en memoria (página y `rows` por padre). Se resuelven fila por fila una relación de varias llaves, un maestro sin `selects` y un rollup cuyo `where` lee campos de la fila. El resultado es el mismo que fila por fila (lo comprueba `TestCatalog`, «Relaciones por lotes = fila por fila»); sin registros relacionados, `count` y `sum` dan 0 y `avg`, `min`, `max` null en los cinco motores (Oracle pasó a `COALESCE(SUM(x), 0)` como los demás). Un detalle o maestro trae del motor todos los registros de sus padres y corta `rows` en memoria: con muchos registros por padre, pedir uno solo (`Where(id)`) evita traerlos. Una fila sin valor en la llave recibe una lista vacía (antes, sin la llave, la consulta del detalle no tenía filtro y traía todos los registros). Un error en una relación se devuelve (antes la fila quedaba incompleta sin aviso).

**Condiciones de un rollup.** `where` filtra el modelo `to` y se une a las llaves con `AND`: `DefineRollup("pedidos_pagados", pedidos, keys, nil, RollupCount, jsql.Eq("status", "paid"))` cuenta solo los pedidos pagados de cada fila. Un valor `{field: "x"}` (`et.Fld("x")` en Go, `field("x")` en scripts) **se lee de la fila resultante**, no de `to`: `jsql.More("amount", et.Fld("limite"))` compara cada pedido con el `limite` de su fila. Si la fila no trae un campo referenciado, el rollup no se aplica (como con una llave que falta), y si la consulta no lo seleccionó, `jsql` lo agrega y lo quita del resultado, igual que las llaves. Acepta `OR`: los drivers escriben las condiciones en orden y sin paréntesis, y SQL evalúa `AND` antes que `OR`, así que `jsql` reparte las llaves en cada término `OR` del `where` (`llaves AND (a AND b OR c)` se escribe `llaves AND a AND b OR llaves AND c`, `rollupConditions`): un `OR` nunca pierde el filtro de la llave. En JSON (`DefRollup`, el `ToJson` del modelo, `QueryRollups`) va como lista: `"where": [{"status": {"eq": "paid"}}, {"and": {"amount": {"more": {"field": "limite"}}}}]`. En scripts, `defineRollup(name, to, keys, selects, operation, where?)` recibe un objeto, una lista o `null`.

**Orden de un rollup.** Sin orden, un rollup `row` u `object` toma cualquier registro. `rollup.OrderBy(campo, asc...)` (Go y scripts; `order_by: [{name, sorted}]` en `DefRollup`) fija cuál es el primero; un agregado lo ignora.

Ejemplo: el atributo `tp_documento` guarda `CC`, `NIT` o `RUT`, y su significado está en el modelo `tipo_documentos` (`id`, `title`). Un rollup `row` con `selects: ["title"]` consulta la columna `title` con `limit 1` y la asigna al atributo que lleva el nombre del rollup; uno `object` con `selects: ["id", "title"]` asigna el objeto completo a ese atributo.

## 3. `SourceField`: atributos en JSONB

Regla central de la especificación.

- Todo `Model` tiene el atributo `SourceField`. Si es `""`, el modelo es relacional puro. Si no, contiene el nombre de una columna **JSONB** (por convención `_source`, creada con `DefineSource()`).
- **Cualquier valor sin columna definida en el modelo se almacena como atributo dentro de `SourceField`.** Implementación: `Model.GetColumn(name)` devuelve una columna sintética `ATTRIB` (tipo `ANY`) para nombres desconocidos cuando el modelo tiene `SourceField` y no es estricto.
- `Model.Stricted()` desactiva esa regla: los nombres desconocidos se ignoran o son error.

Por ejemplo, imagina un modelo `Users` con las columnas `id`, `name` y `_source` (`SourceField = "_source"`) en el que se hace un insert con este JSON:

```json
{ "id": 1, "name": "Cesar", "last_name": "Galvis" }
```

`last_name` no tiene una columna definida, así que se guarda dentro de `_source`:

| Clave       | Destino                |
| ----------- | ---------------------- |
| `id`        | columna `id`           |
| `name`      | columna `name`         |
| `last_name` | `_source->'last_name'` |

La misma regla aplica en:

| Operación                                    | Comportamiento esperado                                                                                                                                                                           |
| -------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `INSERT`                                     | Las claves sin columna se guardan en `SourceField`.                                                                                                                                               |
| `UPDATE`                                     | Las claves sin columna se fusionan en `SourceField` sin borrar las otras (Postgres: `COALESCE(_source, '{}') \|\| {...}` y `jsonb_set` para las rutas anidadas, creando los objetos intermedios). |
| `WHERE` / `HAVING` / `ORDER BY` / `GROUP BY` | Un campo sin columna se resuelve como `SourceField->>'campo'`, con _cast_ según el tipo declarado o, si no tiene tipo, según el valor comparado (número, booleano o fecha).                       |
| `SELECT`                                     | Ver §5.3.                                                                                                                                                                                         |

En esta condición, `last_name` no tiene columna, así que se busca como atributo: `_source->>'last_name'`.

```json
{
  "where": [
    { "id": { "eq": 1 } },
    { "and": { "name": { "eq": "Cesar" } } },
    { "or": { "last_name": { "eq": "Galvis" } } }
  ]
}
```

Rutas anidadas: `"a->b->c"` se traduce a `->` en los niveles intermedios y `->>` en la hoja; si `a` es `ATTRIB`, la ruta parte de `SourceField` (`_source->'a'->'b'->>'c'`).

## 4. Definición de modelos (DDL)

### 4.1 Formas de definir

1. **Declarativa** con `jsql.Define` (preferida):

```go
model, err := db.Define(jsql.Define{
    Schema: "public", Name: "users", Version: 1,
    SourceField: jsql.SOURCE, IdxField: jsql.IDX,
    Columns: []jsql.Column{
        {Name: "email", TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""},
        {Name: "name",  TypeColumn: jsql.ATTRIB, TypeData: et.TEXT, Default: ""},
    },
    PrimaryKeys: []jsql.DefIndex{{Name: "id", Sorted: true}},
    Unique:      []jsql.DefIndex{{Name: "email"}},
})
```

`Define` admite además `ForeignKeys`, `Indexes` (con `method: "trgm"` opcional, §6.1), `Required`, `Hiddens`, `OmitUpdates`, `Details` (`DefDetail`), `Masters` (`DefMaster`), `Rollups` (`DefRollup`), `Searches` (`DefSearch`, búsquedas de texto, §6.1), `FullText`, `FullTextLang` y `FullTextLangs` (la búsqueda del modelo, `full_text`, §6.1) y `UserId` (auditoría).

2. **Programática**: `db.NewModel(schema, name, version, userId)` + `DefineColumn`, `DefineAttrib`, `DefineIndex`, `DefinePrimaryKey`, `DefineUnique`, `DefineRequired`, `DefineHidden`, `DefineOmitUpdate`, `DefineValidate`, `DefineForeignKeys`, `DefineDetail`, `DefineMaster`, `DefineRollup`, `DefineCalcFunc`, `DefineCalc`, `DefineSearch`, `DefineSearchLangs`, `DefineFullText`, `DefineFullTextLang`, `DefineSource`, `DefineIdxField`.

3. **Plantillas**: `db.DefineModel(...)` (añade `created_at`, `updated_at`, `status`, `id` PK, `_source`, `_idx`), `db.DefineTenantModel(...)` (+ `tenant_id`), `db.DefineProjectModel(...)` (+ `project_id`).

**Reglas de los datos (`validate`, F-75, 2026-12-17).** Una columna `COLUMN` o `ATTRIB` declara en `Column.Validate` qué datos acepta, con las claves de un campo de `validator.ByJson` (`not_empty`, `is_email`, `is_mobile`, `is_text`, `min`, `max_length`, `pattern`, `values`, `no_sql_injection`…); `jsql` no agrega claves propias:

```json
{ "name": "email", "type_column": "column", "type_data": "text", "validate": { "not_empty": true, "is_email": true, "max_length": 120 } }
```

- En código, `model.DefineValidate(name, rules) error` sobre una columna ya definida; unas reglas vacías quitan las que tenía. Sirve también en las columnas de un `DefDetail`.
- Se compilan una vez, en `Model.rules`: al definir, en `DefineValidate` y al cargar un modelo desde su JSON (`LoadModel`, `LoadDb`); `Replace` las copia. Ahí falla, y no en el primer comando, una regla desconocida, un patrón inválido, una columna que no existe, un tipo de columna que no guarda datos o un `required` (para eso está el `Required` del modelo; para exigir texto, `not_empty`). Como con cualquier error de `Define`, el modelo a medio definir queda registrado en el esquema: el servicio no debe seguir con él.
- `ToJson` escribe `validate` solo si hay reglas. No crean restricciones en la base: el DDL no cambia. Cuándo se revisan: §7.

### 4.2 Creación

- `Model.Init()`: si `Driver.ExistModel` indica que la tabla no existe, ejecuta el DDL de `Driver.Load(model)`. Exista o no, después lleva la tabla a los índices de búsqueda y de método del modelo (§6.1): `IndexApplier.ApplyIndexes` en postgres y mysql (crea los que faltan, rehace los inválidos y borra los huérfanos de jsql, sin transacción y sin bloquear escrituras en postgres), o el DDL idempotente de `Indexer.LoadIndexes` (josefina, o un driver propio); `DB_SEARCH_INDEXES=off` lo apaga y `DB.ApplySearchIndexes(model)` lo hace a mano. Después inicializa sus `Details` y `Masters`. Las llamadas siguientes no hacen nada.
- `Driver.Load` genera en orden: `CREATE SCHEMA IF NOT EXISTS`, `CREATE TABLE IF NOT EXISTS` (solo columnas `COLUMN`; `SourceField` como JSONB), `PRIMARY KEY`, índices únicos, índices (`Sorted` → BTREE, si no → HASH) y llaves foráneas (`ON DELETE/UPDATE CASCADE` opcionales).
- `Driver.Connect` puede crear la base de datos si no existe (Postgres lo hace; Oracle no: el servicio debe existir).

## 5. Consultas (`Query`)

### 5.1 API fluida

```go
items, err := model.
    Where(jsql.Eq("status", jsql.ACTIVE)).
    And(jsql.More("age", 18)).
    Select("id", "name", "last_name").
    OrderBy("name", true).
    Limit(1, 20) // page, rows
```

Constructores: `Model.Select/Where/Join/As/Calc`, `jsql.NewQuery(model, as...)`. Cláusulas: `Join`, `LeftJoin`, `RightJoin`, `FullJoin`, `Where`, `And`, `Or`, `GroupBy`, `Having`, `OrderBy`, `Page`, `Hidden`, `Detail`, `Master`, `Calc`. Ejecución: `All`, `One`, `First(n)`, `Limit(page, rows)`, `Count`, `Exists` y sus variantes `…Tx(tx)`. `Debug()` registra el SQL; `Test()` lo genera sin ejecutarlo.

`And`/`Or` se aplican a la sección activa: `where`, el `on` del último `join` o `having`.

### 5.2 Sintaxis de campo (`et.ToField`)

| Forma           | Ejemplo               | Significado                               |
| --------------- | --------------------- | ----------------------------------------- |
| `campo`         | `name`                | Campo del primer `From`.                  |
| `campo:as`      | `name:nombre`         | Con alias.                                |
| `from.campo`    | `A.name`              | Campo de un origen por nombre o alias.    |
| `from.campo:as` | `A.name:nombre`       | Origen + alias.                           |
| `agg(campo)`    | `count(id)`           | Agregación; alias = nombre de la función. |
| `agg(campo):as` | `sum(total):total`    | Agregación con alias.                     |
| `campo->a->b`   | `_source->addr->city` | Ruta JSON anidada.                        |
| `campo\|page:n` | `items\|page:2`       | Página de un detalle (por defecto, 1).    |

`et.ToField` interpreta el texto sin conocer los modelos; `Query.GetField` resuelve después el origen (`Source` → `From`, por nombre o alias) y la columna. Un nombre sin columna en un modelo con `SourceField` se resuelve como `ATTRIB` (§3). Las funciones de agregación válidas son las de `et.ToFunction`; un nombre desconocido no es un campo válido.

### 5.3 Semántica del `SELECT` con `SourceField`

`select` es una lista (`[]interface{}` / `[]string`) de campos.

| `select`   | Modelo **con** `SourceField`                                                                                                                  | Modelo **sin** `SourceField`            |
| ---------- | --------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------- |
| vacío      | `A._source \|\| jsonb_build_object('id', A.id, 'name', A.name, …) AS result`: todos los atributos más todas las columnas `COLUMN` no ocultas. | Todas las columnas `COLUMN` no ocultas. |
| con campos | `jsonb_build_object('id', A.id, 'last_name', A._source->>'last_name', …) AS result`: solo los `Field` pedidos, agrupados en un objeto.        | Lista de columnas pedidas.              |

Los campos ocultos (`Model.Hiddens` y `Query.Hiddens`) se excluyen cuando el select está vacío; si se piden por nombre en el select, se devuelven. Con el select vacío no se resuelven detalles, maestros, rollups ni campos calculados: hay que pedirlos por nombre (§2.1). La fila resultante con `SourceField` es un único JSON en la columna `result`, que `jsql` devuelve como `et.Json`.

### 5.4 Consulta JSQL

El formato de consultas y comandos descritos en JSON de jsql se llama **JSQL** (una consulta JSQL, un comando JSQL; §8). `Model.Query(json)` / `Model.QueryTx(tx, json)` construyen un `*Query` a partir de una consulta JSQL en un `et.Json` (`Query.loadQuery`). Sin `from`, el origen es el propio modelo con el alias `A`, que es el alias por defecto de toda consulta. En los `on` de un join, un valor de texto `alias.campo` que nombra un campo de la consulta se toma como columna, no como texto.

```json
{
  "from": {
    "database": "josephine",
    "schema": "public",
    "model": "users",
    "as": "A"
  }, // o "public.users:A"
  "selects": ["A.id", "A.name", "A.last_name"],
  "hiddens": ["A.password"],
  "join": [
    {
      "to": { "schema": "public", "model": "roles", "as": "R" },
      "on": [{ "A.role_id": { "eq": "R.id" } }]
    }
  ],
  "left_join": [
    { "to": "public.areas:B", "on": [{ "A.area_id": { "eq": "B.id" } }] }
  ],
  "right_join": [],
  "full_join": [],
  "where": [
    { "A.id": { "eq": 1 } },
    { "and": { "A.name": { "eq": "Cesar" } } },
    { "or": { "A.last_name": { "eq": "Galvis" } } }
  ],
  "groups": ["status"],
  "havings": [{ "count(id)": { "more": 1 } }],
  "orders": [{ "name": true }, { "created_at": false }],
  "search": "bomba agua", // o { "text": "bomba agua", "lang": "en" }
  "limit": 20,
  "page": 1
}
```

- `from` es el origen. **Forma estándar:** un objeto `{database, schema, model, as}`; `database` es la base donde está el modelo (sin él, la de la conexión), sin `schema` el modelo se busca en todos los esquemas (entre los modelos definidos) y debe ser único, y sin `as` el origen principal es `A`. **Forma corta:** el texto `schema.tabla:alias`, `tabla:alias` (usa el esquema del modelo que ejecuta la consulta), `schema.tabla` o `tabla` (alias `A`). `database`, si viene, debe ser la base de la conexión; si no, es un error (`MSG_INVALID_DATABASE`). También acepta una lista: la primera referencia reemplaza al origen principal y las demás se agregan como orígenes adicionales (`FROM a, b`). En ese caso los orígenes se relacionan en el `where`, donde un valor de texto `alias.campo` que nombra un campo de la consulta se toma como columna, igual que en el `on` de un join.
- **Cualquier tabla de la base** (`describe.go`): si el modelo no está definido en la `DB` y la referencia trae esquema (o lo toma del origen principal), se lee del catálogo de la base con el `Describer` del driver (§9) y se registra en su esquema, así que las siguientes consultas y comandos lo encuentran sin volver al catálogo. Las columnas `_source` e `_idx` pasan a ser el `SourceField` y el `IdxField`, de modo que los atributos de una tabla de jsql también se consultan; los tipos se traducen con `typeDataOf` (`bigint` → `INT`, `NUMBER(19,0)` → `INT`, `tinyint(1)` → `BOOL`, `nvarchar(max)` → `MEMO`…). El modelo queda iniciado: su tabla nunca se crea ni se cambia, y no tiene llaves, índices, relaciones ni triggers propios. Sin esquema y sin un modelo definido con ese nombre, el error es `MSG_FROM_SCHEMA_REQUIRED`; una tabla que no existe da `MSG_INVALID_FROM`. Si la tabla cambia después, el modelo leído no se actualiza (hay que reiniciar el proceso o definir el modelo).
- `to` en los joins es obligatorio, con la misma estructura de `from` (objeto o forma corta `schema.tabla:alias`), y el alias es obligatorio; el modelo destino se resuelve como el de `from` (definido o leído del catálogo). Sin `schema`, se usa el del origen principal.
- **Nombres repetidos en el `select`:** cada fila es un objeto, así que dos campos que dan el mismo nombre (`C.name` y `P.name`, o `count(a)` y `count(b)`) se pisarían. La consulta falla con `MSG_SELECT_DUPLICATED`; se resuelve con un alias (`P.name:product`, `count(b):n`). Lo comprueba `Query.checkSelectNames` en toda consulta, fluida o en JSON.
- Si el descriptor tiene un error (un `from` o un `to` que no existe, una condición inválida), la consulta lo devuelve al ejecutarse (`All`, `One`, `Count`, `Exists`…) en lugar de correr con lo que se pudo leer.
- Las claves también se aceptan con su forma SQL (`select`, `group by`, `order by`, `having`…, ver §8.2), además de `offset` y las claves `and` / `or` de primer nivel.
- `limit` por defecto: `DB.RecordLimit` (`DB_RECORD_LIMIT`, 1000). `page` calcula el `OFFSET`; `offset` lo fija directamente.
- `search` (2026-11-14): busca el texto (sintaxis web, §6) en el `full_text` del modelo del origen principal (§6.1). Es `"search": "texto"` o `"search": {"text": "…", "lang": "en"}` (`lang` es un código ISO; sin él, el `full_text_lang` del modelo); en Go, `Query.Search(texto, lang...)`, y en scripts `.search(texto, lang)`. La condición se une con `AND` a todo el `where` al ejecutar (a cada grupo del `or`: los drivers no agrupan, así que `(a OR b) AND s` se escribe `s AND a OR s AND b`, como las llaves de un rollup), sin importar el orden de `Where`/`And`/`Or`; sin `orders`, la consulta se ordena por relevancia (donde el motor la tiene; no en `Count` ni `Exists`). Si el modelo no tiene `full_text`, la consulta falla al ejecutarse con `MSG_FULLTEXT_UNDEFINED`; un valor que no es texto ni `{text, lang}` es un error del descriptor.
- `orders`: `true` = ASC, `false` = DESC. Un orden puede usar el alias de un campo seleccionado, incluido un agregado (`"orders": [{"n": false}]` con `"count(id):n"`); lo mismo con `Query.OrderBy`.

## 6. Condiciones

Cada condición es un objeto `{campo: {operador: valor}}`, opcionalmente envuelto en un conector `and` / `or`. La primera condición no lleva conector (`et.ToConditions`).

| Operador JSON             | Constructor Go                     | SQL                                                                                                                          |
| ------------------------- | ---------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `eq`                      | `jsql.Eq`                          | `=`                                                                                                                          |
| `neg`                     | `jsql.Neg`                         | `!=`                                                                                                                         |
| `less` / `less_eq`        | `jsql.Less` / `jsql.LessEq`        | `<` / `<=`                                                                                                                   |
| `more` / `more_eq`        | `jsql.More` / `jsql.MoreEq`        | `>` / `>=`                                                                                                                   |
| `like`                    | `jsql.Like`                        | `ILIKE` / `LIKE`                                                                                                             |
| `in` / `not_in`           | `jsql.In` / `jsql.NotIn`           | `IN (…)` / `NOT IN (…)`                                                                                                      |
| `is` / `is_not`           | `jsql.Is` / `jsql.IsNot`           | `IS NULL` / `IS NOT NULL` con `nil`; con un valor, comparación que respeta `NULL` (`IS [NOT] DISTINCT FROM`, `<=>` en MySQL) |
| `null` / `not_null`       | `jsql.Null` / `jsql.NotNull`       | `IS NULL` / `IS NOT NULL`                                                                                                    |
| `between` / `not_between` | `jsql.Between` / `jsql.NotBetween` | `BETWEEN … AND …`                                                                                                            |
| `search`                  | `jsql.Search`                      | Búsqueda de texto con la sintaxis web (`palabras "frase" -excluir or`), sobre una búsqueda del modelo o un campo; el valor es el texto o `{"text", "lang"}`; ver §6.1  |

Un campo sin columna se busca en `SourceField` (`_source->>'last_name'`), según §3. El ejemplo de `where` de §3 usa este formato.

**Valor que es otro campo** (2026-10-15): `{"field": "<referencia>"}` como valor (`et.FIELD`, leída con `et.ToField`: `name`, `A.name`, `a->b`, `sum(A.x)`…) compara contra una columna o agregación de la consulta en vez de un literal: `{"A.spent": {"more": {"field": "A.budget"}}}`, y en `havings` `{"sum(A.spent)": {"less": {"field": "sum(A.budget)"}}}`. Se resuelve con `getField` en los cinco drivers (`<p>FieldValueRef`); un atributo sin tipo se castea al tipo del otro lado; un nombre que no es columna es un atributo de `SourceField` (ausente: `NULL`); una referencia que no se resuelve (origen desconocido) hace la condición `1 = 0`, nunca un texto citado. En los scripts, `field("x")`, `sum("x")`, `year("x")`… devuelven ese JSON. `TestFieldValue` lo prueba en los cinco motores.

### 6.1 Búsqueda de texto (`searches` y `full_text`, 2026-11-14)

**Definición.** Una búsqueda es un campo virtual del modelo: no crea columna, solo su índice. Se declara en `Define.Searches` (`DefSearch`), en el JSON del modelo (`"searches": [{"name": "fts", "fields": ["name", "description", "tags"], "lang": "es", "langs": ["en"]}]`) o con `model.DefineSearch(name, lang, fields...)` (y `model.DefineSearchLangs(name, lang, langs...)` para sus idiomas de índice), y queda en `Model.Searches` (`TextSearch`, sale en `ToJson` y vuelve con `LoadModel`). `name` es un identificador que no puede ser una columna; `fields` son columnas o atributos de `SourceField` (rutas `a->b` incluidas), nunca relaciones ni columnas `DATETIME`/`BYTE` (el índice necesita un texto inmutable). En `Define` las búsquedas se definen al final, después de `SourceField`.

**`full_text`, la búsqueda del modelo.** El caso común —una búsqueda por modelo— se declara sin nombrarla: `"full_text": ["code", "name", "description", "tags"]`, `"full_text_lang": "es"` y, opcional, `"full_text_langs": ["en"]` en el JSON del modelo o en `Define` (`FullText`, `FullTextLang`, `FullTextLangs`), o `model.DefineFullText(fields...)` y `model.DefineFullTextLang(lang, langs...)` (este falla con `MSG_FULLTEXT_UNDEFINED` sin `full_text`; `DefineFullText` sobre uno existente conserva sus idiomas). Por dentro es la búsqueda llamada `full_text` (`jsql.FULL_TEXT`) de `Model.Searches`, así que usa los mismos drivers, índices y relevancia; además se pide con la clave `search` de la consulta (§5.4). `ToJson` la saca de `searches` y la escribe con sus tres claves; `LoadModel` (`Model.UnmarshalJSON`) la vuelve a armar. Un `full_text` y una entrada de `searches` llamada `full_text` en el mismo `Define` o JSON es un error (`MSG_SEARCH_INVALID`).

**Idioma.** `lang` es el idioma de las consultas de la búsqueda: un **código ISO 639-1** (`es`, `en`, `pt`; también con región, `es-CO`, `pt_BR`) que jsql traduce a la configuración de texto del motor (`jsql.SearchConfig`): `ar` arabic, `hy` armenian, `eu` basque, `ca` catalan, `da` danish, `nl` dutch, `en` english, `fi` finnish, `fr` french, `de` german, `el` greek, `hi` hindi, `hu` hungarian, `id` indonesian, `ga` irish, `it` italian, `lt` lithuanian, `ne` nepali, `no`/`nb`/`nn` norwegian, `pt` portuguese, `ro` romanian, `ru` russian, `sr` serbian, `es` spanish, `sv` swedish, `ta` tamil, `tr` turkish, `yi` yiddish (las de `pg_ts_config` de Postgres 16; armenian, basque, catalan, hindi, serbian y yiddish no existen antes de Postgres 16). Se siguen aceptando los nombres del motor (`simple`, `spanish`…) por compatibilidad con las `searches` que ya existían. Un idioma desconocido cae a `simple`. Por omisión es `DB_SEARCH_LANG` o **`spanish`** (antes `simple`). El idioma se valida siempre: al definir, letras minúsculas, dígitos, `_` y `-` (si no, `MSG_SEARCH_INVALID`), y al escribir el SQL solo entra la configuración traducida, que es siempre una de la lista; nunca se concatena lo que llegó. Cada consulta puede pedir su idioma: `{"fts": {"search": {"text": "pumps", "lang": "en"}}}` (`et.SearchValue`, `jsql.SearchOf`), o `{"text", "lang"}` en la clave `search`; el front manda su `locale`. Solo Postgres cambia de resultado con el idioma (raíces y palabras vacías); MySQL y la forma `LIKE` lo ignoran.

**Índices por idioma.** Una búsqueda se indexa en su `lang` y en cada idioma de `langs` (`full_text_langs` en `full_text`): en Postgres, un índice GIN por configuración distinta (`jsql.SearchIndexConfigs`; `es` y `spanish` son el mismo); por omisión solo el de `lang`. Una consulta en un idioma sin índice funciona igual, recorriendo la tabla (un índice `to_tsvector('spanish', …)` no sirve a una consulta en `english`: la expresión tiene que ser idéntica, lo comprueba `EXPLAIN` en `TestFullText`). En MySQL `MATCH` no depende del idioma: un solo `FULLTEXT` por búsqueda, sin importar `langs`. `langs` también vale para `searches` (`"langs"` en `DefSearch`), que es la misma estructura.

**Condición.** `{"fts": {"search": "bomba agua -sumergible"}}` (o `jsql.Search("fts", …)`, `search(...)` en scripts) busca en los campos de la búsqueda y usa su índice; `{"name": {"search": "bomba"}}` busca en un campo suelto, sin índice (con el idioma por omisión o el de la condición). El texto sigue la sintaxis web de `websearch_to_tsquery` (`et.ToSearch`): palabras (todas), `"frase"`, `-excluida` y `or` entre términos (grupos de términos unidos por `AND`, los grupos por `OR`). Un texto vacío no encuentra nada. El término siempre va citado con el `Quoted` del driver (o el escape de su dialecto), nunca concatenado. Un campo de búsqueda solo puede ir en una condición `search` del `where` y en el `order by`: en un `select`, `group by`, `having` o con otro operador, la consulta falla con `MSG_SEARCH_ONLY_SEARCH` (`Query.checkSearches`, en `DB.query`).

**Relevancia.** `"orders": [{"fts": false}]` ordena por el puntaje frente al texto de la condición `search` de esa misma búsqueda en el `where` (`Query.SearchCondition`, en su idioma); sin esa condición, o en un motor sin relevancia, ese orden se ignora (no hay `ORDER BY` vacío). Con la clave `search` y sin `orders`, la consulta se ordena sola por la relevancia de `full_text` (§5.4).

**Por motor:**

| Motor | Condición | Índice | Relevancia |
| --- | --- | --- | --- |
| postgres | `to_tsvector('config'::regconfig, COALESCE(a, '') \|\| ' ' \|\| COALESCE(b, '')) @@ websearch_to_tsquery('config'::regconfig, '…')`; una columna que no es texto va con `::text`, un atributo con `->>` | `CREATE INDEX CONCURRENTLY IF NOT EXISTS <tabla>_<búsqueda>_fts_<hash> … USING GIN (<el mismo to_tsvector>)`, uno por configuración (`IndexApplier`, abajo): la expresión del índice y la de la consulta son idénticas. El hash es de la expresión: si cambian los campos o el idioma, es otro índice, y el anterior se borra como huérfano. El nombre se corta a 63 bytes por delante (el sufijo con el hash se conserva) y va en minúsculas | `ts_rank(<vector>, <tsquery>)` |
| mysql | `MATCH(a, b) AGAINST ('+bomba -sumergible' IN BOOLEAN MODE)` si todos los campos son columnas de texto (`TEXT`, `KEY`, `MEMO`); con un atributo, o un campo suelto, `LIKE` (InnoDB exige un `FULLTEXT` con esas mismas columnas) | `ALTER TABLE … ADD FULLTEXT INDEX <modelo>_<búsqueda>_fts_<hash>, ALGORITHM=INPLACE, LOCK=SHARED`, solo si no existe (`information_schema.statistics`) | el mismo `MATCH` |
| josefina | `LIKE` (ver §9.4) | ninguno (los `trgm`, un índice ordenado) | no |
| sqlite, oracle, mssql | `LIKE` por término unido con `AND` (`jsql.SearchLike`) | ninguno: su fulltext pide tablas virtuales FTS5 con triggers, Oracle Text o un catálogo, fuera de `Load` | no |

La forma `LIKE` (`jsql.SearchLike`): cada término (`%término%`, con `\` escapando `\`, `%`, `_` y `[`, y `ESCAPE '\'` en sqlite, oracle y mssql) tiene que estar en alguno de los campos, sin distinguir mayúsculas (`ILIKE`, `LOWER`, `UPPER`); uno excluido en ninguno (`NOT ((a IS NOT NULL AND a LIKE p) OR …)`, así un campo nulo no lo tiene), y los grupos de `or` se unen con `OR`.

**Índices en tablas existentes y en producción.** `Init` solo corre el DDL de `Load` cuando la tabla no existe. Los índices de las búsquedas, y los de método `trgm`, se aplican en **cada** `Init` (`DB.loadIndexes`), así una búsqueda nueva llega también a una tabla que ya existe:

- **Postgres** (`IndexApplier.ApplyIndexes`): lee el catálogo de la tabla (`pg_index`, con `indisvalid`) y, solo si hay algo que hacer, toma una conexión propia (`*sql.Conn`) con un candado de sesión (`pg_try_advisory_lock(hashtext('et.jsql.indexes'))`, reintentado cada 200 ms; otra llave que la del `ddlLock` de `Load`), vuelve a leer el catálogo y ejecuta una por una, **fuera de transacción**: `CREATE INDEX CONCURRENTLY IF NOT EXISTS` para los que faltan, `DROP INDEX CONCURRENTLY IF EXISTS` + `CREATE INDEX CONCURRENTLY` para uno que quedó inválido (`indisvalid = false`, una construcción concurrente interrumpida) y `DROP INDEX CONCURRENTLY IF EXISTS` para los huérfanos; al final libera el candado (si no puede, descarta la conexión, que lo libera al cerrarse). `CONCURRENTLY` no bloquea las escrituras de la tabla, pero tarda más y espera a que terminen las transacciones abiertas que la usan. Se usa `pg_try_advisory_lock` en vez de `pg_advisory_lock` porque una sesión esperando dentro de `pg_advisory_lock` tiene una instantánea abierta, y la construcción concurrente del otro servicio esperaría por ella (un interbloqueo). El `timeout` de la conexión acota la lectura del catálogo y la espera del candado, no las construcciones: un índice grande no queda inválido por el timeout. `pg_trgm` recibe el mismo trato; la extensión sigue con `CREATE EXTENSION IF NOT EXISTS pg_trgm`, solo cuando hay que crear un índice `trgm`.
- **Huérfanos** (postgres y mysql): un índice de la tabla se borra solo si es de búsqueda de jsql —su nombre termina en `_fts_` + 8 dígitos hexadecimales y, en Postgres, es GIN sobre `to_tsvector(`; en MySQL, `FULLTEXT`— y no corresponde a ninguna búsqueda e idioma actual del modelo. Cualquier otro índice (otro nombre, otro método) nunca se toca; uno hecho a mano con exactamente ese patrón sí se borraría. Los índices `trgm` que dejan de pedirse no se borran (no son de búsqueda). Un nombre de MySQL de más de 64 caracteres se acorta con otro hash y ya no tiene el patrón: no se borra solo.
- **MySQL** (`IndexApplier.ApplyIndexes`): conexión propia con `GET_LOCK('et.jsql.indexes', 0)` reintentado, y un `ALTER TABLE` por índice (InnoDB agrega un `FULLTEXT` por sentencia): `ADD FULLTEXT INDEX …, ALGORITHM=INPLACE, LOCK=SHARED` y `DROP INDEX …, ALGORITHM=INPLACE`. Es lo menos bloqueante que InnoDB permite para un `FULLTEXT`, y **bloquea las escrituras** mientras se construye (las lecturas siguen; `LOCK=NONE` no se admite); el primer `FULLTEXT` de una tabla sin columna `FTS_DOC_ID` además **reconstruye la tabla** (agrega la columna oculta). Borrar un índice no reconstruye.
- **`DB_SEARCH_INDEXES=off`** (también `false`, `0`, `no`) apaga la creación y el borrado al iniciar, para las bases donde se prefiera hacerlo a mano; `db.ApplySearchIndexes(model)` los aplica entonces de forma explícita (en una ventana de mantenimiento), con las mismas reglas, sin mirar la variable.
- **josefina** (y un driver propio que solo sea `Indexer`): el DDL idempotente de `LoadIndexes`, en una transacción, como antes.
- **Cambio de comportamiento (2026-11-14):** el idioma por omisión pasó de `simple` a `spanish`. Una búsqueda sin `lang` definida antes de este cambio busca ahora con raíces en español, y su índice cambia de expresión: el siguiente `Init` crea el índice nuevo (`CONCURRENTLY`) y borra el viejo como huérfano. Para conservar el comportamiento anterior: `"lang": "simple"` en la búsqueda o `DB_SEARCH_LANG=simple`.

**`pg_trgm`.** `"indexes": [{"name": "name", "method": "trgm"}]` (`DefIndex.Method`, `Index.Method`, `jsql.INDEX_TRGM`) crea en Postgres `CREATE EXTENSION IF NOT EXISTS pg_trgm` y `CREATE INDEX CONCURRENTLY IF NOT EXISTS <tabla>_<campo>_trgm … USING GIN ((<campo>) gin_trgm_ops)`, que acelera `like` (`ILIKE '%x%'`); es independiente de las búsquedas. Pide permiso para crear la extensión (si falla, falla el `Init`). En josefina es un índice ordenado de la columna; en los demás motores, su índice de siempre.

**Diferencias conocidas.** Postgres y MySQL comparan palabras enteras (Postgres con la raíz de la palabra según el idioma; `simple` no quita tildes), mientras que la forma `LIKE` encuentra partes de palabras (`bomba` encuentra `bombas`) y depende de la intercalación para las tildes. MySQL ignora palabras de menos de `innodb_ft_min_token_size` (3) y las *stopwords* de InnoDB (`de`, `la`, `the`…), y un grupo solo de excluidas no encuentra nada en `BOOLEAN MODE` (en Postgres encuentra lo que no las tiene). En memoria (`et.MatchSearch`) se buscan palabras enteras sin mayúsculas ni tildes, sin raíces y sin idioma.

## 7. Comandos (`Command`)

| Tipo     | Constructor                     | Comportamiento                                                                                                                                       |
| -------- | ------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| `INSERT` | `model.Insert(data)`            | Valida `Required`, corre triggers _before_, genera y ejecuta el SQL, corre triggers _after_.                                                         |
| `BULK`   | `model.Bulk([]data)`            | `INSERT` por cada elemento.                                                                                                                          |
| `UPDATE` | `model.Update(data).Where(...)` | Lee las filas que cumplen el `where`, hasta el límite del comando (ver _Límite_ abajo); por cada una, `new = old ⊕ data`, triggers, SQL, triggers.   |
| `DELETE` | `model.Delete().Where(...)`     | Lee las filas que cumplen el `where`, hasta el límite del comando; triggers, SQL, triggers.                                                          |
| `UPSERT` | `model.Upsert(data).Where(...)` | **A partir del resultado del `where`**: si existe → `UPDATE`, si no → `INSERT`. El `where` es obligatorio: sin él devuelve `ErrUpsertWhereRequired`. |

Reglas:

- **`SourceField`**: `INSERT` y `UPDATE` aplican §3 a las claves de `data` sin columna.
- **`RETURNING`**: los tres comandos incluyen `RETURNING`. `INSERT` y `UPDATE` devuelven los **datos actualizados**; `DELETE` devuelve los **datos eliminados**. El resultado es la fila que devuelve la base, con la misma forma que un `SELECT` sin campos: con `SourceField`, `SourceField || jsonb_build_object(columnas) AS result`, sin los campos ocultos. Los triggers _after_ reciben `new` con esos datos fusionados. `Command.Return(fields...)` restringe los campos devueltos y los resuelve igual que `Select`: columnas, atributos de `SourceField`, alias `campo:as` y rutas anidadas; con `SourceField` el resultado es un JSON solo con esos campos.
- **Campos que no se actualizan** (`Model.OmitUpdates`): columnas y atributos que un `update` (o el update de un `upsert`) nunca cambia, por ejemplo `created_at` o `created_by`. Se definen con `model.DefineOmitUpdate(names...)`, el campo `OmitUpdates` de `Define` o la clave `omit_updates` del JSON. Se quitan de `data` (también sus rutas anidadas `campo->…`) y, si un trigger _before_ los cambia, se restauran al valor anterior. El `insert` sí los guarda.
- **Límite**: `update`, `delete` y el update de un `upsert` trabajan sobre un número máximo de filas, para no poner en riesgo la estabilidad de la base con un `where` muy amplio. `Command.Limit(n)` (o `"limit"` en JSON) lo fija: `n > 0` afecta como máximo `n` filas y `0` a todas las que cumplen el `where`. Sin límite se usa `DB_RECORD_LIMIT`, con un máximo de 1000. Qué filas entran cuando hay más que el límite no está garantizado.
- **Filtros**: `Where`/`And`/`Or` reciben `*et.Condition` y admiten el mismo `[]Json` de §6.
- **Ejecución**: `Exec()`, `ExecTx(tx)` → `et.Items`; `One()`, `OneTx(tx)` → `et.Item`. Con `tx == nil`, el comando abre su propia transacción y hace commit.
- **Campos únicos**: antes de cada insert y update, `jsql` verifica los campos definidos con `DefineUnique` (sin contar los vacíos) dentro de la transacción del comando, así que también detecta duplicados dentro de un mismo `bulk`. En un update solo revisa el campo si cambia, y excluye la fila que se actualiza por su llave primaria. Un duplicado devuelve `ErrRecordAlreadyExists` con el campo y el valor (`record already exists: email = ana@example.com`), que se puede comprobar con `errors.Is`. El índice único de la base de datos se mantiene como garantía final.
- **Reglas de los datos** (`Column.Validate`, §4.1): `insert`, `bulk`, `update` y `upsert` las revisan en cada fila después de los triggers _before_ (de Go y scripts) y de restaurar `OmitUpdates`, y antes de generar el SQL; un trigger puede limpiar el dato y lo que él escriba también se revisa. Igual en JSQL, scripts y `QueryUntrusted`.
  - Un `insert` revisa los campos que vienen; uno ausente no se revisa. Un `update` revisa solo los campos cuyo valor cambia respecto a la fila leída (antes de los triggers), así que una fila antigua con un dato inválido se puede editar en los demás.
  - Una ruta anidada (`contacto->correo`) revisa el valor de `contacto` como quedaría, con sus otras claves. Una regla en un atributo anidado (`{"name": "contacto->correo", "type_column": "atrib", …}`) revisa ese valor, llegue por la ruta o dentro del objeto entero.
  - Una columna `TEXT`, `KEY` o `MEMO` con reglas no recibe un objeto ni una lista (`MSG_VALIDATE_NOT_TEXT`), tampoco por una ruta (`email->a`). Números, booleanos, fechas, nulos y `[]byte` pasan a las reglas como llegan. Los demás tipos y las columnas sin reglas no cambian.
  - El error envuelve `ErrInvalidData` con el mensaje de `validator` (`invalid data: the field email must be a valid email`); se comprueba con `errors.Is`. No se escribe nada y, si el comando abrió su transacción, se revierte con las filas que ya había escrito.
  - No se revisan `db.Sql`, las filas ya guardadas ni los valores por omisión de la base. Un campo oculto (`Hiddens`) no viene en la fila leída: se revisa siempre que el dato lo traiga, y con una ruta anidada solo se ve esa parte del objeto.
- **Triggers**: `TriggerFunction func(tx *Tx, old, new et.Json) error` para `Before/After × Insert/Update/Delete` (en `Model` o por `Command`), y scripts JS (`jwf`) registrados con `DefineBeforeInsert(name, code, version)`, `DefineBeforeUpdate(name, code, version)`, etc. (se guardan como `[]*jwf.Script`; uno con el mismo `name` se reemplaza) En el script los registros son `OLD` y `NEW` (`new` es palabra reservada de JavaScript), por ejemplo `NEW.estado = "revisado";`. Un error en un trigger aborta el comando y, si el comando abrió su propia transacción, la revierte.
- **Campos calculados**: `DefineCalcFunc(name, fn)` en Go y `DefineCalc(name, script)` en JS, que recibe la fila como `item` (por ejemplo `item.inicial = item.name.substring(0, 1);`).
- **Campos de agrupación** (`template.go`, 2026-11-03): `DefineTemplate(name, plantilla)` o, en un `Define` en JSON, una columna `{"name", "type_column": "template", "type_data": "text", "template": "Código: {{code|upper}}, {{name}}; Clase: {{clase.name|default:\"Sin clase\"}}"}` (se definen al final, después de las relaciones). El texto se arma en Go al leer cada fila, igual en todos los drivers. Un campo de la plantilla es una columna, un atributo, un `rollup` o un `master`/`detail` (con su ruta; en una lista, el primer elemento); vacío o nulo da `""`. Formatos encadenables: `date[:layout]`, `datetime[:layout]` (layouts de Go), `number[:decimales]` y `currency[:decimales]` (`.` de miles, `,` decimal, redondeo desde la mitad), `upper`, `lower` y `default:"texto"`. Sale sin select (todas las columnas) o cuando se pide; si se pide solo, la consulta trae los campos que usa (también una relación) y los quita de la respuesta. No se guarda (en un insert o update se ignora), no se filtra ni se ordena por él (`MSG_TEMPLATE_NOT_FILTERABLE`) y solo aplica a una consulta de un modelo (sin joins). Al definirla se validan sus campos (en un modelo con `SourceField` no estricto un nombre desconocido es un atributo) y formatos (`MSG_TEMPLATE_FIELD_NOT_FOUND`, `MSG_TEMPLATE_FORMAT_UNKNOWN`); una plantilla no usa otra.
- **Campos tag** (`tag.go`, 2026-12-22, F-72 tarea 38 de core-studio/ilumina): `Model.DefineTag(name, TagConfig)` o, en un `Define` en JSON, una columna `{"name", "type_column": "tag", "type_data": "any", "tag": {method, url, params, headers, body, result, timeout, default, test}}` (se definen al final, con las plantillas). `method` GET (vacío)·POST·PUT·PATCH·DELETE; `url` empieza con `http(s)://` o con una `{{variable}}` (la base), sin espacios; `params` = nombre en la url → plantilla (`{{campo}}`, `{{auth.x}}`); `headers` y `body` con plantillas (un texto que es solo una `{{x}}` conserva el tipo del valor); `result` la ruta del valor en la respuesta JSON (`result.estado`, posiciones de listas por número; vacía = la respuesta entera, o su texto si no es JSON); `timeout` 1–60 s (10); `default` el valor cuando el consumo falla. Al definirla se valida todo y que cada `{{campo}}` sea una columna o atributo del modelo (no una relación, plantilla u otra tag), o `{{auth.x}}`; una plantilla no usa una tag. Se calcula **solo si el select la nombra** (en una consulta de un modelo, sin joins, ni en count/exists), trae los campos que usa y los quita (si el select solo tiene tags y plantillas, también la primera columna); no se filtra ni se ordena por ella (`MSG_TAG_NOT_FILTERABLE`); no se guarda. Tras leer las filas, los consumos van en paralelo (`TAG_CONCURRENCY` = 8) con su tiempo límite y sin caché; uno que falla (HTTP no 2xx, tiempo, ruta que no está, url inválida) da `default` (nil sin él) y se escribe en el log; la consulta sigue. Los valores de la url se escapan (ruta o query según dónde estén; la `{{variable}}` del inicio va tal cual). **Token**: solo explícito, `Query.Auth(et.Json{"Authorization": …})`, `QueryOptions.Auth` en `QueryUntrusted` y `.auth({...})` en el envoltorio; sin él, las `{{auth.x}}` quedan vacías (un header vacío no se envía). Hosts: cualquiera. **Prueba**: `Model.TestTag(name, values, auth)` corre el consumo y guarda `{values, ok, status, value, response (2 KB), error, tested_at}` en `Column.Tag.Test` (persiste con la definición); `Model.TestTagConfig(config, values, auth)` prueba sin guardar; las dos responden `{method, url (sin la query), status, ok, value, response, error}` (el error de Go solo si la config no vale o el campo no es una tag). Pruebas `jsql/tag_test.go` y `drivers/test/tag_test.go` (sqlite).

## 8. Consultas y comandos JSQL sobre la `DB` (`jquery.go`)

`DB.Query(json)` / `DB.QueryTx(tx, json)` reciben una consulta o un comando JSQL (un descriptor JSON) independiente de un modelo: el modelo se indica en el propio JSON (`from`). Según la clave principal, el descriptor es un comando (`insert`, `update`, `delete`, `upsert`, `bulk`), una definición (`define`) o una consulta (`select`, `from`); se revisan en ese orden, sin distinguir mayúsculas, y un descriptor con dos comandos o sin ninguna de esas claves devuelve error. El descriptor se traduce a las mismas estructuras de `jsql` (`Query`, `Command`, `Define`), así que sigue las reglas de `SourceField`, `RETURNING` y triggers de las secciones anteriores.

En `from` va el modelo, como objeto `{database, schema, model}` (forma estándar) o como texto `schema.tabla`; sin esquema, la tabla se busca en todos los esquemas de la `DB` y debe ser única. Con esquema, una tabla que el proceso no definió se lee del catálogo de la base (§5.4), también para los comandos: `insert`, `update`, `delete`, `upsert` y `bulk` corren sobre ella sin triggers ni validaciones propias del modelo, solo con los scripts que traiga el descriptor.

### 8.1 Comandos

Cada comando va bajo una clave con su nombre y contiene:

| Clave                                         | Uso                                                                                                                                                                | Comandos                             |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------ |
| `from`                                        | Modelo destino: `{database, schema, model}` o `schema.tabla`.                                                                                                      | todos                                |
| `data`                                        | Valores a guardar: un objeto (`insert`, `update`, `upsert`) o una lista de objetos (`bulk`). Los campos sin columna van a `SourceField`.                           | `insert`, `update`, `upsert`, `bulk` |
| `where`                                       | Condiciones con el formato de §6. En `upsert` nunca puede estar vacío.                                                                                             | `update`, `delete`, `upsert`         |
| `limit`                                       | Máximo de filas afectadas: sin enviar, `DB_RECORD_LIMIT` con tope de 1000; `0`, todas las que cumplen `where`.                                                     | `update`, `delete`, `upsert`         |
| `before_insert`, `after_insert`               | Listas de scripts JavaScript (goja) que corren antes y después de cada insert; cada uno es el código como string o `{name, code, language, version, description}`. | `insert`, `bulk`, `upsert`           |
| `before_update`, `after_update`               | Ídem, antes y después de actualizar cada registro.                                                                                                                 | `update`, `upsert`                   |
| `before_delete`, `after_delete`               | Ídem, antes y después de eliminar cada registro.                                                                                                                   | `delete`                             |
| `before_insert_update`, `after_insert_update` | Ídem, tanto si el `upsert` inserta como si actualiza.                                                                                                              | `upsert`                             |

```json
{
  "update": {
    "from": { "schema": "public", "model": "users" },
    "data": { "name": "Cesar Galvis" },
    "where": [
      { "id": { "eq": 1 } },
      { "and": { "status": { "eq": "active" } } }
    ],
    "limit": 100,
    "before_update": ["NEW.updated_by = 'api';"]
  }
}
```

| Comando  | Comportamiento                                                                                                                               | Resultado                                |
| -------- | -------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------- |
| `insert` | Inserta un registro con `data`.                                                                                                              | El registro insertado.                   |
| `bulk`   | Inserta un registro por cada objeto de `data`; los triggers corren por registro.                                                             | Los registros insertados.                |
| `update` | Actualiza los registros que cumplen `where` con `data`, hasta `limit`; los atributos se fusionan en `SourceField` sin borrar los existentes. | Los registros actualizados.              |
| `delete` | Elimina los registros que cumplen `where`, hasta `limit`.                                                                                    | Los registros eliminados.                |
| `upsert` | Si ningún registro cumple `where`, inserta `data`; si alguno lo cumple, actualiza esos registros con `data`, hasta `limit`.                  | Los registros insertados o actualizados. |

En los scripts, los registros están en `NEW` (con los valores que se van a guardar; en `before_*` sus cambios se guardan) y `OLD` (el registro antes del cambio, vacío en un insert), como en §7.

### 8.2 Consultas y definiciones

- **Consulta**: `from` (obligatorio) más las claves de §5.4. Cada clave admite también su forma SQL: `select` (= `selects`), `group by` / `group_by` (= `groups`), `having` (= `havings`), `order by` / `order_by` (= `orders`), `left join` / `right join` / `full join` (= `left_join`…). Además acepta `offset` y las claves `and` / `or` de primer nivel, que agregan condiciones con ese conector después del `where`. El resultado son las filas de la consulta.
- **Definición**: `define` con la estructura `Define` (§4.1) en JSON (`schema`, `name`, `columns`, `primary_keys`, `source_field`, `details`, `masters` —también se lee `master`—, `rollups`…). Define el modelo, crea la tabla si no existe y devuelve la definición del modelo.

### 8.3 Administración (`admin.go`)

Un descriptor con `drop`, `truncate`, `create` o `alter` borra, vacía o administra usuarios (se revisa después de los comandos de §8.1 y antes de `define`):

| Descriptor | SQL que genera |
| --- | --- |
| `{"drop": {"model": "schema.modelo"}}` | `DROP TABLE` (con la tabla del modelo si la `DB` lo conoce, que además lo olvida) |
| `{"truncate": {"model": "schema.modelo"}}` | `TRUNCATE TABLE` (sqlite: `DELETE FROM`) |
| `{"drop": {"schema": "nombre", "cascade": true}}` | `DROP SCHEMA … [CASCADE]` (la `DB` olvida sus modelos) |
| `{"truncate": {"schema": "nombre"}}`, `{"truncate": {"database": "<la de la conexión>"}}` | un `TRUNCATE TABLE` de las tablas de `information_schema.tables` del schema, o de todos los schemas de usuario |
| `{"drop": {"database": "nombre"}}` | `DROP DATABASE` |
| `{"create": {"user": "nombre", "password": "x"}}`, `{"alter": {"user": "nombre", "password": "x"}}` | `CREATE`/`ALTER USER … WITH PASSWORD` (mysql `IDENTIFIED BY`, mssql `LOGIN … WITH PASSWORD =`) |
| `{"drop": {"user": "nombre"}}` | `DROP USER` (mssql `DROP LOGIN`) |

`"if_exists": true` agrega `IF EXISTS` donde el motor lo tiene. postgres y josefina generan todo; mysql y mssql, modelos, bases y usuarios; sqlite y oracle, solo modelos. Lo que un motor no tiene responde `MSG_ADMIN_UNSUPPORTED`; un descriptor sin `model`/`schema`/`database`/`user`, `MSG_ADMIN_INVALID`. El resultado es `{op, <tipo>: nombre, ok: true}`. Josefina exige ser el administrador y responde `409` para un modelo en uso, la base de la sesión, el administrador o el propio usuario (josefina spec §6.5). `TestAdmin` de `drivers/test`.

### 8.4 Programas: `steps` (`program.go`)

Un descriptor `steps` corre una lista de pasos en **una sola transacción** (la de `QueryTx` o una nueva que se confirma al final; cualquier error la deshace). Pruebas: `TestProgram` y `TestProgramSubqueryLimit` (`drivers/test/program_test.go`).

```json
{ "steps": {
  "const": { "LIMITE": 500 },
  "vars":  { "cliente_id": "c1" },
  "max_steps": 10000,
  "do": [
    { "as": "pedidos", "select": ["id", "total"], "from": "ventas.pedidos",
      "where": [{ "cliente_id": { "eq": "{{cliente_id}}" } }], "limit": "{{LIMITE}}" },
    { "for": { "range": "{{pedidos}}", "value": "p" }, "do": [
      { "if": { "data": "{{p}}", "where": [{ "total": { "eq": 0 } }] }, "then": [{ "continue": true }] },
      { "update": { "from": "ventas.pedidos", "data": { "estado": "facturado" }, "where": [{ "id": { "eq": "{{p.id}}" } }] } }
    ]},
    { "return": { "procesados": "{{pedidos}}" } }
  ]
}}
```

- **Pasos.** Un paso es cualquier descriptor de §8 (consulta, comando, `define`, administración, incluso otro `steps`) o un paso de control: `if`, `for`, `set`, `break`, `continue`, `return`, `error`, `script`. El programa se valida antes de correr: cada paso es un objeto, la profundidad no pasa de 32, ningún `as`, `set`, `key`, `value` o `var` usa el nombre de una constante (`MSG_STEPS_CONST`) y `break`/`continue` están dentro de un `for`. Más de `max_steps` pasos ejecutados (10000 por defecto) es `MSG_STEPS_MAX`.
- **Variables y constantes.** Antes de ejecutar cada paso se aplica `Bind` con `vars` y `const` (las constantes ganan). En un descriptor de §8 no se reemplazan los scripts (`before_*`, `after_*`): un valor llega a un script por `NEW`/`OLD`/`vars`, nunca escrito en su código. Una variable desconocida queda como texto.
- **`as` / `one`.** Guardan el resultado del paso en una variable: las filas (lista) o, con `"one": true`, la primera fila (`nil` sin filas).
- **`set`** asigna (`{"set": {"total": "{{p.total}}"}}`), con variables y subconsultas resueltas; no hay aritmética. **`return`** fija lo que devuelve el programa (un objeto es una fila, una lista de objetos son filas, otro valor va en `{value}`); sin `return`, el resultado del último paso. **`error`** aborta con su texto (con variables) y deshace la transacción.
- **`if`** `{value|data|query, where, match, exists}` con `then` y `else` (listas de pasos): `value` se evalúa con `et.EvaluateValue` (la condición sobre el nombre `value`; `{field: "x"}` se lee de las variables), `data` con `et.EvaluateObject` (un objeto; una lista se trata como filas) y `query` corre la consulta en la transacción y evalúa sus filas. Con filas: `match` `"any"` (por defecto) o `"all"`; sin filas no se cumple ninguno. `exists: true|false` compara si alguna fila cumple el `where` (sin `where`, si hay filas). Un único comando escrito dentro del objeto `if` (`insert`, `update`…) es su `then` cuando no hay `then`.
- **`for`** con sus formas de Go, siempre con tope `max` (por defecto `DB_RECORD_LIMIT`; pasarlo es `MSG_FOR_MAX`): `range` sobre una lista (`key` índice, `value` elemento), un objeto (claves ordenadas) o un entero `n` (`0..n-1`); contador `{var, from, to, step}` (`to` excluido, `step` entero distinto de 0, también negativo); `while` (condiciones sobre las variables con `EvaluateObject`, revisadas antes de cada vuelta, con las variables aplicadas en cada una; `key` es el número de vuelta). `break` y `continue` actúan sobre el ciclo más cercano. `key`, `value` y `var` solo existen dentro de `do` (al salir recuperan su valor anterior); `set` escribe en las variables de afuera.
- **Subconsultas como valor.** En los valores de un paso, un objeto con solo las claves `query` (un descriptor con `from`) y `one` se reemplaza por su resultado, en la transacción del programa: con una sola columna, la lista de sus valores (sirve para `in`); si no, la lista de filas; con `"one": true`, la primera fila o su único valor. Sin `limit` propio, más de `DB_RECORD_LIMIT` filas es un error (`MSG_SUBQUERY_MAX`) en lugar de cortar. Se resuelven en Go, no en SQL; solo dentro de un programa.
- **`script`** corre JavaScript con `jwf` y los bindings estándar, el `Wrapper` de la `DB`, `TX` (la transacción del programa: lo que escriba el script debe ir en ella), `vars` (las variables: lo que el script cambie queda) y `consts` (una copia). El código no pasa por `Bind`. Su último valor es el resultado del paso (`as`).
- **No incluido:** subconsultas en SQL (`IN (SELECT …)`): los cinco drivers devuelven cada fila de una consulta como un objeto (sqlite con `json_object`, postgres con `_source` como un JSON) y MySQL no admite `LIMIT` dentro de un `IN`, así que exige un generador de subconsultas por motor; las subconsultas en Go cubren el caso con un tope explícito. Tampoco hay aritmética, funciones de usuario ni `while` sin tope: para eso, `script` y los flujos de jwf.

### 8.5 Entrada no confiable: `QueryUntrusted` (`untrusted.go`, F-67)

`DB.Query` confía en quien lo llama: un descriptor puede traer scripts, administración, `define` y programas, y llegar a cualquier tabla. Para JSQL que viene de fuera del servicio (un cliente, un agente) está `DB.QueryUntrusted(sql, QueryOptions)` (y `QueryUntrustedTx`), que corre el mismo parser con un `guard`:

- Rechaza, salvo que se habiliten, los scripts `before_*`/`after_*` y los pasos `script` (`AllowScripts`), `drop`/`truncate`/`create`/`alter` (`AllowAdmin`), `define` (`AllowDefine`; aun habilitado, solo en un esquema de `Schemas` o que la `DB` ya tenga, nunca sobre un modelo ya definido y, desde el 2026-12-19, con las reglas `validate` de sus columnas (F-75) topadas: `values` con a lo sumo `MaxIn` elementos y `pattern` de a lo sumo 1000 caracteres, `MSG_UNTRUSTED_RULE`) y `steps` (`AllowPrograms`). `MSG_UNTRUSTED_DENIED`, `MSG_UNTRUSTED_REDEFINE`.
- `from` y el `to` de un join: nunca un esquema del sistema (`pg_*`, `information_schema`, `mysql`, `sys`, `performance_schema`); una tabla que este proceso no definió solo en los esquemas de `Schemas` (vacío: solo modelos definidos). `MSG_UNTRUSTED_SCHEMA`. `Authorize(model, op)` se llama por cada modelo que lee (`select`) o escribe (`insert`, `update`, `delete`, `upsert`, `bulk`); su error se devuelve tal cual.
- Los `Hiddens` del modelo no pueden aparecer en `select`, `where`/`and`/`or`, `having`, el `on` de un join, `order by`, `group by`, un agregado, un `{"field": …}`, una búsqueda que los incluya ni el `_source` entero de un modelo con ocultos (`MSG_UNTRUSTED_HIDDEN`). Desde el 2026-12-19 tampoco se escriben: el `data` de `insert`, `update`, `upsert` y `bulk` (cada fila) no puede traer un oculto, una ruta `oculto->…` ni un `_source` con un oculto dentro (`MSG_UNTRUSTED_HIDDEN`), salvo `AllowHiddenWrite` (falsa por omisión). `DB.Query` los sigue escribiendo.
- Topes: `limit` ≤ 0 o mayor que `MaxRows` (por omisión `DB_RECORD_LIMIT` o 1000) pasa a `MaxRows`; `update` y `delete` exigen `where` (`MSG_UNTRUSTED_WHERE`) y tocan a lo sumo `MaxRows` filas (`limit: 0` incluido); `bulk` con más de `MaxRows` filas falla; `in`/`not_in` con más de `MaxIn` valores y una búsqueda de más de `MaxSearch` caracteres fallan (`MSG_UNTRUSTED_LIMIT`); `max_steps` y el `max` de un `for` se topan en `MaxSteps` (1000) y un programa que pasa de `Timeout` (30 s) falla en el paso siguiente (`MSG_UNTRUSTED_TIMEOUT`).
- Relaciones (desde el 2026-12-03): con el SQL ya armado (el driver llena `Details`, `Masters` y `Rollups` desde los `select`), `guard.checkRelations` rechaza más de `MaxRelations` relaciones en una consulta (10) y una relación más honda que `MaxDepth` (2: la consulta del descriptor es el nivel 0, sus relaciones el 1 y las relaciones que piden los `select` de esas, el 2) con `MSG_UNTRUSTED_LIMIT`, y llama `Authorize(model, "select")` por el modelo de cada detalle, maestro (y su puente) y rollup. Las consultas de las relaciones llevan el guard un nivel más abajo (`guard.child`). Cada padre carga a lo sumo `MaxDetailRows` filas de un detalle, un maestro o un rollup de fila (100): por lotes, el `IN` de 500 padres pide `MaxDetailRows × padres + 1` filas y, si las pasa, se carga padre por padre con `LIMIT MaxDetailRows` (`batchRowsCapped`); la página que muestra la relación se corta de esas filas, así que una página más allá del tope sale vacía. Los rollups agrupados (`count`, `sum`, `avg`, `min`, `max`) dan una fila por padre y no se topan. `DB.Query` carga como antes (sin tope por padre).
- Errores de la base (desde el 2026-12-03): un error del driver (de la consulta, del comando, de sus relaciones o del `COMMIT`) llega como `MSG_UNTRUSTED_SQL` («the database could not run the request (ref <ULID>)»), sin nombres de tablas ni columnas; el error completo va al log (`logs.Errorf`) con la misma referencia y `errors.Unwrap` lo devuelve al servicio (por ejemplo, para responder 409 a una llave duplicada). Los errores de validación de jsql y los del guard siguen tal cual (nombran solo lo que pidió quien llama). `DB.Query` devuelve el error del driver como antes.
- Un modelo leído del catálogo por un `DB.Query` anterior (`reflectModel`) no cuenta como definido: su esquema debe estar en `Schemas`, también cuando el `from` no trae esquema.

## 9. Drivers

El driver recibe un `Model` para el DDL, un `Query` para el SQL de consulta y un `Command` para el SQL de comando:

```go
type Driver interface {
	UseSchema() bool                                                    // true: tabla schema.nombre; false: schema_nombre
	CreateDB(connection *ConnectParams, timeout ...time.Duration) error // crea la base de la conexión si no existe
	DropDB(db *DB, timeout ...time.Duration) error                      // elimina la base de los params si existe
	Connect(db *DB, timeout ...time.Duration) (*sql.DB, error)
	ExistModel(db *sql.DB, model *Model, timeout ...time.Duration) (bool, error)
	Load(model *Model, timeout ...time.Duration) (string, error)        // DDL: tablas y sus elementos
	Drop(model *Model, timeout ...time.Duration) error                  // elimina la tabla del modelo
	Query(query *Query, timeout ...time.Duration) (string, error)       // SQL de consulta
	Command(command *Command, timeout ...time.Duration) (string, error) // SQL de comando: INSERT, UPDATE, DELETE
}
```

- Cada driver vive en `jsql/drivers/<nombre>/`, se registra en `init()` con `jsql.Register(nombre, driver)` y se importa por efecto lateral (`_ "github.com/cgalvisleon/et/jsql/drivers/postgres"`).
- El driver solo **genera SQL** (y abre la conexión); ejecutarlo, manejar transacciones y correr los triggers es trabajo del núcleo.
- **Timeout:** cada método recibe un `timeout` opcional y el driver arma su contexto con `jsql.TimeoutContext(timeout...)`: sin timeout o con `0` no hay límite, así que la operación nunca falla por timeout; con un valor mayor falla con `context.DeadlineExceeded` al vencerse. El núcleo pasa el `Timeout` de `ConnectParams` (`DB.timeout`). `Load`, `Query` y `Command` solo generan SQL y no lo usan.
- `CreateDB` y `DropDB` (expuestos como `jsql.CreateDB(connection, timeout...)` y `jsql.DropDB(db, timeout...)`, que antes cierra el pool) son idempotentes. En postgres, mysql y mssql crean/eliminan la base `database` desde la base del servidor (`postgres`, sin base, `master`), y `Connect` usa `CreateDB`; en sqlite crean/borran el archivo (con sus `-wal` y `-shm`); en oracle el servicio no se crea ni se elimina desde una conexión: `CreateDB` solo comprueba que responde y `DropDB` devuelve `MSG_DRIVER_CANNOT_DROP_DB`. Probado en los cinco drivers (`TestCreateDropDB`).
- **Nombre de tabla** (`Model.Table`): lo asigna el núcleo al crear el modelo y en `Model.Init`, según `Driver.UseSchema()`. Con esquemas (postgres, mssql) es `schema.nombre`; sin ellos (sqlite, mysql, oracle) es `schema_nombre`, en la base o el usuario de la conexión. El esquema es obligatorio en `Define` (`MSG_SCHEMA_REQUIRED`). En sqlite, una tabla de antes de v1.0.36 (llamada solo `nombre`) se renombra a `schema_nombre` al iniciar su modelo. Los drivers arman el SQL con `Table` (`From.Table`); mssql cita sus partes como `[schema].[nombre]`.
- **`IndexApplier`** (opcional, `search.go`, 2026-11-14): `ApplyIndexes(model, timeout...) error` lleva la tabla a los índices que no pueden quedar solo en `Load` (las búsquedas en cada idioma y los de método `trgm`, §6.1): crea los que faltan, rehace los inválidos y borra los huérfanos de búsqueda de jsql, él mismo, sentencia por sentencia y fuera de transacción. El núcleo lo corre en cada `Init` (salvo `DB_SEARCH_INDEXES=off`) y desde `DB.ApplySearchIndexes`. Lo implementan postgres (`CONCURRENTLY`, candado de sesión), mysql (`ALGORITHM=INPLACE`, `GET_LOCK`) y josefina (corre su `LoadIndexes` en una transacción, para no heredar el de postgres).
- **`Indexer`** (opcional, `search.go`): `LoadIndexes(model, timeout...) (string, error)` da el DDL idempotente de esos índices, que el núcleo corre en una transacción; se usa solo si el driver no es `IndexApplier`. Lo implementa josefina (los `trgm` como índice ordenado); postgres y mysql lo dejaron por `IndexApplier` el 2026-11-14.
- **`LikeSearch`** (opcional, `search.go`): `LikeSearch() bool` pide al generador de Postgres la forma `LIKE` de `search` (`jsql.SearchByLike(model)`); lo implementa josefina.
- **`Describer`** (opcional, `connection.go`): `Describe(db, model, timeout...) ([]DescribedColumn, error)` lee las columnas (`name`, `type`) de `model.Table` del catálogo; vacío = la tabla no existe. Lo usa `DB.modelOf` para un `from` de una tabla no definida (§5.4); los drivers arman la lista con `jsql.DescribeRows`. postgres (`information_schema.columns`, sin distinguir mayúsculas), sqlite (`pragma_table_info`), mysql (`information_schema.columns` con `column_type` de la base de la conexión), mssql (`INFORMATION_SCHEMA.COLUMNS`, `(max)` en el tipo) y oracle (`ALL_TAB_COLUMNS` del esquema actual, `NUMBER(p,s)`); josefina hereda el de postgres.
- La conexión se describe con `jsql.Connection` (`ID`, `SetId`, `GetParams`, `SetDatabase`, `GetDatabase`, `SetPassword`; los drivers la implementan completa; `josefina` usa la de Postgres, `PgConection`), creada según `DB_DRIVER` en `conection.go`.

| Driver                           | Constante        | Estado                                                                 |
| -------------------------------- | ---------------- | ---------------------------------------------------------------------- |
| `postgres` (`lib/pq`)            | `DriverPostgres` | Completo.                                                              |
| `sqlite` (`modernc.org/sqlite`)  | `DriverSqlite`   | Completo; `RIGHT JOIN` y `FULL JOIN` nativos (SQLite 3.39 o superior). |
| `oracle` (`go-ora/v2`)           | `DriverOracle`   | Completo, para Oracle 19c o superior (probado en 23ai Free). Ver §9.1. |
| `mysql` (`go-sql-driver/mysql`)  | `DriverMysql`    | Completo, para MySQL 8.0 o superior (probado en 8.4). Ver §9.2.        |
| `mssql` (`microsoft/go-mssqldb`) | `DriverMssql`    | Completo, para SQL Server 2022 o superior (probado en 2022). Ver §9.3. |
| `josefina` (`lib/pq`)            | `DriverJosefina` | Completo, sobre el protocolo de Postgres de Josefina con `language=jql`. Ver §9.4. |

### 9.1 Particularidades del driver Oracle

- **Nombres**: tablas y columnas se crean como identificadores entre comillas y en minúscula (`"public_users"."_source"`), así conservan el nombre del modelo y admiten `_source` o `_idx`. En Oracle un esquema es un usuario, así que jsql no lo usa: la tabla es `schema_nombre` en el esquema de la conexión.
- **Tipos**: el JSON se guarda en `CLOB` con `CHECK (... IS JSON)`; `BOOL` es `NUMBER(1)`, que en los resultados JSON vuelve como `true`/`false`; `ANY` es `VARCHAR2(4000)`.
- **Comandos**: Oracle no devuelve filas con `RETURNING`, así que `Command` genera un bloque PL/SQL que ejecuta el DML, recoge los `ROWID` afectados y devuelve esas filas con `DBMS_SQL.RETURN_RESULT`. El `DELETE` abre el cursor antes de borrar.
- **`SourceField`**: el `UPDATE` fusiona los atributos con `JSON_MERGEPATCH`, que conserva los hermanos anidados; un valor `null` en `data` **borra** la llave, en lugar de guardar `null` como en Postgres. Por la misma razón, las columnas con valor `NULL` no aparecen en el `result`.
- **Literales**: los textos de más de 1000 caracteres se parten en `TO_CLOB('…') || TO_CLOB('…')` para no pasar el límite de 4000 bytes por literal (`ORA-01704`). Oracle guarda `''` como `NULL`.
- **Consultas**: `LIKE` no distingue mayúsculas (`UPPER(x) LIKE UPPER(v)`); la paginación usa `OFFSET … ROWS FETCH NEXT … ROWS ONLY`; `ON UPDATE CASCADE` no existe y se omite; no se crean índices sobre LOB ni un segundo índice sobre una columna ya indexada.

### 9.2 Particularidades del driver MySQL

- **Esquemas**: en MySQL un esquema es otra base de datos, así que jsql no lo usa: la tabla es `schema_nombre` en la base de la conexión (`Load` no crea esquemas). Tablas y columnas van entre backticks. `Connect` crea la base de `DB_NAME` si no existe.
- **Tipos**: `SourceField` y las columnas JSON son `JSON`; `BOOL` es `TINYINT(1)`, que en los resultados vuelve como `true`/`false`; `DATETIME` es `DATETIME(6)`; `ANY` es `TEXT`. No se indexan columnas `TEXT`, `BLOB` ni `JSON`.
- **Comandos**: MySQL no tiene `RETURNING`; la conexión usa `multiStatements` y cada comando es un lote: el DML y un `SELECT` de la fila por su llave primaria (el `DELETE` hace el `SELECT` antes de borrar).
- **Escapes**: MySQL usa `\` como carácter de escape dentro de las cadenas, así que el driver escapa `\` además de `'`.
- **`SourceField`**: el `UPDATE` fusiona los atributos con `JSON_SET` (conserva los `null`) y crea antes los objetos padre de las rutas anidadas.
- **Comandos sin modelo**: un `Command` cuyo `From` no resuelve a un modelo (tabla escrita a mano) devuelve error en MySQL (`command without model`); postgres, sqlite y oracle lo ejecutan.
- **Búsqueda** (§6.1): `MATCH … AGAINST (… IN BOOLEAN MODE)` con un índice `FULLTEXT` cuando todos los campos de la búsqueda son columnas de texto; si no, `LIKE`. El texto web se traduce a modo booleano (`+palabra`, `-palabra`, `+"frase"`, grupos `(…)` para `or`), sin los operadores de ese modo dentro de las palabras.
- **Consultas**: `FULL JOIN` no existe en MySQL y devuelve `mysql.ErrFullJoin`. En consultas agrupadas, los campos seleccionados se envuelven en `ANY_VALUE`, porque `only_full_group_by` no reconoce la expresión JSON del `GROUP BY`. `LIKE` compara en minúsculas.

### 9.3 Particularidades del driver SQL Server

- **Nombres**: tablas y columnas van entre corchetes (`[schema].[tabla]`); sin esquema se usa `dbo`. `Connect` crea la base de `DB_NAME` si no existe y `Load` crea el esquema.
- **Tipos**: `SourceField` y las columnas JSON son `NVARCHAR(MAX)` con `CHECK (ISJSON(...) = 1)`; `BOOL` es `BIT`; `DATETIME` es `DATETIME2`; `ANY` es `NVARCHAR(4000)`. No se indexan columnas `MAX` ni `NVARCHAR(4000)`.
- **Resultados**: SQL Server no tiene una función que arme objetos JSON conservando los tipos, así que el driver construye el JSON de cada fila como texto (`STRING_ESCAPE` para los textos, números, `true`/`false`, fechas ISO 8601) y lee los atributos de `SourceField` con `OPENJSON` para conservar su tipo.
- **Comandos**: cada comando es un lote con `SET NOCOUNT ON`: el DML y un `SELECT` de la fila por su llave primaria (el `DELETE` hace el `SELECT` antes de borrar).
- **`SourceField`**: el `UPDATE` fusiona los atributos con `JSON_MODIFY` y crea antes los objetos padre; como en Oracle, un valor `null` **borra** la llave.
- **Comandos sin modelo**: como MySQL, un `Command` sin modelo devuelve error (`command without model`).
- **Consultas**: la paginación usa `OFFSET … ROWS FETCH NEXT … ROWS ONLY`, que exige un `ORDER BY` (`ORDER BY (SELECT NULL)` si la consulta no tiene); `IS [NOT] DISTINCT FROM` requiere SQL Server 2022.

### 9.4 Particularidades del driver Josefina

- Paquete `jsql/drivers/josefina` (`DriverJosefina`): Josefina (base de datos de documentos del espacio de trabajo) habla el protocolo de PostgreSQL en su `PG_PORT` y entiende SQL con su lenguaje `jql`, que la conexión elige con `options=-c language=jql`. El driver embebe al de Postgres: el SQL es el mismo salvo dónde viven los atributos, y la conexión es la de `lib/pq` con `PgConection` (por omisión `sslmode=disable`; usar `require` con un usuario de Josefina sin verificador SCRAM).
- **Atributos en la raíz** (2026-10-28; spec de Josefina §22, D52–D54): Josefina es una base de documentos, así que un `ATTRIB` de un modelo con `SourceField` se guarda en la raíz del documento y no dentro de `_source`. El driver implementa `jsql.RootAttribs` y el generador de Postgres pregunta `jsql.AttribsAtRoot(model)`: `WHERE`/`ORDER BY`/`GROUP BY` nombran el atributo por su nombre citado o su ruta (`A."color"`, `A."meta"->'a'->>'b'`, con los mismos *casts* que dentro de `_source`); `INSERT` lo escribe como campo propio (`"lastName"`, objetos y listas como `jsonb`); `UPDATE` hace `SET "color" = …` y, para una ruta, `"meta" = jsonb_set(COALESCE("meta", '{}'), …)` (si el mismo `data` trae la raíz entera —un update lleva el registro fusionado—, las rutas se aplican sobre ese valor); el `SELECT` sin campos y `RETURNING` leen la fila con `to_jsonb(<alias o tabla>)` sin `jid` ni los ocultos, unida a las columnas; `Load` no crea `_source`. `IsStrict` lo sigue aplicando `jsql` (un modelo estricto descarta lo que no es columna). El modelo y la aplicación no cambian: contra Postgres los atributos siguen en `_source`.
- **Búsqueda** (§6.1, 2026-11-14): `LIKE` (el driver implementa `jsql.LikeSearch`) y sin índice. La extensión `fulltext` de Josefina no se alcanza desde jsql: su `CREATE INDEX` por SQL solo acepta `btree`/`hash`, `gist` e `ivfflat`, sin expresiones (no hay forma de pedir `method: fulltext.text`), y `fulltext.match(campo, 'a b')` busca en un solo campo, solo se manda al motor sobre una columna de la tabla (no sobre una concatenación) y rechaza un texto con comilla simple. El índice `trgm` es un índice ordenado de la columna (`Josefina.LoadIndexes`).
- Josefina no crea bases por SQL: `Connect` y `CreateDB` solo comprueban que la base exista (se crea con la API de Josefina). Desde el 2026-10-28 borra modelos (`Drop` es el de Postgres, `DROP TABLE IF EXISTS`) y bases: `DropDB` manda `DROP DATABASE IF EXISTS` desde otra base del mismo Josefina (`admin_database` de los parámetros, por omisión `josefina`), porque Josefina no borra la base de la sesión. Antes respondían `MSG_DRIVER_CANNOT_DROP_DB` y `josefina.ErrCannotDrop`, que ya no existe.
- Lo que PostgreSQL verifica y Josefina no (el padre de una llave foránea, una llave primaria compuesta repetida) lo verifica el lenguaje de Josefina al insertar, leyendo antes de escribir.
- Probado con `jsql/drivers/test` contra un nodo de Josefina (`JOSEFINA_HOST`, `JOSEFINA_PORT` (5433, el clúster de docker compose), `JOSEFINA_SSLMODE` (`require`), `JOSEFINA_USER`, `JOSEFINA_PASSWORD`, `JOSEFINA_DATABASE`): `TestCatalog` 106 de 106 (el caso de `RemoveModel` espera `ErrCannotDrop`), `TestInsertUpdate`, `TestJoinGroupHaving`, `TestFieldValue`, `TestCreateDropDB`, `TestMemoryMatchesSql` y `TestAttribsAtRoot` (atributos, rutas, update anidado, ocultos y modelo estricto en cada motor; en Josefina, además, el documento guardado sin `_source`). Cada corrida usa un schema nuevo (`jsql_t<n>`): Josefina no borra schemas.

## 10. Conexión y configuración

`jsql.Load()` (base `DB_NAME`) o `jsql.LoadTo(dbName, hostName...)` leen el entorno con `envar`; `jsql.ConnectTo(ConnectParams)` recibe los parámetros explícitos.

| Variable | Uso | Defecto |
| --- | --- | --- |
| `DB_DRIVER` | Driver: `postgres`, `sqlite`, `oracle`, `mysql` o `mssql` | `postgres` |
| `DB_HOST`, `DB_PORT` | Servidor | `localhost`; 5432 (postgres), 1521 (oracle), 3306 (mysql), 1433 (mssql) |
| `DB_USER`, `DB_PASSWORD`, `DB_NAME` | Credenciales y base (en Oracle, el _service name_, p. ej. `FREEPDB1`; en sqlite, el archivo) | `test` (`root` mysql, `sa` mssql) / `josephine` (`josephine.db` sqlite) |
| `DB_SSLMODE` | TLS (postgres) | `disable` |
| `DB_SSL`, `DB_SSL_VERIFY` | TLS (oracle) | `false`, `true` |
| `DB_APP_NAME` | Nombre de la aplicación en la conexión (postgres, sqlite) | `josephine` |
| `DB_POOL_MAX_OPEN`, `DB_POOL_MAX_IDLE`, `DB_POOL_LIFETIME`, `DB_POOL_IDLE_TIME` | Pool (minutos en `LIFETIME` e `IDLE_TIME`); todas las conexiones. Sin ellos: sqlite 10, los demás los del driver (3, 1, 30, 2) | 10 / del driver |
| `DB_RECORD_LIMIT` | Límite de filas por consulta | 1000 |
| `DB_SEARCH_LANG` | Idioma de una búsqueda sin `lang`: código ISO o configuración del motor (§6.1) | `spanish` (hasta el 2026-11-14, `simple`) |
| `DB_SEARCH_INDEXES` | `off` (`false`, `0`, `no`) no crea ni borra índices de búsqueda al iniciar un modelo; se aplican con `DB.ApplySearchIndexes` (§6.1) | `on` |
| `DB_IS_DEBUG` | Registra el SQL generado (también con `DEBUG=true`; `LoadTo` lo pasa en `ConnectParams.IsDebug`, que `newDB` lee desde el 2026-10-27) | `false` |
| `MAX_AUDIT_LOG` | Entradas de auditoría por modelo | 1000 |
| `DB_REFLECT_TTL` | Segundos que se guarda un modelo leído del catálogo (`reflectModel`) antes de leerlo de nuevo; también `DB.SetReflectTTL`. `DB.ForgetModel(schema, nombre)` olvida uno, definido o leído, sin tocar su tabla (`RemoveModel` la **borra**); `DB.ForgetReflected(schema)` olvida los reflejados de un esquema (`""`: todos) | `0` (nunca) |

## 11. Utilidades

- `jsql.DefineSeries(db, schema)` → `*Series`: consecutivos y códigos (`SetSeries`, `GetSeries`, `DeleteSeries`, `GenSerie`, `GenValue`; `GenSerieTx`/`GenValueTx` dentro de una transacción, la que debe usar un trigger por script: en sqlite, escribir fuera de ella espera para siempre la única conexión). En scripts: `genSerie(tag, tx?)`, `genValue(tag, tx?)` y `db.series(schema)`. **Desde v1.0.56 (2026-12-24, F-89):** `GenSerie`/`GenValue` bloquean primero la fila del tag en su transacción (`UPDATE … SET tag = tag`; sin `tx`, una propia que confirman), así dos llamadas concurrentes no leen el mismo valor (antes daban codes repetidos: `TestSeriesConcurrent`). `Series.SyncSeries(tag, format, model)` sube la serie al `code` mayor de la tabla con el prefijo del formato (nunca la baja), `CodeOnInsert(model, tag)` registra el `BeforeInsert` que pone el `code` vacío y `DefineCode(tag, format, model)` hace las tres cosas (sin modelo, solo `NewSeries`). Las series del proceso: `UseSeries(s)`, `NewSerie`, `GenSerie`, `GenSerieTx` (sin `UseSeries`, `MSG_SERIES_NOT_DEFINED`; tag vacío, `MSG_SERIES_TAG_REQUIRED`).
- **Políticas de lectura** (`readpolicy.go`, v1.0.56, 2026-12-24, F-89): `DB.QueryRead(value, ReadPolicy{Schemas, Deny, Messages}, opts)` / `QueryReadTx`: un descriptor (objeto o texto JSON) con `from` y sin claves de comando (`insert`, `update`, `delete`, `upsert`, `bulk`, `drop`, `truncate`, `create`, `alter`, `define`, `steps`) corre con `QueryUntrusted`, solo `select`, solo en `Schemas` (sin mayúsculas que importen), nunca en `Deny` (`esquema.tabla`) ni en un catálogo del motor (`pg_*`, `information_schema`…); el `Authorize` de `opts` se suma; `Options(opts)` cierra scripts, admin, define, programas y escrituras ocultas. `ReadQuery` y `Authorize` sueltos para quien arma su propio `QueryOptions`. `Messages` cambia los textos (`MSG_READ_*` por omisión). Pruebas `drivers/test/readpolicy_test.go` y `series_test.go` (sqlite y postgres).
- `Bind(source, vars)` (`helpers.go`): aplica variables `{{nombre}}` a un json (`"{{x}}"` toma el valor tal cual; dentro de un texto, su texto; una lista se expande dentro de otra; `{{user.id}}` es una ruta; las desconocidas quedan igual). `BindWrapper()` es su versión para goja (`jsql.bind`). No es para SQL escrito a mano.
- Helpers (`helpers.go`): `SQLParse` (reemplaza `$1`…`$N` por los argumentos escapados en una sola pasada; `$10` no se confunde con `$1`), `Quoted`, `EscapeSQLString`, `RowsToItems`, `ArgWhitAs` (`campo:alias`), `ArgWhitSchema` (`schema.tabla`), `AddAuditLog`.
- Estados (`define.go`): `ACTIVE`, `ARCHIVED`, `CANCELED`, `OF_SYSTEM`, `FOR_DELETE`, `PENDING`, `APPROVED`, `REJECTED` (+ `IN_PROCESS`, `FAILED`).

## 12. Brechas entre la especificación y el código

Revisado el 2026-10-12 contra el código y la batería de `jsql/drivers/test` (`go test -count=1 -v .`), con los cinco motores disponibles: postgres 15, sqlite, Oracle 23ai Free (`gvenzl/oracle-free:slim`), MySQL 8.4 y SQL Server 2022, en contenedores desechables con las credenciales por defecto de la batería (SQL Server necesita la base `jsql` creada antes).

| Batería | sqlite | postgres | oracle | mysql | mssql |
| --- | --- | --- | --- | --- | --- |
| `TestCatalog` (103 casos) | 102 pasan, 1 omitido | 102 pasan, 1 omitido | 102 pasan, 1 omitido | 102 pasan, 1 omitido | 102 pasan, 1 omitido |
| `TestInsertUpdate`, `TestJoinGroupHaving` | pasan | pasan | pasan | pasan | pasan |
| `TestWrapper` | pasa | pasa | — | — | — |
| `TestCreateDropDB` | pasa | pasa | pasa (§9: solo comprueba el servicio) | pasa | pasa |

El caso omitido es `Load`/`LoadTo`, que lee el entorno. `go build ./...` y `go vet ./...` pasan. `TestCatalog` solo escribe `result/` con `-update` (B7).

**Cerradas el 2026-10-12:**

- **B3:** `Define` lee los maestros en `masters` (como `details` y `rollups`) y sigue aceptando `master` (`Define.UnmarshalJSON`).
- **B4:** la batería corrió completa contra SQL Server 2022 por primera vez: pasa.
- **B7:** `TestCatalog` solo escribe `result/*.json`, `result/*.sql` y `result/summary.md` con `-update`; un motor no disponible conserva en el resumen su `result/<driver>.json` anterior.
- **B8:** `TestCreateDropDB` corre en los cinco drivers (en sqlite `DropDB` ahora respeta un timeout vencido; en Oracle comprueba que `CreateDB` responde y `DropDB` devuelve `MSG_DRIVER_CANNOT_DROP_DB`).
- **B9:** `LoadDb` reconstruye la conexión desde `params` (su `driver` es el tipo de conexión, así funciona con un driver registrado con otro nombre), la `DB` con `newDB`, sus esquemas, modelos y `audit_log`. No la inicia: falta `Init` para conectar.
- **B10:** `et.SafeData` se serializa como lista (y lee también la forma vieja `{data: [...]}`); `ToJson` de un modelo y de la base dan `audit_log` como lista (`SafeData.All`).
- **B11:** `conn.id` existe en todos los drivers, como dicen el test y `jsql.d.ts`.
- **B12:** §9 se corrigió: el esquema es obligatorio en `Define`. En sqlite, una tabla con el nombre de antes de v1.0.36 (`nombre`) se renombra sola a `schema_nombre` al iniciar su modelo si la nueva no existe (`Sqlite.ExistModel`), sin perder datos.
- **B13:** postgres, oracle, mysql y mssql leen `DB_POOL_MAX_OPEN`, `DB_POOL_MAX_IDLE`, `DB_POOL_LIFETIME` y `DB_POOL_IDLE_TIME` (`jsql.Pool`, embebido en sus conexiones) y los pasan en `GetParams` cuando valen más de 0; sin ellos, el driver usa sus valores (3, 1, 30 y 2). sqlite sigue con los suyos (10).

**Revisado el 2026-10-14** (sin correr la batería; `go build` y `go vet` pasan): `Model`/`Query`/`Command` suman `WhereByJson([]et.Json)` (condiciones en JSON, `et.ToWheRes`); `Query.AddCondition` y `Command` usan `et.AddCondition` (pone `AND` si la condición no trae conector y no es la primera); en el wrapper, `where` de modelo, consulta y comando recibe un objeto o una lista (`toWhere`) y se quitaron `and`/`or` (`jsql.d.ts`: `JsqlWhereItem`); `Wrapper` suma `toJsMap` (`ToJsMapWrapper`); `update`/`delete` propagan `Debug` a la consulta de filas. Se detectó B14.

**Revisado el 2026-10-15** con la batería completa en los cinco motores (contenedores desechables): `TestCatalog`, `TestInsertUpdate`, `TestJoinGroupHaving`, `TestCreateDropDB` y el nuevo `TestFieldValue` pasan; `TestWrapper` falla en sqlite y postgres por B14 (ver abajo). Se corrigió la recursión `Model.Query` ↔ `Model.query` (desde `454e6bc` todo `model.Query(json)` reventaba la pila).

**Revisado el 2026-10-27** (condiciones en rollups): `Rollups` y `QueryRollups` suman `Where []*et.Condition` (JSON como lista de condiciones), `DefineRollup(..., where ...*et.Condition)`, `DefRollup.Where`, `Rollups.QueryRollups()` (lo usan los cinco drivers) y `where` en `defineRollup` del wrapper. `TestCatalog` suma dos casos en §3 (where con valor fijo y con campo de la fila; `OR` rechazado y round trip JSON): pasa en sqlite, postgres y josefina; oracle, mysql y mssql no estaban disponibles (omitidos). Se abre B15. El mismo día se reagruparon los archivos del paquete (24 → 13, solo se movió código): `conection.go` (hoy `connection.go`) absorbe `driver.go`, `tester.go` y `jsql.go`; `db.go` absorbe `schema.go`, `tx.go` y `event.go`; `define.go` absorbe `column.go`; `model.go` absorbe `trigger.go`; `relation.go` (antes `detail.go`) absorbe `master.go`; `query.go` absorbe `query_star.go`; `helpers.go` absorbe `condition.go`. Con eso, `TestCatalog`, `TestInsertUpdate`, `TestJoinGroupHaving`, `TestFieldValue`, `TestCreateDropDB`, `TestStepScript` y `TestWrapper` pasan en sqlite, postgres y josefina (`TestWrapper` solo corre en sqlite y postgres).

**Revisado el 2026-10-27** (mejoras de la revisión del paquete): `DB.Schemas` y el `AuditLog` con lock (`getModel` ya no crea el esquema que busca: solo `getSchema` al definir); las definiciones de un modelo se serializan (`muDef`) y reemplazan sus mapas y su slice de columnas en vez de escribir en ellos (copia al escribir); relaciones por lotes y errores propagados (§2.3); `quoted` del núcleo con enteros sin signo, punteros y JSON citado para listas y tipos desconocidos (antes iban con el `%v` de Go); los cálculos `CALC` reutilizan un runtime de goja por consulta (`jwf.Runner`); `Rollups.OrderBy`; el modelo escribe sus maestros en `masters` y también en `master` (lo lee core-studio) y lee los dos; `conection.go` pasó a `connection.go`. Pruebas unitarias sin base en `jsql/jsql_test.go` (`go test -race ./jsql/`). La batería pasa en sqlite, postgres y josefina; oracle, mysql y mssql no estaban disponibles. Sigue sin haber agrupación general de condiciones con paréntesis en un `where` (no hay forma de pedirla en la API).

**Revisado el 2026-10-27** (revisión del núcleo `et`, ver `et/spec.md` §7): un `where` JSON con una condición sin conector después de la primera armaba SQL inválido (`... AND x = 1 A.y = 2`): `et.ToConditions` le pone ahora `AND`. `between`/`not_between` con `[min, max]` o `{min, max}` desde JSON devolvían `""` (SQL roto): los cinco drivers leen el rango con `et.ToBetween` y uno ilegible da `1 = 0`. El `AuditLog` del `DB` y del modelo se recorta con `et.SafeData.Trim` (antes borraba la entrada recién agregada al llegar a `MAX_AUDIT_LOG`). Nuevo `TestMemoryMatchesSql` (`drivers/test/evaluate_test.go`): el mismo where da las mismas filas en SQL y en memoria (precedencia, sin conector, `like`, `between`); con toda la batería pasa en los seis motores: sqlite, postgres, josefina, oracle, mysql y mssql (contenedores desechables `jsql-oracle`, `jsql-mysql`, `jsql-mssql`).

**Revisado el 2026-10-28** (atributos en la raíz con el driver josefina, §9.4): `jsql.RootAttribs` / `jsql.AttribsAtRoot` y el generador de Postgres con los atributos en la raíz cuando el driver lo pide; nuevo `TestAttribsAtRoot`; el resumen de `TestCatalog` tenía la tabla por sección sin la columna `josefina` (los valores se corrían una columna). Batería verde en sqlite, postgres (16, contenedor desechable) y josefina, con `TestCatalog` 106 de 106 en los tres y `TestAttribsAtRoot` comprobando `_source` en postgres y la raíz en josefina; oracle, mysql y mssql no estaban disponibles (sus drivers no cambiaron).

**Revisado el 2026-10-28** (administración en JSON, §8.3): `admin.go` con `drop`/`truncate` de modelos, schemas y bases y `create`/`alter`/`drop` de usuarios en el dialecto de cada motor; el driver josefina borra modelos y bases (§9.4). `TestAdmin` pasa en sqlite y Josefina, y la batería completa de `drivers/test` contra Josefina y sqlite (postgres no se corrió: la base local del espacio de trabajo no se toca).

**Revisado el 2026-11-05** (`from` sobre cualquier tabla, §5.4 y §9): `Describer` en los cinco drivers, `DB.reflectModel` y `MSG_FROM_SCHEMA_REQUIRED`; nombres repetidos en el `select` dan `MSG_SELECT_DUPLICATED` (antes un valor pisaba al otro sin error). Nuevo `TestReflectModel` (una segunda `DB` que no definió nada consulta, cruza, inserta, actualiza, hace upsert y borra sobre las tablas de la primera; atributos de `_source` incluidos) y `TestTypeDataOf` (`jsql/describe_test.go`, sin base: tipos de los cinco catálogos). La batería completa pasa en sqlite y postgres; oracle, mysql, mssql y josefina no estaban disponibles, así que su `Describe` está sin probar contra el motor.

**Revisado el 2026-11-05** (programas, §8.4): `steps` con `const`/`vars`, `as`/`one`, `set`, `return`, `error`, `if` (`value`, `data`, `query`, `match`, `exists`, atajo), `for` (`range`, contador, `while`, `break`, `continue`, `max`), subconsultas como valor y `script`. `TestProgram` y `TestProgramSubqueryLimit` pasan en sqlite y postgres, con la batería completa; oracle, mysql, mssql y josefina no estaban disponibles (el programa no genera SQL propio: usa los descriptores de §8 de cada driver). Las subconsultas en SQL quedan fuera (ver §8.4).

**Revisado el 2026-11-14** (búsqueda fulltext, §6.1; cierra B16): operador `search`, `searches` en los modelos, relevancia, `jsql.Indexer` para los índices de tablas existentes y `pg_trgm`. `TestSearch` y los dos casos `search` de `TestMemoryMatchesSql` pasan en sqlite, postgres (16), oracle (23ai Free), mysql (8.4) y mssql (2022), en contenedores desechables; la batería completa de `drivers/test` pasa en sqlite, postgres, mysql y mssql, y en oracle todo salvo `TestTemplate`, que falla antes de llegar a lo nuevo (su SQL a mano `SELECT * FROM jsql_tpl_types` no cita el nombre que Oracle guarda en minúsculas: `ORA-00942`; no se tocó). Josefina no se pudo probar con la batería: el nodo actual (imagen `josefina:local` del 2026-11-12) rechaza el `ddlLock` que `Load` de postgres antepone desde el 2026-11-01 (`function hashtext does not exist`), así que todo `Init` de una tabla nueva falla en josefina, también en las pruebas que no son de búsqueda (`TestFieldValue`, `TestInsertUpdate`…). Con el DDL corrido a mano sin el candado, en una prueba descartada, la forma `LIKE` de josefina encontró lo mismo que los demás motores (palabras, `-`, `or`, frase, texto vacío, `%` escapado) y su `LoadIndexes` creó el índice `trgm` como `BTREE`.

**Revisado el 2026-11-14 (full_text)** (§5.4, §6.1, §9, §10): el atributo `full_text` (`full_text_lang`, `full_text_langs`) de los modelos como la búsqueda `full_text`; la clave `search` de una consulta JSQL (texto o `{text, lang}`), `Query.Search` y `.search` en scripts, con `AND` sobre todo el `where` y orden por relevancia sin `orders`; `MSG_FULLTEXT_UNDEFINED`; el idioma por búsqueda y por condición como código ISO (`jsql.SearchConfig`), por omisión `spanish`; un índice por idioma (`langs`); los índices en línea (`IndexApplier`: `CONCURRENTLY` en postgres, `ALGORITHM=INPLACE` en mysql) con candado de sesión, rehaciendo los inválidos y borrando los huérfanos; `DB_SEARCH_INDEXES=off` y `DB.ApplySearchIndexes`; el nombre **JSQL** del formato. Probado en contenedores desechables (postgres 16, mysql 8.4, Oracle 23ai Free `gvenzl/oracle-free:23-slim-faststart`, SQL Server 2022; puertos altos, borrados al final): `TestFullText` y `TestSearch` pasan en sqlite, postgres, oracle, mysql y mssql. `TestFullText` comprueba en los cinco la definición y el JSON de `full_text`, `search` como texto y con `{text, lang}`, el operador con idioma, `AND` sobre un `where` con `or`, la relevancia automática (postgres y mysql: el de más apariciones primero), `orders` explícito, `Query.Search`, `Count`, `DB.Query` y `MSG_FULLTEXT_UNDEFINED`; en postgres, además, el idioma ISO traducido (`motor` encuentra `motores` en `es` y no en `xx`, que cae a `simple`; `pump` encuentra `pumps` en `en`), un idioma inválido que llega al SQL como `'simple'`, dos GIN con `full_text_langs` (spanish y english, ambos `indisvalid`), `EXPLAIN` usando el del idioma pedido y un `Seq Scan` en `fr` (sin índice), el huérfano borrado al cambiar los campos y al quitar un idioma, dos índices de otro origen con nombre parecido (`…_fts_manual` GIN y `…_fts_deadbeef` btree) que no se borran, un índice marcado inválido (`UPDATE pg_index SET indisvalid = false`) que se rehace con otro oid, `DB_SEARCH_INDEXES=off` que no crea el índice y `ApplySearchIndexes` que sí, con `pg_stat_progress_create_index` mostrando `CREATE INDEX CONCURRENTLY` mientras una transacción con `ROW EXCLUSIVE` lo hace esperar y otra sesión inserta sin bloquearse; en mysql, un solo `FULLTEXT` para dos idiomas, el huérfano borrado al cambiar los campos, uno de otro origen que se queda, `off` y `ApplySearchIndexes`. Pruebas sin base: `TestSearchConfig`, `TestDefineFullText`, `TestFullTextJson`, `TestWithFullText` (`jsql/search_test.go`) y `SearchValue` en `et` (`go test -race ./et/ ./jsql/`). La batería completa de `drivers/test` pasa en sqlite, postgres, mysql y mssql, y en oracle todo salvo `TestTemplate` (falla conocida, ver el bloque de B16; no se tocó). Josefina quedó fuera por decisión del usuario: su driver ahora implementa `IndexApplier` corriendo su `LoadIndexes` como antes, sin probar. Decisiones conservadoras: (1) el candado de los índices es `pg_try_advisory_lock` reintentado y con otra llave que `ddlLock`, porque esperar en `pg_advisory_lock` deja abierta una instantánea por la que esperaría el `CREATE INDEX CONCURRENTLY` del otro servicio (interbloqueo); (2) el `timeout` de la conexión no se aplica a las construcciones, para no dejar índices inválidos en tablas grandes; (3) un huérfano exige el patrón `_fts_<8 hex>` **y** la forma (GIN sobre `to_tsvector` en postgres, `FULLTEXT` en mysql); los `trgm` que dejan de pedirse no se borran; (4) MySQL no tiene construcción sin bloqueo de escrituras para `FULLTEXT`: `LOCK=SHARED` es lo menos bloqueante; (5) Postgres y MySQL dejaron de ser `Indexer` (no se puede correr `CONCURRENTLY` en la transacción del núcleo); (6) la lista ISO es la de `pg_ts_config` de Postgres 16, y seis de esas configuraciones no existen en versiones anteriores (una consulta en ese idioma fallaría allí). Pendiente: regenerar `codeEditor/etgo.dts` del webapp de core-studio y usar `search` en core-studio (otro repositorio, cuando se pida). **Actualizado el 2026-11-14**: hecho en core-studio (`helpers.QueryOf`/`ListOf` pasan `search`, seis modelos con `full_text`, el webapp manda `{text, lang}`) y `etgo.dts` regenerado. `TestSearchIndexesLock` (`drivers/test/searchlock_test.go`, postgres) prueba lo que antes estaba simulado: tres servicios con su propio `*jsql.DB` arrancando a la vez contra el candado sobre una tabla de 50 000 filas (ninguno falla; un GIN válido por idioma) y un `CREATE INDEX CONCURRENTLY` cancelado con `pg_cancel_backend` en la fase `building index`, que deja el índice inválido y el siguiente arranque rehace; estable en cinco corridas seguidas contra postgres 16 desechable.

**Revisado el 2026-12-02** (seguridad e inyección, F-67; plan en `features/data/jsql-seguridad.json`): entrada nueva `QueryUntrusted` (§8.5) y arreglos que con una entrada válida dan el mismo SQL: MySQL escapa `\` en los argumentos de `DB.Sql` (`sqlParseFor`) y en `admin.go` (`mysqlText`/`mysqlIdent`; una tabla desconocida en `drop`/`truncate` va entre comillas invertidas); `Quoted` de INT/FLOAT en los cinco drivers y `QuotedAs` de mysql, mssql y oracle escriben solo números (`jsql.NumberLiteral`; lo demás va citado o `NULL`); un valor `et.AGGREGATE` solo toma un campo (`jsql.IsFieldRef`, si no `NULL`); `Model.init` valida con `^[A-Za-z0-9_]+$` el esquema, el nombre, las columnas `COLUMN`, las llaves, índices y FK (`MSG_DDL_NAME_INVALID`), y los defaults INT/FLOAT/BOOL se citan por tipo en los cinco drivers (el texto de sqlite escapa `'`); postgres y sqlite ya no pegan crudo un ATTRIB en un join cuyo primer from no tiene `_source` (S17: se lee de la fuente de su modelo, y un nombre que no es `a` o `a->b` va como identificador citado); `ReadOnlyQuery` envuelve la consulta con un salto de línea antes de `)`, revisa siempre el plan contra `forbiddenCalls` (`query_to_xml`, `table_to_xml`, `cursor_to_xml`, `ts_stat`, `ts_rewrite`, `dblink*`, `pg_advisory*`, `set_config`, `pg_terminate_backend`, `pg_cancel_backend`, `pg_read_*`, `pg_ls_*`, `lo_*`…, `MSG_READONLY_CALLS`), acepta `ReadOnly.Role` (`SET LOCAL ROLE`) y corre en una conexión propia que hace `pg_advisory_unlock_all()` al terminar; postgres y josefina conectan con `standard_conforming_strings=on`; MySQL deja apagar `MultiStatements` (`DB_MULTI_STATEMENTS=false` o `multi_statements` en los params; entonces fallan los comandos que devuelven filas); `DB.ToJson()` y `getParams()` del wrapper muestran la contraseña como `***` (`LoadDb` de un `***` toma la del entorno); `DB_DEBUG_VALUES=false` cambia los literales de texto del log por `'?'` y no registra el JSON de consultas y comandos; `jwf.SetScriptTimeout`/`JWF_SCRIPT_TIMEOUT` interrumpe un script con `vm.Interrupt` (sin límite por omisión); el formato `decimal` de una plantilla se topa en 100 decimales. Compatibilidad: `TestCatalog -update` en sqlite y postgres da el mismo SQL que antes del cambio (comparado como multiconjunto de líneas, quitando `_idx`, UUID y fechas, que cambian en cada corrida); mysql, mssql, oracle y josefina no estaban disponibles (`t.Skip`). Pruebas nuevas: `jsql/security_test.go` (sin base) y `drivers/test/security_test.go` (sqlite; `TestReadOnlyHardening` en postgres), `jwf.TestScriptTimeout`.

**Revisado el 2026-12-03** (F-67, pendientes de B18 y B19): topes de relaciones en `QueryUntrusted` (`MaxRelations`, `MaxDepth`, `MaxDetailRows`; `Authorize` por sus modelos), `MSG_UNTRUSTED_SQL` para los errores del driver en la ruta no confiable, `DB_REFLECT_TTL`/`SetReflectTTL`/`ForgetReflected`, un modelo reflejado que no cuenta como definido en `QueryUntrusted` y el verificador SCRAM en `create`/`alter user` de Postgres. Compatibilidad: `TestCatalog -update` en sqlite y postgres (16, contenedor desechable) da el mismo SQL que la línea base tomada antes del cambio (mismo método que el 2026-12-02). Pruebas nuevas: `TestAdminPostgresScram` (sin base), `TestUntrustedRelations`, `TestUntrustedSQLError`, `TestReflectedModels` (sqlite) y `TestAdminScramPostgres` (postgres: `pg_authid` guarda el verificador, el usuario entra con su contraseña, el log con `log_statement=all` no la tiene).

**Brecha:** abiertas B17 y B20 (seguridad, F-67, abajo); B18 y B19 cerradas el 2026-12-03. B16 cerrada el 2026-11-14 (abajo). Cerradas el 2026-10-27: B5 (driver para josefina, §9.4), B14 y B15.

**B17 (F-67, S19):** `sqlParse` sustituye `$N` también dentro de un literal del SQL escrito a mano (`'precio $1'`); no se cambió porque altera el SQL de entradas que hoy funcionan. Quien llama `DB.Sql` no debe poner `$N` en sus literales.

**B18 (F-67, S14), cerrada el 2026-12-03:** en `QueryUntrusted` cada padre carga a lo sumo `MaxDetailRows` filas de un detalle, un maestro o un rollup de fila, y un select resuelve a lo sumo `MaxRelations` relaciones a `MaxDepth` niveles (§8.5). Sigue abierto en `DB.Query`, que carga todos los hijos de un lote antes de paginar (sin tope, por compatibilidad).

**B19 (F-67, S19), cerrada el 2026-12-03:** (1) los errores del driver llegan a quien llama `QueryUntrusted` como `MSG_UNTRUSTED_SQL` con una referencia, y el detalle va al log (§8.5); `DB.Query` sigue devolviendo el error del driver; (2) los modelos reflejados se vuelven a leer del catálogo cuando pasan de `DB_REFLECT_TTL` segundos (`DB.SetReflectTTL`; 0 por omisión: nunca, como antes) y `DB.ForgetReflected(schema)` los olvida (§10); (3) `create`/`alter user` en Postgres manda el verificador SCRAM-SHA-256 (`scramVerifier`, salt aleatoria de 16 bytes, 4096 vueltas, como lo calcula Postgres 10+) en lugar de la contraseña, así que ni el log del servidor (`log_statement`) ni `pg_stat_activity` la tienen y el usuario entra con la misma contraseña; una contraseña que ya es un hash (SCRAM o `md5…`) o que no es ASCII (Postgres la normaliza con SASLprep, que no se reimplementó) va como antes. Josefina sigue recibiendo la contraseña en texto (guarda lo que recibe como contraseña); MySQL ya reescribe las contraseñas en sus logs y SQL Server no registra sentencias por omisión. Se descartó `SET log_statement = 'none'`: pide superusuario, no cubre `log_min_duration_statement` ni el log de una sentencia que falla y en un pool afecta a la conexión que vuelve.

**B20 (F-67, límites conocidos):** (1) el chequeo de funciones de `ReadOnlyQuery` ve solo lo que el plan muestra: una función de usuario (plpgsql) que corre SQL por dentro no se detecta; la defensa real es `ReadOnly.Role` con un rol de solo `SELECT`; (2) el escapado de `\` en MySQL supone el modo por omisión (sin `NO_BACKSLASH_ESCAPES`; con él, una barra se guardaría doble); (3) TLS sigue `disable` por omisión (decisión del usuario): se activa con `DB_SSLMODE=verify-full` (postgres, josefina) y `DB_SSL`/`DB_SSL_VERIFY` (oracle); (4) el wrapper JS conserva `close`, `load*`, `connect*` y `dropDB` (decisión: la entrada no confiable no acepta scripts); (5) cerrada el 2026-12-03: `QueryUntrusted` limita las relaciones de un `select` y llama `Authorize` por ellas (§8.5); (6) un error de un trigger Go del modelo, o de lo que este consulte por su cuenta fuera de la consulta o el comando del descriptor, no pasa por `MSG_UNTRUSTED_SQL`; (7) un servidor Postgres anterior a 10, o un cliente que no hable SCRAM, no puede entrar con un usuario creado por `create user` (el verificador es SCRAM).

**B16, búsqueda fulltext (plan aprobado el 2026-11-14; cerrada el 2026-11-14, ver §6.1).** Lo implementado sigue el plan con estas decisiones:

- **Índices en tablas existentes:** `Load` solo corre para una tabla nueva, así que los índices de búsqueda (y los `trgm`) no van en `Load` sino en la interfaz opcional `jsql.Indexer.LoadIndexes`, que el núcleo corre en cada `Init`. En postgres el DDL lleva `IF NOT EXISTS` y el `ddlLock`; en mysql se consulta `information_schema.statistics`. Probado: una búsqueda agregada a un modelo cuya tabla ya existía crea su índice y `EXPLAIN` lo usa (`Bitmap Index Scan on jsql_test_legacy_fts_fts_<hash>` en postgres, `type: fulltext` en mysql).
- **Nombre del índice con hash** de su expresión (postgres) o de sus columnas (mysql): si la búsqueda cambia, se crea otro índice que coincide con la consulta; el anterior no se borraba solo (desde el bloque `full_text`, se borra como huérfano).
- **Josefina con `LIKE`** (la opción conservadora; el plan pedía su extensión `fulltext`): verificado en el código de Josefina (`internal/ext/sql`) que `fulltext.match` solo se manda al motor cuando sus argumentos son columnas de la tabla base o constantes (`extCall.pushable`: no acepta la concatenación de campos), que rechaza un texto con comilla simple, que la extensión debe estar instalada en la base (si no, la consulta falla) y que el `CREATE INDEX` de su SQL no acepta expresiones ni otro método que `btree`/`hash`, `gist` e `ivfflat` (no hay cómo pedir `fulltext.text` desde jsql). Usarla haría falta un cambio en Josefina (p. ej. `USING gin` → `fulltext.text`).
- **mysql:** `MATCH` solo cuando todos los campos de la búsqueda son columnas de texto; con un atributo, o un campo suelto, `LIKE` (InnoDB pide un `FULLTEXT` con exactamente esas columnas). Un grupo solo de excluidas no encuentra nada en `BOOLEAN MODE`.
- **`LIKE` con la sintaxis web completa** (no solo palabras unidas con `AND`): también `-excluida` (`NOT`, a salvo de `NULL`), frase y `or`, para que el mismo texto dé lo mismo en todos los motores salvo partes de palabras y raíces.
- **El campo de búsqueda solo va en `where` (operador `search`) y en `orders`**; en `select`, `group by`, `having` o con otro operador es un error, en lugar de un SQL que no tiene sentido.
- **`trgm` en `LoadIndexes`**, no en `Load`, para que también llegue a tablas existentes; en josefina es un índice ordenado y en mysql, mssql, oracle y sqlite el índice de siempre.
- **Pendiente:** la fase opcional de `unaccent` (no se hizo); regenerar `codeEditor/etgo.dts` del webapp de core-studio (`node scripts/et-go-dts.mjs ../../../et`, otro repositorio: no se tocó); usarlo en core-studio cuando se pida; el `ddlLock` contra Josefina (arriba).

Plan original: hoy solo existe `like` (`ILIKE`/`LIKE`, sin índice que lo acelere: `ddlIndexes` crea `HASH` o `BTREE`) y el SQL directo con `db.Sql`. Plan:

- **Definición:** `searches` en `Define`, en el JSON del modelo y en `model.DefineSearch(name, lang, fields...)`: `{"name": "fts", "fields": ["name", "description", "tags"], "lang": "simple"}`. `name` es un campo virtual (no crea columna, solo el índice); `fields` admite columnas y atributos de `SourceField`; `lang` por omisión es `DB_SEARCH_LANG` y si no, `simple` (no quita plurales, pero sirve para códigos y nombres; `spanish` se pide por búsqueda).
- **Operador `search`** (`et.SEARCH`, `jsql.Search`): `{"fts": {"search": "bomba agua -sumergible"}}` sobre una búsqueda definida (sus campos y su índice) o `{"name": {"search": "bomba"}}` sobre un campo suelto (sin índice). El texto sigue la sintaxis web: palabras, `"frase"`, `-excluir`, `or`. Se agrega por la lista del comentario de `et.Operator`: constantes, `ToOperator` y constructor (`et/condition.go`), `applyOpSearch` en `et/evaluate.go` (en memoria: todas las palabras, sin mayúsculas ni tildes), `et/spec.md` §3.2, los drivers, `jsql/catalog.go`, `jsql/wrapper.go` (`search(...)`), `jsql/jsql.d.ts` (`JsqlOperator`, `searches`) y los tests.
- **Relevancia:** `"orders": [{"fts": false}]` ordena por el puntaje frente al término de la condición `search` de esa búsqueda; sin esa condición se ignora.
- **Por motor:**
  - postgres: `to_tsvector(lang, coalesce(a,'') || ' ' || …) @@ websearch_to_tsquery(lang, $v)`, índice `CREATE INDEX IF NOT EXISTS … USING GIN (to_tsvector(…))` en `Load` (se aplica también a tablas existentes; la expresión del índice y la de la consulta deben ser idénticas, comprobado con `EXPLAIN`) y orden con `ts_rank`.
  - mysql: `MATCH(a, b) AGAINST($v IN BOOLEAN MODE)`, `FULLTEXT INDEX` (solo columnas; un atributo de `SourceField` cae a `LIKE`) y orden por el mismo `MATCH`.
  - josefina: su extensión `fulltext` (`fulltext.match(campo, 'a b')`, índice `method: fulltext.text`, activada por base; spec de Josefina §13.9). Verificar si `jql` acepta la concatenación de varios campos; si no, `LIKE`.
  - mssql, oracle y sqlite: `LIKE` por palabra unido con `AND`, sin índice ni relevancia (su fulltext pide catálogos, Oracle Text o tablas virtuales FTS5 con triggers, fuera de `Load`).
- **Fases:** (1) operador en `et/et` con sus tests; (2) `searches` en `jsql` y la resolución del campo virtual en `query.go`; (3) driver postgres (condición, GIN, `ts_rank`; el término siempre citado con `Quoted`, nunca concatenado); (4) mysql; (5) josefina y el fallback de mssql, oracle y sqlite; (6) scripts (`wrapper.go`, `jsql.d.ts`, regenerar `etgo.dts` del webapp de core-studio); (7) `TestSearch` en `drivers/test` en los seis motores (encuentra, excluye con `-`, relevancia en postgres, índice creado en una tabla existente); (8) documentación: §6 y una sección de búsqueda aquí, `et/spec.md` §3.2, `et/CLAUDE.md`; (9) `pg_trgm`: `"method": "trgm"` en `indexes` para que `ILIKE '%x%'` use índice (`CREATE EXTENSION IF NOT EXISTS pg_trgm`, independiente del fulltext).
- **Fase 2 (opcional):** `"unaccent": true` por búsqueda (pide `CREATE EXTENSION unaccent`, con permisos sobre la base).
- **Después, cuando se pida:** usarlo en core-studio y workflows (la búsqueda de las listas manda `{fts: {search}}` en lugar de `like` sobre un campo).

**Revisado el 2026-10-27 (drivers, plan de estabilidad fase 0):** `Count()` ya no emite `ORDER BY`/`LIMIT` en postgres y sqlite (un `OrderBy` sobre una columna sin agrupar hacía fallar el `COUNT(*)` en postgres; los otros tres ya retornaban antes); oracle compara `is`/`is_not` con valor con `DECODE(a, b, 1, 0)`, seguro ante `NULL` como el `IS NOT DISTINCT FROM`/`<=>` de los demás; la cadena de conexión de postgres (una sola `chain(params, database)`) escapa usuario, contraseña y base con `net/url` (una contraseña con `@`, `/` o `#` la rompía), igual que la de josefina; `SUM` de un `et.AGGREGATE` lleva `COALESCE(…, 0)` también en postgres y sqlite; `between`/`in` citan con el `Quoted` del driver (un `bool` salía como `true` y una fecha no pasaba por el formato del motor). `TestCatalog` suma el caso "count con order by". Batería verde en sqlite, postgres, oracle, mysql y mssql (josefina pendiente de revisión aparte).

**B15, cerrada el 2026-10-27:** el `where` de un rollup rechazaba `OR` porque los drivers no agrupan condiciones y `llave AND a OR b` mezclaba filas de otros padres. Ahora las llaves se repiten en cada término `OR` (`rollupConditions`, §2.3); `TestCatalog` («DefineRollup con where or») lo comprueba por lotes y fila por fila.

**B14, cerrada el 2026-10-27:** un `where` de un script perdía su condición. `et.ToWhere` tomaba los valores de un objeto `{campo: {op: valor}}` (perdía el nombre del campo) y no reconocía un `*et.Condition` (`jsql.eq(...)`), y `whereByJson` ignoraba el error de `ToWheRes`: la consulta leía todas las filas y un `update`/`delete` tocaba todas. Ahora `ToWhere` da una condición por llave del objeto (con `where` primero), acepta `*Condition`, `[]*Condition`, `WheRes` y listas de cualquiera de ellos, y `Query`/`Command.whereByJson` guardan el error y la operación falla al correr (`Command.err`). `TestToWhere` (`et/towhere_test.go`) y `TestWrapper` pasan en sqlite y postgres.

