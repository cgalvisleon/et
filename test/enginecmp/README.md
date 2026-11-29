# enginecmp

La misma carga sobre **et/store**, **Pebble** (`github.com/cockroachdb/pebble/v2`) y **bbolt** (`go.etcd.io/bbolt`)
para comparar sus números (tarea 42 de F-23). Es un módulo Go aparte (`github.com/cgalvisleon/et/test/enginecmp`,
con `replace github.com/cgalvisleon/et => ../..`) para que `et` no dependa de Pebble ni de bbolt: no está en `go.work`
y se compila con `GOWORK=off`.

```bash
cd test/enginecmp
GOWORK=off go build -o /tmp/enginecmp .
/tmp/enginecmp -engine store  -phase rates -dir d1              # Put/s y latencia: durable y diferido, 1/8/64 escritores
/tmp/enginecmp -engine pebble -phase load  -dir d2 -n 10000000  # carga en lotes de 20.000, Close, disco y amplificación
/tmp/enginecmp -engine bbolt  -phase read  -dir d2 -n 10000000  # Open, lecturas fría/en caché, recorridos, lecturas con escritores
```

Cada fase es un proceso, así el RSS y la CPU son solo de esa fase (córrelas con `/usr/bin/time -l`). Flags: `-n`,
`-batch` (20.000), `-value` (100 B), `-cache` (128 MB), `-rate` (5 s por medida), `-writers` (`1,8,64`), `-readfor`
(5 s). Los resultados y cómo se midieron están en [RESULTADOS.md](RESULTADOS.md).

## Qué hace cada motor

| | durable | diferido | carga (`PutBatch`) | caché |
|---|---|---|---|---|
| et/store | `Store.Put` (espera su fsync, group commit) | `Store.Deferred().Put` | `NewBatch` + `PutIn` + `Commit` | `STORE_CACHE_SIZE` = `-cache`, fuera del heap |
| Pebble | `Set(…, pebble.Sync)` (group commit del WAL) | `Set(…, pebble.NoSync)` | `NewBatch` + `Commit(pebble.Sync)` | `pebble.NewCache(-cache)`; lo demás por omisión |
| bbolt | un `Update` por `Put` (fsync en cada commit; un solo escritor a la vez) | el mismo `Update` con `DB.NoSync = true` | un `Update` con todo el lote, `FillPercent` 0,9 | ninguna: lee por `mmap` (la caché del SO) |

El diferido termina siempre con un `Sync` que entra en la cuenta (`WaitDurable`, `LogData(nil, Sync)`, `DB.Sync`).
**bbolt con `NoSync` no es lo mismo que el diferido de los otros dos**: una caída puede dejar el archivo inconsistente,
no solo perder lo último.

Las claves (`k0000000000…`, 11 B) y los lotes son los de `test/storebench`; los valores son de 100 B **pseudoaleatorios**
(storebench escribe ceros), para que la compresión de bloques de Pebble no gane espacio que con datos reales no ganaría
(et/store no comprime valores de menos de 256 B).

Los bytes escritos al disco salen de `proc_pid_rusage` (`ri_diskio_byteswritten`) en macOS y de `/proc/self/io` en
Linux (por eso hay cgo en macOS).
