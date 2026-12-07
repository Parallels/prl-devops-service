#!/usr/bin/env bash
# Shared helpers for the sql-backends QA run (SQLite and PostgreSQL parity).
#
# Unlike the other qa/ runbooks this one does not need the docker stack. It starts its own
# throw-away nodes from the built binary on ports of its own:
#   orchestrator node  api,cors,orchestrator,catalog_manager   (the engine under test)
#   host node          api,cors,host,cache                     (the engine under test)
# Each node gets a fresh database, fresh JWT/encryption keys and random canary secrets, so a run
# never touches the developer stack or earlier data.
#
# Written for bash 3.2 (macOS default): no associative arrays, no mapfile, no `set -u`.
# Source it to drive the runbook by hand:   source qa/sql-backends/lib.sh && qa_setup sqlite

QA_LIB_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd "$QA_LIB_DIR/../.." && pwd)

: "${QA_ORCH_PORT:=5181}"
: "${QA_HOST_PORT:=5190}"
: "${QA_BIN:=}"                        # built binary; built from ./src into $QA_TMP when empty
: "${QA_PG_HOST:=127.0.0.1}"
: "${QA_PG_PORT:=5436}"                # the dev compose postgres (make dev-local-up)
: "${QA_PG_USER:=}"                    # read from developer/docker-compose.dev.yml when empty
: "${QA_PG_PASSWORD:=}"                # read from developer/docker-compose.dev.yml when empty
: "${QA_STUB_PORT:=5189}"             # catalog-manager stand-in (stub_catalog.py)
: "${QA_NO_VM:=0}"                     # 1 = skip the cases that need Parallels Desktop (part H)
: "${QA_OWNER:=$(id -un)}"

QA_TMP=${QA_TMP:-$(mktemp -d "${TMPDIR:-/tmp}/qa-sql.XXXXXX")}
QA_LAST="$QA_TMP/last.json"
ORCH="http://127.0.0.1:$QA_ORCH_PORT/api"
HOST="http://127.0.0.1:$QA_HOST_PORT/api"

log() { printf '%s\n' "$*" >&2; }
rand() { LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c "${1:-16}"; }

cfg_value() { # cfg_value <file> <key>  (keeps credentials out of this script)
  grep -E "^[[:space:]]*$2:" "$1" 2>/dev/null | head -1 \
    | sed -E "s/^[^:]*:[[:space:]]*//; s/[[:space:]]+#.*\$//; s/^[\"']//; s/[\"']\$//"
}

# ---------------------------------------------------------------- HTTP

# req <METHOD> <url> <token> [json-body] -> prints the HTTP code; body in $REQ_OUT (default $QA_LAST)
req() {
  local m=$1 u=$2 t=$3 b=${4:-} out=${REQ_OUT:-$QA_LAST}
  if [ -n "$b" ]; then
    curl -sS -m 60 -o "$out" -w '%{http_code}' -X "$m" "$u" -H "Authorization: Bearer $t" \
      -H 'Content-Type: application/json' -d "$b"
  else
    curl -sS -m 60 -o "$out" -w '%{http_code}' -X "$m" "$u" -H "Authorization: Bearer $t"
  fi
}
# reqk <METHOD> <url> <api-key-key> <api-key-secret> -> HTTP code (X-Api-Key = base64(key:secret))
reqk() {
  curl -sS -m 30 -o "$QA_LAST" -w '%{http_code}' -X "$1" "$2" \
    -H "X-Api-Key: $(printf '%s:%s' "$3" "$4" | base64 | tr -d '\n')"
}
tok() { # tok <base> <username> <password> -> token or empty
  curl -sS -m 30 -X POST "$1/v1/auth/token" -H 'Content-Type: application/json' \
    -d "$(jq -nc --arg u "$2" --arg p "$3" '{username:$u,password:$p}')" 2>/dev/null | jq -r '.token // empty'
}
tok_code() { # tok_code <base> <username> <password> -> HTTP code of the login
  curl -sS -m 30 -o /dev/null -w '%{http_code}' -X POST "$1/v1/auth/token" -H 'Content-Type: application/json' \
    -d "$(jq -nc --arg u "$2" --arg p "$3" '{username:$u,password:$p}')"
}
oget() { curl -fsS -m 30 -H "Authorization: Bearer $TOK" "$ORCH$1"; }
hget() { curl -fsS -m 30 -H "Authorization: Bearer $TOK_HOST" "$HOST$1"; }
body() { cat "$QA_LAST"; }
bj()   { jq -r "$1" "$QA_LAST" 2>/dev/null; }

