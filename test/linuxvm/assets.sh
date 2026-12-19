#!/bin/bash
# Corre en la VM `etstore` (en IA) la carga de cmd/jstore -assets en jstore y en PostgreSQL nativo, para comparar
# con lo medido en macOS (F-64, tabla de la carga de js_assets.assets).
# Uso:  ./test/linuxvm/assets.sh <filas.jsonl.gz>
#   El archivo sale de esta Mac:  go run ./cmd/jstore -export /ruta/assets.jsonl.gz
#   WORKERS="1 16 64 256" ./test/linuxvm/assets.sh assets.jsonl.gz   # varios números de escritores (por omisión 256)
#   PGCONNS=80 (conexiones de PostgreSQL), ETSTORE_STOP=1 (detiene la VM al terminar).
# Compila el ejemplo para linux/arm64 aquí, sube binario y archivo a IA y a la VM, instala PostgreSQL en la VM si
# falta (apt, fsync y synchronous_commit por omisión: on) y corre cada carga por separado, primero jstore.
set -euo pipefail

SRC=${1:?falta el archivo de filas (.jsonl.gz); se crea con go run ./cmd/jstore -export}
HOST=${ETSTORE_HOST:-ia}
VM=etstore
WORKERS=${WORKERS:-256}
PGCONNS=${PGCONNS:-80}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
SSH=(ssh -o BatchMode=yes "$HOST")
REMOTE_PATH='export PATH=/opt/homebrew/bin:$PATH'
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

echo "== compilando cmd/jstore para linux/arm64"
(cd "$ROOT" && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$TMP/jstore-assets" ./cmd/jstore)

echo "== subiendo binario y filas a $HOST y a la VM"
"${SSH[@]}" 'mkdir -p ~/etstore/assets'
scp -q -o BatchMode=yes "$TMP/jstore-assets" "$SRC" "$HOST:etstore/assets/"
name=$(basename "$SRC")
"${SSH[@]}" "$REMOTE_PATH
st=\$(limactl list --format '{{.Status}}' $VM)
[ \"\$st\" = Running ] || limactl start --tty=false $VM >/dev/null 2>&1
limactl shell $VM -- mkdir -p /tmp/assets
limactl copy ~/etstore/assets/jstore-assets $VM:/tmp/assets/jstore-assets
limactl copy ~/etstore/assets/$name $VM:/tmp/assets/$name"

echo "== PostgreSQL en la VM"
"${SSH[@]}" "$REMOTE_PATH; limactl shell $VM -- bash -lc '
set -e
if ! command -v psql >/dev/null; then sudo apt-get update -qq && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq postgresql >/dev/null; fi
sudo systemctl start postgresql
sudo -u postgres psql -qAt -c \"ALTER USER postgres PASSWORD '\''bench'\''\" -c \"SELECT version()\" -c \"SHOW fsync\" -c \"SHOW synchronous_commit\" -c \"SHOW max_connections\"
'"

for w in $WORKERS; do
  echo "== jstore, $w escritores"
  "${SSH[@]}" "$REMOTE_PATH; limactl shell $VM -- bash -lc 'cd /tmp/assets && rm -rf data && /usr/bin/time -v ./jstore-assets -assets -source $name -dir data -workers $w 2>&1 | grep -v \"^  leídas\" | grep -E \"origen|filas|lectura|escritura|Close|latencia|Maximum resident|Elapsed\"'"
  echo "== PostgreSQL, $w escritores"
  "${SSH[@]}" "$REMOTE_PATH; limactl shell $VM -- bash -lc 'cd /tmp/assets && DB_HOST=localhost DB_PORT=5432 DB_USER=postgres DB_PASSWORD=bench /usr/bin/time -v ./jstore-assets -assets -source $name -target postgres -pgconns $PGCONNS -workers $w 2>&1 | grep -E \"origen|filas|lectura|escritura|Close|latencia|Maximum resident|Elapsed\"'"
done

"${SSH[@]}" "$REMOTE_PATH; limactl shell $VM -- bash -lc 'du -sh /tmp/assets/data/* 2>/dev/null; sudo -u postgres psql -qAt -d jstore_bench -c \"SELECT pg_size_pretty(pg_total_relation_size('\''public.js_asset'\''))\"'" || true

if [ "${ETSTORE_STOP:-0}" = 1 ]; then
  "${SSH[@]}" "$REMOTE_PATH; limactl stop $VM" >/dev/null 2>&1 || true
fi
