#!/bin/bash
# Corre la comparación completa en esta máquina, un proceso a la vez: storebench (línea base de et/store) y, por cada
# motor, rates y las fases load, read y read (otra vez: segunda apertura) con 1 y 10 millones de claves.
#   ./test/enginecmp/medir.sh <dir de trabajo>      # datos y salida en <dir>; los datos se borran al terminar
# Variables: ENGINES ("store pebble bbolt"), SCALES ("1000000 10000000"), SKIP_SB (1 = sin storebench), SKIP_RATES (1).
# Bajo un candado compartido: bash testlock.sh ./test/enginecmp/medir.sh <dir>
set -uo pipefail
W=${1:?uso: medir.sh <dir de trabajo>}
HERE=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$W/data" "$W/out" "$W/tmp"
O=$W/out
T="/usr/bin/time -l"
(cd "$HERE" && GOWORK=off go build -o "$W/enginecmp" .) || exit 1
(cd "$HERE/../.." && go build -o "$W/storebench" ./test/storebench) || exit 1
{ sysctl -n machdep.cpu.brand_string hw.memsize hw.ncpu 2>/dev/null; sw_vers 2>/dev/null; uname -a; go version; } > "$O/machine.txt"

if [ "${SKIP_SB:-}" != 1 ]; then
  TMPDIR=$W/tmp $T "$W/storebench" -n 1000000 -batch 20000 -rate 5s > "$O/sb-1m.txt" 2>&1
  TMPDIR=$W/tmp $T "$W/storebench" -n 10000000 -batch 20000 > "$O/sb-10m.txt" 2>&1
fi
for e in ${ENGINES:-store pebble bbolt}; do
  if [ "${SKIP_RATES:-}" != 1 ]; then
    rm -rf "$W/data/$e-rates"
    $T "$W/enginecmp" -engine "$e" -phase rates -dir "$W/data/$e-rates" -rate 5s > "$O/$e-rates.txt" 2>&1
    rm -rf "$W/data/$e-rates"
  fi
  for n in ${SCALES:-1000000 10000000}; do
    rm -rf "$W/data/$e-$n"
    $T "$W/enginecmp" -engine "$e" -phase load -dir "$W/data/$e-$n" -n "$n" > "$O/$e-load-$n.txt" 2>&1
    $T "$W/enginecmp" -engine "$e" -phase read -dir "$W/data/$e-$n" -n "$n" > "$O/$e-read-$n.txt" 2>&1
    $T "$W/enginecmp" -engine "$e" -phase read -dir "$W/data/$e-$n" -n "$n" -readfor 1s > "$O/$e-read2-$n.txt" 2>&1
    rm -rf "$W/data/$e-$n"
  done
done
rm -rf "$W/data" "$W/tmp" "$W/enginecmp" "$W/storebench"
echo "salida en $O"