# ---------------------------------------------------------------- database access

# dbq <orch|host> <sql> -> rows, one per line, fields separated by '|'
dbq() {
  local node=$1 sql=$2
  if [ "$ENGINE" = sqlite ]; then
    sqlite3 -cmd ".timeout 5000" "$QA_TMP/$ENGINE-$node.db" "$sql"
  else
    PGPASSWORD=$QA_PG_PASSWORD psql -h "$QA_PG_HOST" -p "$QA_PG_PORT" -U "$QA_PG_USER" -d "qa_${node}" -tA -c "$sql"
  fi
}
# dbdump <orch|host> -> a full text dump of every table (for plaintext scans)
dbdump() {
  if [ "$ENGINE" = sqlite ]; then
    sqlite3 -cmd ".timeout 5000" "$QA_TMP/$ENGINE-$1.db" .dump
  else
    PGPASSWORD=$QA_PG_PASSWORD pg_dump -h "$QA_PG_HOST" -p "$QA_PG_PORT" -U "$QA_PG_USER" -d "qa_$1" --data-only --inserts 2>/dev/null
  fi
}
db_tables() { # db_tables <node> -> sorted table names
  if [ "$ENGINE" = sqlite ]; then
    dbq "$1" "select name from sqlite_master where type='table' and name not like 'sqlite_%' order by 1"
  else
    dbq "$1" "select tablename from pg_tables where schemaname='public' order by 1"
  fi
}
db_count() { dbq "$1" "select count(*) from $2${3:+ where $3}" 2>/dev/null | tr -d '[:space:]'; }
# dbx <orch|host> <sql> -> runs a statement (used to seed rows the way an older version wrote them)
dbx() {
  if [ "$ENGINE" = sqlite ]; then
    sqlite3 -cmd ".timeout 5000" "$QA_TMP/$ENGINE-$1.db" "$2"
  else
    PGPASSWORD=$QA_PG_PASSWORD psql -h "$QA_PG_HOST" -p "$QA_PG_PORT" -U "$QA_PG_USER" -d "qa_$1" -v ON_ERROR_STOP=1 -tA -c "$2" >/dev/null
  fi
}
pg_admin() { PGPASSWORD=$QA_PG_PASSWORD psql -h "$QA_PG_HOST" -p "$QA_PG_PORT" -U "$QA_PG_USER" -d postgres -tA -c "$1" >/dev/null; }

# ---------------------------------------------------------------- node lifecycle

node_env() { # node_env <orch|host>  -> NAME=VALUE lines for `env`
  local node=$1 mods port db
  if [ "$node" = orch ]; then
    mods="api,cors,orchestrator,catalog_manager"; port=$QA_ORCH_PORT
  else
    mods="api,cors,host,cache"; port=$QA_HOST_PORT
  fi
  printf '%s\n' \
    "ENABLED_MODULES=$mods" "API_PORT=$port" "API_PREFIX=/api" "LOG_LEVEL=info" "TLS_ENABLED=false" \
    "ROOT_PASSWORD=$ROOT_PW" "JWT_HMACS_SECRET=$JWT_SECRET" "ENCRYPTION_PRIVATE_KEY=${ENC_KEY_CUR}" \
    "DATABASE_FOLDER=$QA_TMP/$ENGINE-$node-data" "CATALOG_CACHE_FOLDER=$QA_TMP/$ENGINE-$node-cache" \
    "DISABLE_URL_VALIDATION=true" "URL_WHITELIST=localhost,127.0.0.1" "ORCHESTRATOR_NODE_ID=qa-$node" \
    "USE_ORCHESTRATOR_RESOURCES=false" "ORCHESTRATOR_VM_REFETCH_INTERVAL_SECONDS=20"
  if [ "$ENGINE" = sqlite ]; then
    printf '%s\n' "DB_TYPE=sqlite" "DB_PATH=$QA_TMP/$ENGINE-$node.db"
  else
    printf '%s\n' "DB_TYPE=postgres" \
      "DB_DSN=postgres://$QA_PG_USER:$QA_PG_PASSWORD@$QA_PG_HOST:$QA_PG_PORT/qa_$node?sslmode=disable"
  fi
}

