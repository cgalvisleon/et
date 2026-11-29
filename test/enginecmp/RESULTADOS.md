# Resultados de `test/enginecmp` y línea base de `test/storebench` (tarea 42 de F-23)

Fecha: **2026-11-23**. Código: `et` en `51d2609` (rama `ia`) con `store/` sin cambios respecto al commit (incluye las
tareas 68, 69, 137 y 138); Pebble `v2.1.7` (la de josefina), bbolt `v1.5.0`. Todo bajo el candado compartido de
pruebas, un proceso a la vez, cada fase en su proceso con `/usr/bin/time -l`. Ningún proceso pasó de 1,62 GB de RSS
(bbolt con 10 M, por su `mmap`); los demás, de 300 MB.

## Máquina

| | |
|---|---|
| CPU | Apple M5, 10 núcleos |
| RAM | 16 GB |
| Disco | SSD interno (APFS), 549 GB libres |
| SO / Go | macOS 27.2.1 / go1.25.0 darwin/arm64 |
| fsync | los tres motores llegan a `F_FULLFSYNC` (~4 ms por fsync en este SSD): et/store por su `vfs`, Pebble y bbolt por `os.File.Sync`, que en darwin es `F_FULLFSYNC` |

## Configuración

- Claves `k0000000000…` (11 B), valores de 100 B **pseudoaleatorios** (no comprimibles), carga en lotes durables de
  20.000 en orden ascendente (como `test/storebench`). Bytes lógicos = n × 111 B (111 MB con 1 M, 1.110 MB con 10 M).
- **et/store**: configuración por omisión (`STORE_CACHE_SIZE` 128 MB, `WAL_SEGMENT_SIZE` 128 MB, `MAX_WAL_SIZE` 1 GB,
  `SYNC_ON_WRITE` true, compresión s2 desde 256 B: con 100 B no comprime). **Pebble**: caché de bloques de 128 MB, lo
  demás por omisión (memtable 4 MB, compresión de bloques). **bbolt**: sin caché propia (lee por `mmap`), `FillPercent`
  0,9 en la carga.
- Durable / diferido por motor: ver [README.md](README.md). **bbolt diferido = `NoSync`**, que no es comparable: una
  caída puede corromper el archivo.
- Fases: `rates` (motor nuevo; 5 s por medida; Put sueltos de claves nuevas; el diferido termina con un `Sync` que
  entra en la cuenta), `load` (carga + `Close`), `read` (proceso nuevo: `Open`, 100.000 lecturas al azar «frías»,
  1.000 claves × 200 en caché, recorrido completo, 10.000 recorridos de 100 claves desde una al azar, lecturas al azar
  durante 5 s con 0 y con 64 escritores diferidos de claves nuevas), y otra vez `read` (segunda apertura, medidas de
  1 s).
- Corridas: A (con `rates` y storebench) y B (repetición de `load`/`read`, tras arreglar el recorrido completo de la
  segunda `read`, que contaba también las claves escritas por la primera). Donde las dos difieren se da el rango.

## Cómo se reproduce

```bash
cd et
bash <scratch>/testlock.sh ./test/enginecmp/medir.sh <dir de trabajo>   # todo: storebench + 3 motores × (rates, 1 M, 10 M)
SKIP_SB=1 SKIP_RATES=1 ENGINES=store SCALES=10000000 ./test/enginecmp/medir.sh <dir>   # una parte
```

La salida queda en `<dir>/out/*.txt` (una por fase, con el resumen de `/usr/bin/time -l` al final); los datos se
borran al terminar.

## Tabla resumen — 10 millones de claves (y escrituras sueltas)

