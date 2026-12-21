#!/usr/bin/env bash
# Runs the published Dbollo benchmark on one Linux machine and writes one
# JSON file per setup to bench/results/<date>/.
#
#   bench/run.sh                      # every setup
#   bench/run.sh sqlite pg3           # only some of them
#
# Setups: sqlite, pg1, pg3, mysql1, mysql3, baseline
#   sqlite   one replica on SQLite
#   pg1/pg3  one / three replicas on PostgreSQL 17 (Docker)
#   mysql1/3 one / three replicas on MySQL 8.4 (Docker)
#   baseline pull scenario only, against bench/baseline: a bare net/http
#            server returning the same bytes as a Dbollo fetch
#
# Every replica is its own dbollo process. With 4+ CPUs a single replica is
# pinned to CPUs 0-1 and the load generator and the database to the rest,
# so the single-node numbers are "Dbollo on 2 cores". Three replicas, the
# database and the load generator share all CPUs unpinned.
#
# Needs: Go, Docker (for pg*/mysql*), taskset, and an open-files limit of at
# least WATCHERS + 1000 for this shell. Tune with the variables below.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${OUT:-$ROOT/bench/results/$(date -u +%Y-%m-%d)}"
WATCHERS="${WATCHERS:-1000,5000,10000}"
ROUNDS="${ROUNDS:-5}"
IDLE="${IDLE:-45s}"
PULL_CONC="${PULL_CONC:-32,256}"
PULL_DUR="${PULL_DUR:-10s}"
PUB_CONC="${PUB_CONC:-1,8}"
PUB_DUR="${PUB_DUR:-10s}"
BASE_PORT="${BASE_PORT:-18080}"
KEY="${DBOLLO_MASTER_KEY:-$(openssl rand -hex 32)}"
# the console password dbollo-bench signs in with (new installs have no default)
export DBOLLO_ADMIN_PASSWORD="${DBOLLO_ADMIN_PASSWORD:-admin123}"
SETUPS=("$@")
[ ${#SETUPS[@]} -eq 0 ] && SETUPS=(sqlite pg1 pg3 mysql1 mysql3)

WORK="$(mktemp -d)"
BIN="$WORK/dbollo"
BENCH="$WORK/dbollo-bench"
PIDS=()

cleanup() {
  for p in "${PIDS[@]:-}"; do [ -n "$p" ] && kill "$p" 2>/dev/null || true; done
  docker rm -f dbollo-bench-db >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

need=$(( $(echo "$WATCHERS" | tr ',' '\n' | sort -n | tail -1) + 1000 ))
if [ "$(ulimit -n)" -lt "$need" ]; then
  ulimit -n "$need" 2>/dev/null || { echo "open-files limit $(ulimit -n) is below $need; raise it or lower WATCHERS" >&2; exit 1; }
fi

echo "building..."
(cd "$ROOT/server" && CGO_ENABLED=0 go build -trimpath -o "$BIN" ./cmd/dbollo)
(cd "$ROOT/bench" && go build -o "$BENCH" . && go build -o "$WORK/baseline" ./baseline)
mkdir -p "$OUT"

CPUS=$(nproc)
if [ "$CPUS" -ge 4 ]; then
  SERVER_CPUS="0,1"; CLIENT_CPUS="2-$((CPUS - 1))"
else
  SERVER_CPUS="0-$((CPUS - 1))"; CLIENT_CPUS="$SERVER_CPUS"
fi

{
  echo "date:     $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "commit:   $(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)"
  echo "cpu:      $(grep -m1 'model name' /proc/cpuinfo | cut -d: -f2- | xargs) x $CPUS"
  echo "memory:   $(free -h | awk '/Mem:/{print $2}')"
  echo "kernel:   $(uname -r)"
  echo "go:       $(go version | awk '{print $3}')"
  echo "settings: WATCHERS=$WATCHERS ROUNDS=$ROUNDS IDLE=$IDLE PULL_CONC=$PULL_CONC PULL_DUR=$PULL_DUR PUB_CONC=$PUB_CONC PUB_DUR=$PUB_DUR"
} | tee -a "$OUT/environment.txt"

start_db() {
  docker rm -f dbollo-bench-db >/dev/null 2>&1 || true
  case "$1" in
    pg)
      docker run -d --name dbollo-bench-db --network host "${DB_PIN[@]}" \
        -e POSTGRES_USER=dbollo -e POSTGRES_PASSWORD=dbollo -e POSTGRES_DB=dbollo postgres:17-alpine >/dev/null
      until docker exec dbollo-bench-db pg_isready -U dbollo -d dbollo >/dev/null 2>&1; do sleep 1; done
      sleep 2
      DSN="postgres://dbollo:dbollo@127.0.0.1:5432/dbollo?sslmode=disable" ;;
    mysql)
      docker run -d --name dbollo-bench-db --network host "${DB_PIN[@]}" \
        -e MYSQL_ROOT_PASSWORD=dbollo -e MYSQL_DATABASE=dbollo -e MYSQL_USER=dbollo -e MYSQL_PASSWORD=dbollo mysql:8.4 >/dev/null
      until docker exec dbollo-bench-db mysql -udbollo -pdbollo -h127.0.0.1 -e 'select 1' dbollo >/dev/null 2>&1; do sleep 2; done
      DSN="mysql://dbollo:dbollo@127.0.0.1:3306/dbollo" ;;
  esac
}

start_replicas() { # count dsn cpus
  local n=$1 dsn=$2 cpus=$3
  URLS=""; PIDLIST=""; PIDS=()
  for i in $(seq 1 "$n"); do
    local port=$((BASE_PORT + i - 1)) data="$WORK/data-$i"
    rm -rf "$data"; mkdir -p "$data"
    local pin=()
    [ -n "$cpus" ] && pin=(taskset -c "$cpus")
    DBOLLO_MASTER_KEY="$KEY" "${pin[@]}" "$BIN" -addr "127.0.0.1:$port" -data "$data" -db "$dsn" \
      -node-id "bench-$i" >"$OUT/server-$SETUP-$i.log" 2>&1 &
    PIDS+=($!)
    URLS="${URLS:+$URLS,}http://127.0.0.1:$port"
    PIDLIST="${PIDLIST:+$PIDLIST,}$!"
    # replica 1 creates the schema and the admin user; start the others after it
    for _ in $(seq 1 60); do curl -fs "http://127.0.0.1:$port/healthz" >/dev/null && break; sleep 0.5; done
  done
}

stop_replicas() {
  for p in "${PIDS[@]}"; do kill "$p" 2>/dev/null || true; done
  for p in "${PIDS[@]}"; do wait "$p" 2>/dev/null || true; done
  PIDS=()
}

for SETUP in "${SETUPS[@]}"; do
  echo; echo "=== $SETUP ==="
  if [ "$SETUP" = baseline ]; then
    # take a real fetch response from a throwaway SQLite instance
    start_replicas 1 "" "$SERVER_CPUS"
    "$BENCH" -urls "$URLS" -run pull -pull-conc 1 -pull-dur 1s -keys 50 >/dev/null 2>&1
    curl -fs "$URLS/v1/configs/bench/DEV/default/application" -o "$WORK/fetch.json"
    stop_replicas
    taskset -c "$SERVER_CPUS" "$WORK/baseline" -addr "127.0.0.1:$BASE_PORT" -body "$WORK/fetch.json" >"$OUT/server-baseline.log" 2>&1 &
    PIDS=($!)
    sleep 1
    taskset -c "$CLIENT_CPUS" "$BENCH" -label baseline -no-setup -urls "http://127.0.0.1:$BASE_PORT" -pids "${PIDS[0]}" \
      -run pull -pull-conc "$PULL_CONC" -pull-dur "$PULL_DUR" -out "$OUT/baseline.json"
    stop_replicas
    continue
  fi
  DB_PIN=()
  case "$SETUP" in sqlite|pg1|mysql1) DB_PIN=(--cpuset-cpus "$CLIENT_CPUS") ;; esac
  case "$SETUP" in
    sqlite) DSN=""; N=1 ;;
    pg1)    start_db pg; N=1 ;;
    pg3)    start_db pg; N=3 ;;
    mysql1) start_db mysql; N=1 ;;
    mysql3) start_db mysql; N=3 ;;
    *) echo "unknown setup $SETUP" >&2; exit 1 ;;
  esac
  if [ "$N" -eq 1 ]; then
    start_replicas 1 "$DSN" "$SERVER_CPUS"; CLIENT_PIN=(taskset -c "$CLIENT_CPUS")
  else
    start_replicas "$N" "$DSN" ""; CLIENT_PIN=()
  fi
  "${CLIENT_PIN[@]}" "$BENCH" -label "$SETUP" -urls "$URLS" -pids "$PIDLIST" \
    -run pull,publish,watch -pull-conc "$PULL_CONC" -pull-dur "$PULL_DUR" \
    -pub-conc "$PUB_CONC" -pub-dur "$PUB_DUR" -watchers "$WATCHERS" -rounds "$ROUNDS" -idle "$IDLE" \
    -out "$OUT/$SETUP.json"
  stop_replicas
  docker rm -f dbollo-bench-db >/dev/null 2>&1 || true
done
echo; echo "results in $OUT"