start_node() { # start_node <orch|host>
  local node=$1 port envs=() l
  [ "$node" = orch ] && port=$QA_ORCH_PORT || port=$QA_HOST_PORT
  mkdir -p "$QA_TMP/$ENGINE-$node-data" "$QA_TMP/$ENGINE-$node-cache"
  while IFS= read -r l; do envs+=("$l"); done < <(node_env "$node")
  env "${envs[@]}" "$QA_BIN" api >>"$QA_TMP/$ENGINE-$node.log" 2>&1 &
  eval "PID_$node=$!"
  echo "$!" >"$QA_TMP/$ENGINE-$node.pid"
  local i=0
  while [ "$i" -lt 90 ]; do
    curl -fsS -m 2 "http://127.0.0.1:$port/api/health/probe" >/dev/null 2>&1 && return 0
    kill -0 "$(eval echo \$PID_$node)" 2>/dev/null || { log "  $node exited during start; last log lines:"; tail -n 15 "$QA_TMP/$ENGINE-$node.log" >&2; return 1; }
    sleep 1; i=$((i + 1))
  done
  log "  $node did not answer /health/probe in 90s"; return 1
}
stop_node() {
  local node=$1 pid i=0
  pid=$(eval echo "\$PID_$node"); [ -n "$pid" ] || return 0
  kill "$pid" 2>/dev/null
  while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 20 ]; do sleep 1; i=$((i + 1)); done
  kill -9 "$pid" 2>/dev/null; wait "$pid" 2>/dev/null
  eval "PID_$node="
}
restart_node() { # restart_node <orch|host> -> re-authenticates
  stop_node "$1" && start_node "$1" || return 1
  if [ "$1" = orch ]; then TOK=$(tok "$ORCH" root "$ROOT_PW"); else TOK_HOST=$(tok "$HOST" root "$ROOT_PW"); fi
}
stop_all() { stop_node orch 2>/dev/null; stop_node host 2>/dev/null; stop_stub; }

# ---------------------------------------------------------------- catalog-manager stub

QA_STUB_LOG="$QA_TMP/stub.log"
QA_STUB_URL="http://127.0.0.1:$QA_STUB_PORT"
start_stub() {
  : >"$QA_STUB_LOG"
  python3 "$QA_LIB_DIR/stub_catalog.py" "$QA_STUB_PORT" "$QA_STUB_LOG" >/dev/null 2>&1 &
  PID_stub=$!; echo "$!" >"$QA_TMP/stub.pid"
  local i=0
  while [ "$i" -lt 20 ]; do curl -fsS -m 1 "$QA_STUB_URL/api/v1/catalog" >/dev/null 2>&1 && { : >"$QA_STUB_LOG"; return 0; }; sleep 0.5; i=$((i + 1)); done
  log "catalog stub did not start on :$QA_STUB_PORT"; return 1
}
stop_stub() { [ -n "$PID_stub" ] && kill "$PID_stub" 2>/dev/null; PID_stub=""; }
stub_clear() { : >"$QA_STUB_LOG"; }
# stub_saw <needle>: did the service send this string (decoded) to the catalog manager since stub_clear?
stub_saw() {
  grep -qF -- "$1" "$QA_STUB_LOG" && return 0
  case $1 in   # "user:password": a credentials login carries both in the request body, on one logged line
    *:*) grep -F -- "${1#*:}" "$QA_STUB_LOG" | grep -qF -- "${1%%:*}" ;;
    *) return 1 ;;
  esac
}