| métrica | et/store | Pebble | bbolt |
|---|---|---|---|
| Put durable 1 / 8 / 64 escritores (ops/s) | 239 / 1.144 / **9.659** | 245 / 858 / 7.426 | 123 / 110 / 112 |
| Put durable p50 / p99 / p999 con 64 (ms) | 6,1 / 11,7 / 173 | 8,0 / 12,9 / 253 | 499 / 897 / 1.030 |
| Put diferido 1 / 8 / 64 (ops/s) | 344.415 / 302.518 / 326.272 | 512.627 / 368.470 / 303.925 | 26.753 / 29.086 / 30.194 (`NoSync`) |
| Put diferido p99 / p999 / máx. con 1 | 20 µs / 80 µs / 124 ms | 0,8 µs / 2,3 µs / 152 ms | 246 µs / 2,0 ms / 44 ms |
| Put diferido p99 / p999 / máx. con 64 | 3,9 / 8,5 / 115 ms | 0,28 / 23 / 713 ms | 8,8 / 39 / 92 ms |
| CPU por Put durable 1 / 8 / 64 | 105 / 45 / 27 µs | 54 / 37 / 23 µs | 188 / 264 / 284 µs |
| CPU por Put diferido 1 / 8 / 64 | 2,1 / 9,6 / 12,6 µs | 1,4 / 4,9 / 6,5 µs | 35 / 45 / 51 µs |
| carga 10 M (claves/s) | 428.181–515.633 | 484.205–485.704 | 1.070.156–1.073.311 |
| lote de 20.000: p50 / p99 / máx. (ms) | 30–36 / 158–163 / 257–361 | 36–37 / 52–98 / 56–232 | 14 / 31–41 / 34–66 |
| `Close` tras cargar | **7,4–8,8 s** (checkpoint final) | 24–26 ms (no vacía la memtable) | 0,3 ms |
| CPU por clave cargada | 2,4–2,8 µs | 0,6–0,7 µs | 0,5 µs |
| CPU del recolector en la carga | 8,2–9,0 s (29–37 % de la CPU) | 3,2–4,0 s (46–66 %) | 0,75 s (15 %) |
| pausa máx. del recolector en la carga | **168–235 ms** | 5–15 ms | 1–3 ms |
| RSS máx. carga / lectura | 181–196 / 184–207 MB | 65–69 / 210–236 MB | 51–54 / 1.403–1.548 MB (`mmap`) |
| heap vivo | 8 MB | 3–7 MB | 0–3 MB |
| amplificación de escritura (carga + `Close`) | **7,0** (7.177–7.415 MB) | 2,1 (2.197 MB) | 2,4 (2.522 MB) |
| amplificación de espacio total / sin WAL | 1,96 / 1,29 (data/ 1.437 MB + wal/ 640 MB) | 1,04 (1.096 MB) | 1,30 (1.371 MB) |
| `Open` tras `Close` (1.ª / 2.ª apertura) | 26–27 / 28–49 ms | 40–42 / **500–565 ms** (rehace el WAL de la 1.ª) | 6–9 / 10–22 ms |
| lectura «fría» p50 / p99 (µs) | 4,3–68 / 9–1.300 | 3,8–4,8 / 104–178 | 1,3–1,9 / 2–174 |
| lectura en caché p50 / p99 (µs) | 1,0–1,1 / 1,5–1,7 | 0,9–1,0 / 1,2–1,3 | 0,3 / 0,5–1,0 |
| CPU por lectura en caché | 1,2–1,3 µs | 1,1 µs | 0,5–0,6 µs |
| lectura al azar, 0 escritores p50 / p99 (µs) | 3,8–3,9 / 6,4–100 | 3,1–5,3 / 6,8–135 | 0,8–0,9 / 1,3–2,0 |
| lectura al azar, **64 escritores** p50 / p99 / p999 (µs) | 6–12 / **401–866** / 1.510–3.800 | 4,2–4,8 / 84–163 / 770–1.370 | 1,1 / 11–24 / 105–139 |
| recorrido completo (claves/s) | 3,6–8,4 M | 5,6–8,0 M | 10,7–59,8 M |
| recorrido de 100 claves p50 / p99 (µs) | 19–22 / 141–163 | 13–95 / 21–2.680 | 2,3–3,0 / 3,6–15 |