# pg_pw_in <file...>: does the database password appear in these logs as a credential? The dev compose password
# is the ordinary word "devops", which is also in "prl-devops-service", so a bare substring search would always hit.
# A password that is long enough to be unique is searched as is; a short one only where it would be a credential:
# in a DSN (user:PASSWORD@host) or as password=PASSWORD.
pg_pw_in() {
  if [ "${#QA_PG_PASSWORD}" -ge 12 ]; then grep -qF -- "$QA_PG_PASSWORD" "$@"; return; fi
  grep -qF -- ":$QA_PG_PASSWORD@" "$@" || grep -qiF -- "password=$QA_PG_PASSWORD" "$@"
}

# ---------------------------------------------------------------- results

CASE=""; CASE_FAIL=0; CASE_WARN=0; CASE_NOTES=""; CASE_SKIP=""; QA_RESULTS=(); QA_CHECKS=()
case_begin() { CASE=$1; CASE_FAIL=0; CASE_WARN=0; CASE_NOTES=""; CASE_SKIP=""; CASE_T0=$(date +%s); log ""; log "== [$ENGINE] $1: $2"; }
# ck <description> <shell-expr>   hard check; a failure fails the case
ck()   { local d=$1; shift; if eval "$*"; then log "  ok    $d"; QA_CHECKS+=("$CASE|$d|PASS"); else log "  FAIL  $d"; CASE_FAIL=1; CASE_NOTES="$CASE_NOTES; $d"; QA_CHECKS+=("$CASE|$d|FAIL"); fi; }
# warn <description> <shell-expr> observation: a miss is reported loudly but does not fail the run
warn() { local d=$1; shift; if eval "$*"; then log "  ok    $d"; QA_CHECKS+=("$CASE|$d|PASS"); else log "  WARN  $d"; CASE_WARN=1; CASE_NOTES="$CASE_NOTES; WARN: $d"; QA_CHECKS+=("$CASE|$d|WARN"); fi; }
note() { log "  note  $*"; }
case_skip() { CASE_SKIP=$1; log "  skip  $1"; }
case_end() {
  local st=PASS msg=${CASE_NOTES#; }
  [ "$CASE_WARN" = 1 ] && st=WARN
  [ "$CASE_FAIL" = 1 ] && st=FAIL
  [ -n "$CASE_SKIP" ] && { st=SKIP; msg=$CASE_SKIP; }
  QA_RESULTS+=("$ENGINE|$CASE|$st|$msg")
  log "-- $CASE $st ($(( $(date +%s) - CASE_T0 ))s)"
}

# ---------------------------------------------------------------- setup / teardown

# qa_reap_stale removes what an interrupted earlier run left behind: its node and stub processes and its temp
# folders. (Its Postgres databases are dropped by qa_setup, which recreates qa_orch/qa_host from scratch.)
qa_reap_stale() {
  local d f pid cmd n=0 base=${TMPDIR:-/tmp}
  base=${base%/}
  for d in "$base"/qa-sql.*; do
    [ -d "$d" ] && [ "$d" != "$QA_TMP" ] || continue
    for f in "$d"/*.pid; do
      [ -f "$f" ] || continue
      pid=$(cat "$f" 2>/dev/null); cmd=$(ps -o command= -p "$pid" 2>/dev/null)
      case $cmd in *prldevops*|*stub_catalog.py*) kill "$pid" 2>/dev/null; sleep 1; kill -9 "$pid" 2>/dev/null; n=$((n + 1)) ;; esac
    done
  done
  # nodes started from a prebuilt binary or whose pid file was lost: match what this harness launches
  for pid in $(pgrep -f 'stub_catalog\.py' 2>/dev/null); do kill "$pid" 2>/dev/null; n=$((n + 1)); done
  for pid in $(pgrep -f 'qa-sql\.[A-Za-z0-9]+/prldevops' 2>/dev/null); do kill "$pid" 2>/dev/null; n=$((n + 1)); done
  [ "$n" -gt 0 ] && { log "[cleanup] stopped $n process(es) left by an earlier run"; sleep 2; }
  for d in "$base"/qa-sql.*; do
    [ -d "$d" ] && [ "$d" != "$QA_TMP" ] || continue
    rm -rf "$d" && log "[cleanup] removed $d"
  done
  return 0
}

qa_setup() { # qa_setup <sqlite|postgres>
  ENGINE=$1
  local c f
  for c in curl jq openssl base64; do command -v "$c" >/dev/null || { log "missing tool: $c"; return 1; }; done
  if [ "$ENGINE" = sqlite ]; then
    command -v sqlite3 >/dev/null || { log "missing tool: sqlite3"; return 1; }
  else
    for c in psql pg_dump; do command -v "$c" >/dev/null || { log "missing tool: $c (brew install libpq)"; return 1; }; done
    f="$REPO_ROOT/developer/docker-compose.dev.yml"
    [ -n "$QA_PG_USER" ]     || QA_PG_USER=$(cfg_value "$f" POSTGRES_USER)
    [ -n "$QA_PG_PASSWORD" ] || QA_PG_PASSWORD=$(cfg_value "$f" POSTGRES_PASSWORD)
    [ -n "$QA_PG_USER" ] && [ -n "$QA_PG_PASSWORD" ] || { log "set QA_PG_USER and QA_PG_PASSWORD (or run make dev-local-up so they can be read from $f)"; return 1; }
    pg_admin 'select 1' 2>/dev/null || { log "cannot reach postgres at $QA_PG_HOST:$QA_PG_PORT - run make dev-local-up or set QA_PG_HOST/QA_PG_PORT/QA_PG_USER/QA_PG_PASSWORD"; return 1; }
  fi
  if [ -z "$QA_BIN" ]; then
    log "[setup] building the service binary"
    (cd "$REPO_ROOT/src" && go build -o "$QA_TMP/prldevops" .) || { log "go build failed"; return 1; }
    QA_BIN="$QA_TMP/prldevops"
  fi
  [ -x "$QA_BIN" ] || { log "QA_BIN not executable: $QA_BIN"; return 1; }

  # Fresh run identity. Everything secret is random per run and never printed.
  ROOT_PW="Rt-$(rand 18)"; JWT_SECRET=$(openssl rand -base64 32 | tr -d '\n')
  ENC_KEY_A=$(openssl genrsa 2048 2>/dev/null | openssl base64 -A)
  ENC_KEY_B=$(openssl genrsa 2048 2>/dev/null | openssl base64 -A)   # used only by the wrong-key case
  ENC_KEY_CUR=$ENC_KEY_A
  # Canaries: unique strings that must never appear in clear in a database or a log.
  # The password policy needs an upper and a lower case letter, a digit and a special character: the prefix and
  # suffix guarantee them, a purely random string misses a digit about 1 run in 30.
  CAN_USER_PW="Cu!$(rand 20)7"; CAN_USER_PW2="Cv!$(rand 20)8"; CAN_KEY_SECRET="Ck-$(rand 24)"
  CAN_CM_PW="Cm-$(rand 20)"; CAN_CM_KEY="Cn-$(rand 20)"; CAN_TLS_KEY="Ct-$(rand 20)"
  PID_orch=""; PID_host=""; PID_stub=""
  CAN_CM_USER="cmu-$(rand 8)"

  if [ "$ENGINE" = postgres ]; then
    for c in orch host; do
      pg_admin "drop database if exists qa_$c with (force)"; pg_admin "create database qa_$c" || return 1
    done
  fi
  rm -f "$QA_TMP/$ENGINE-"*.db "$QA_TMP/$ENGINE-"*.log
  start_stub || return 1
  log "[setup] $ENGINE: starting orchestrator (:$QA_ORCH_PORT) and host (:$QA_HOST_PORT) nodes"
  start_node orch || return 1
  start_node host || return 1
  TOK=$(tok "$ORCH" root "$ROOT_PW");      [ -n "$TOK" ]      || { log "cannot log in to the orchestrator node"; return 1; }
  TOK_HOST=$(tok "$HOST" root "$ROOT_PW"); [ -n "$TOK_HOST" ] || { log "cannot log in to the host node"; return 1; }
  log "[setup] ok. logs: $QA_TMP/$ENGINE-{orch,host}.log"
}

qa_teardown() { # qa_teardown  (drops the postgres databases unless QA_KEEP=1)
  stop_all
  if [ "$ENGINE" = postgres ] && [ "${QA_KEEP:-0}" != 1 ]; then
    pg_admin "drop database if exists qa_orch with (force)" 2>/dev/null
    pg_admin "drop database if exists qa_host with (force)" 2>/dev/null
  fi
}