Con **1 millón** (misma carga): carga 452–546 mil claves/s (Pebble 406–557 mil, bbolt 1,12–1,16 M); `Close` 0,54–0,64
s (Pebble 26–31 ms); amplificación de escritura 7,5 (Pebble 2,1, bbolt 2,4); espacio 4,99 total por los 384 MB de
wal/ preasignados, 1,30 sin WAL (Pebble 1,09, bbolt 1,39); `Open` 25–38 ms (Pebble 37 ms y 537 ms la segunda, bbolt
8 ms); lectura fría p50/p99 1,4–2,0 / 5,5–9,9 µs (Pebble 1,3–1,4 / 4,4–5,3, bbolt 0,6–0,7 / 1,6–1,7); en caché 0,8–1,2 /
1,0–2,1 µs (Pebble 0,8 / 0,9–1,6, bbolt 0,3 / 0,5); 0 escritores p99 3,9–8,1 µs (Pebble 1,7–2,0, bbolt 1,0–1,2);
**64 escritores p99 165–252 µs (Pebble 4,2–7,3, bbolt 10,5–11)**; recorrido completo 9,4–15 M claves/s (Pebble 19–23 M,
bbolt 68–71 M); recorrido de 100 claves p50/p99 12–18 / 44–81 µs (Pebble 5,2–7,3 / 8–10, bbolt 2,1–2,2 / 3,0–3,5).

## Dónde et/store queda peor y por cuánto

- **Lectura con 64 escritores**: p99 ×25–60 de Pebble con 1 M (165–252 contra 4–7 µs) y ×3–5 con 10 M (401–866 contra
  84–163 µs); ×15–40 de bbolt. Con 64 escritores diferidos et/store gasta 4 núcleos y 13–43 % de la CPU en el
  recolector; es el punto más flojo y vale perfilarlo (contención de `Store.mu`/búferes o GC).
- **Amplificación de escritura**: 7,0–7,5 contra 2,1 (Pebble) y 2,4 (bbolt), ×3,4 de Pebble. Cada clave va al WAL
  (~200 B) y luego cada página entera en los checkpoints; Pebble con claves en orden solo escribe WAL + un sst por
  memtable (movimientos triviales, sin reescritura).
- **`Close` tras una carga**: 7,4–8,8 s con 10 M (checkpoint final) contra milisegundos. Es una decisión: Pebble deja el
  trabajo para el siguiente `Open` (500–565 ms rehaciendo el WAL), et/store deja `Open` en ~27 ms.
- **CPU por operación**: carga ×4 de Pebble/bbolt (2,4–2,8 contra 0,5–0,7 µs por clave), Put diferido ×1,5–2 de Pebble,
  lectura en caché ×2 de bbolt (≈ Pebble). Recolector: 8–9 s de CPU en la carga de 10 M y pausas de **168–235 ms** (los
  otros ≤ 15 ms), con un heap vivo de solo 8 MB: es tasa de asignación, no tamaño.
- **Recorridos**: el completo ≈ Pebble con 10 M y ×1,5–2 más lento con 1 M; bbolt ×1,3–7 más rápido. El de 100 claves
  ×1,5–3 de Pebble y ×5–10 de bbolt (et/store copia cada valor en `ForEachRange` y abre un snapshot por recorrido).
- **Diferido con 1 escritor**: 344 mil contra 513 mil ops/s de Pebble (×0,67), con p99 20 µs contra 0,8 µs.
- **Espacio**: el WAL preasignado y retenido (384 MB con 1 M, 640 MB con 10 M) pesa mucho con pocos datos; sin él,
  1,29–1,30, como bbolt y 25 % sobre Pebble (que comprime bloques; aquí los valores no comprimen).

Donde queda igual o mejor: durable con 64 escritores (9.659 contra 7.426 de Pebble y 112 de bbolt) y su p999 (173 contra
253 ms), diferido con 64 (≈ Pebble, ×11 de bbolt), `Open` tras un cierre limpio, RSS acotado por la caché en
cualquier escala (bbolt crece con el archivo), lectura en caché ≈ Pebble.

## Línea base nueva de `test/storebench` (esta Mac) contra la de `test/storebench/RESULTADOS.md`

La anterior (2026-11-20) es de IA (Apple M2 Pro, otro SSD); esta, de un M5. **No son la misma máquina**: la mejora
mezcla las tareas 68/69 con el hardware, y el durable baja porque aquí `F_FULLFSYNC` cuesta ~4 ms contra ~3 ms. Los
valores de storebench son ceros (no los aleatorios de enginecmp).

```bash
TMPDIR=<scratch>/sbtmp /usr/bin/time -l storebench -n 1000000 -batch 20000 -rate 5s
TMPDIR=<scratch>/sbtmp /usr/bin/time -l storebench -n 10000000 -batch 20000
```

| | IA macOS 2026-11-20 | esta Mac 2026-11-23 |
|---|---|---|
| Put durable 1 / 8 / 64 (ops/s) | 340 / 1.330 / 10.216 | 246 / 1.012 / 7.598 |
| Put diferido 1 / 8 / 64 (ops/s) | 82.203 / 167.325 / 158.315 | 230.274 / 320.791 / 272.068 |
| 1 M: carga | 4,2 s (236.105 claves/s) | 2,29 s (437.137 claves/s) |
| 1 M: disco (con los stores de `-rate`) | 1.102 MB | 1.775 MB (el diferido escribió más claves) |
| 1 M: heap vivo / RSS máx. | 6 MB / 160 MB | 6–7 MB / 165 MB |
| 1 M: `Open` | 42 ms | 26 ms |
| 1 M: fría p50 / p99 / p999 | 5,3 / 20 / 59 µs | 1,3 / 6,7 / 39 µs |
| 1 M: en caché p50 / p99 / p999 | 4,5 / 4,9 / 17 µs | 0,83 / 1,13 / 2,3 µs |
| 10 M: carga | 41,4 s (241.339 claves/s) | 25,2 s (396.196 claves/s) |
| 10 M: disco | 2.244 MB | 2.069 MB |
| 10 M: heap vivo / RSS máx. | 7/6 MB / 155 MB | 8/6 MB / 162 MB |
| 10 M: `Open` | 46 ms | 28 ms |
| 10 M: fría p50 / p99 / p999 | 20 / 30 / 85 µs | 3,8 / 100 / 179 µs |
| 10 M: en caché p50 / p99 / p999 | 5,1 / 5,6 / 12 µs | 0,96 / 1,21 / 1,67 µs |

Las dos reglas siguen: heap vivo 6–8 MB y RSS ≈ caché + 30–40 MB con 1 y 10 M; `Open` 26–28 ms sin crecer con las
claves (los 7 fsync de la tarea 69).

## Qué no es comparable y qué no se pudo medir

- **Lectura fría**: sin `sudo` no hay `purge`; «fría» es la técnica de storebench (proceso nuevo: la caché del motor
  vacía), pero la caché del SO puede tener el archivo (2 GB caben en 16 GB). Por eso los rangos son anchos (et/store
  10 M: p50 4,3 µs en una corrida y 68 µs en otra, con 0,16–0,18 núcleos = esperando disco). bbolt no tiene caché
  propia: para él «fría» y «en caché» dependen solo del SO. No hay medida de verdad en frío en macOS.
- **Carga en orden**: favorece a Pebble (sst sin solaparse: movimientos triviales, amplificación ~2) y a bbolt (agrega
  al final, `FillPercent` 0,9). Una carga al azar no se midió.
- **Compactación de Pebble tras la carga**: `Close` no espera compactaciones pendientes; la segunda apertura escribió
  30–50 MB más. La amplificación de Pebble puede subir algo en régimen.
- **Pausas al rotar/compactar**: no hay un evento por checkpoint o compactación que correlacionar; se miden como la
  latencia máxima de un lote en la carga y de un Put en `rates`, más la pausa del recolector.
- **bbolt diferido** (`NoSync`) no tiene las garantías de los otros dos; y bbolt durable no tiene group commit (con
  `DB.Batch` lo tendría; no se midió por la consigna de un `Update` por Put).
- **El RSS de bbolt** cuenta las páginas del archivo mapeadas (1,4–1,6 GB con 10 M), que el SO puede soltar: no es
  memoria anónima como la caché de et/store o Pebble.
- **Recorrido de 100 claves**: et/store copia los valores (`ForEachRange`, no hay variante «borrowed» por rango);
  Pebble y bbolt no.
- **CPU del recolector**: incluye lo que asigna el propio programa (claves `fmt.Sprintf`, un PCG por valor); el piso
  de ese ruido es lo de bbolt (~0,75 s en la carga de 10 M).
- No se midió en Linux ni con 100 M (storebench ya tiene 100 M en la VM, tarea 29); tampoco valores grandes (donde
  entra la compresión de et/store).
