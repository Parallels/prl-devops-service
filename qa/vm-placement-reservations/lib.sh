#!/usr/bin/env bash
# Shared helpers for the vm-placement-reservations QA run.
#
# Source it to drive the runbook by hand:   source qa/vm-placement-reservations/lib.sh && qa_setup
# run.sh sources it and runs the cases.
#
# Written for bash 3.2 (macOS default): no associative arrays, no mapfile, no `set -u`.
# Assumes the local stack is ALREADY up (make dev-local-up, make dev-host-run, host registered)
# and that the catalog already holds a machine called EMPTY-VM.

QA_LIB_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd "$QA_LIB_DIR/../.." && pwd)

: "${ORCH:=http://127.0.0.1:5081/api}"
: "${CAT:=http://127.0.0.1:5080/api}"
: "${HOST:=http://127.0.0.1:5090/api}"
: "${CATALOG_ID:=EMPTY-VM}"          # the catalog machine the creates clone
: "${VERSION:=}"                      # auto-discovered from the catalog when empty
: "${ARCH:=}"                         # auto-discovered, else this mac's architecture
: "${PG_CONTAINER:=devops-postgres}"
: "${PG_USER:=devops}"
: "${ORCH_CONTAINER:=devops-orchestrator}"
: "${CAT_CONTAINER:=devops-catalog}"
# The VM owner decides where the host puts the VM: its home folder (e.g. /Users/<owner>/Parallels).
# "root" maps to /var/root, which the non-root host agent cannot read, so use the mac user that runs it.
: "${QA_OWNER:=$(id -un)}"
: "${QA_HOST_NAME:=}"                 # pick the orchestrator host by name; default is the first one

QA_TMP=${QA_TMP:-$(mktemp -d "${TMPDIR:-/tmp}/qa-placement.XXXXXX")}
QA_LAST="$QA_TMP/last.json"

log() { printf '%s\n' "$*" >&2; }

# ---------------------------------------------------------------- plumbing

# Parse `KEY: value` from a developer config yaml (keeps secrets out of this repo's scripts).
cfg_value() { # cfg_value <file> <key>
  grep -E "^[[:space:]]*$2:" "$1" 2>/dev/null | head -1 \
    | sed -E "s/^[^:]*:[[:space:]]*//; s/[[:space:]]+#.*\$//; s/^[\"']//; s/[\"']\$//"
}

q()  { docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d devops_orchestrator -tA -c "$1"; }
qc() { docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d devops_catalog -tA -c "$1"; }

tok() { # tok <api-base> <password>
  curl -fsS -X POST "$1/v1/auth/token" -H 'Content-Type: application/json' \
    -d "$(jq -nc --arg u root --arg p "$2" '{username:$u,password:$p}')" 2>/dev/null | jq -r '.token // empty'
}

# req <METHOD> <url> <token> [json-body]  -> prints the HTTP code; body lands in $REQ_OUT (default $QA_LAST)
req() {
  local m=$1 u=$2 t=$3 b=${4:-} out=${REQ_OUT:-$QA_LAST}
  if [ -n "$b" ]; then
    curl -sS -o "$out" -w '%{http_code}' -X "$m" "$u" -H "Authorization: Bearer $t" \
      -H 'Content-Type: application/json' -d "$b"
  else
    curl -sS -o "$out" -w '%{http_code}' -X "$m" "$u" -H "Authorization: Bearer $t"
  fi
}

oget() { curl -fsS -H "Authorization: Bearer $TOK" "$ORCH$1"; }
hget() { curl -fsS -H "Authorization: Bearer $TOK_HOST" "$HOST$1"; }
resources() { oget "/v1/orchestrator/overview/$HOST_ID/resources"; }
hardware() { oget "/v1/config/hardware"; }
orch_log() { docker logs ${1:+--since "$1"} "$ORCH_CONTAINER" 2>&1; }

res()       { q "select job_id,host_id,node_id,vm_name,cpu,memory from resource_reservations order by job_id"; }
res_count() { q "select count(*) from resource_reservations"; }

poll_until() { # poll_until <seconds> <shell-condition>
  local t=$1 i=0; shift
  while [ "$i" -lt "$t" ]; do
    if eval "$*"; then return 0; fi
    sleep 1; i=$((i + 1))
  done
  return 1
}

# ---------------------------------------------------------------- settings

set_setting() { # set_setting <KEY> <value> [node]
  local url="$ORCH/v1/orchestrator/settings/values/$1"
  [ -n "${3:-}" ] && url="$url?node=$3"
  req PUT "$url" "$TOK" "$(jq -nc --arg v "$2" '{value:$v}')"
}
del_setting() { # del_setting <KEY> [node]
  local url="$ORCH/v1/orchestrator/settings/values/$1"
  [ -n "${2:-}" ] && url="$url?node=$2"
  req DELETE "$url" "$TOK"
}
set_host_setting() { req PUT "$ORCH/v1/orchestrator/hosts/$HOST_ID/settings/values/$1" "$TOK" "$(jq -nc --arg v "$2" '{value:$v}')"; }
del_host_setting() { req DELETE "$ORCH/v1/orchestrator/hosts/$HOST_ID/settings/values/$1" "$TOK"; }
sync_host() { req POST "$ORCH/v1/orchestrator/settings/sync" "$TOK" "$(jq -nc --arg t "host:$HOST_ID" '{target:$t}')"; }

# ---------------------------------------------------------------- orchestrator lifecycle

wait_orch() { poll_until 90 'curl -fsS -o /dev/null "$ORCH/health/probe" 2>/dev/null'; }
restart_orch() {
  log "  restart orchestrator container..."
  docker restart "$ORCH_CONTAINER" >/dev/null || return 1
  wait_orch || { log "orchestrator did not come back after restart"; return 1; }
  TOK=$(tok "$ORCH" "$PASS_ORCH")
  log "  restart done, orchestrator answering"
  [ -n "$TOK" ]
}

# ---------------------------------------------------------------- creates and jobs

# create_vm <name> <cpu> <memory> [path] [base] [token]  ->  "<http-code> <job-id>"
create_vm() {
  local name=$1 cpu=$2 mem=$3 path=${4:-/v1/orchestrator/machines/async} base=${5:-$ORCH} tk=${6:-$TOK} body code
  body=$(jq -nc --arg n "$name" --arg o "$QA_OWNER" --arg a "$ARCH" --arg cid "$CATALOG_ID" --arg v "$VERSION" \
        --arg con "$CAT_CON" --arg cpu "$cpu" --arg mem "$mem" \
        '{name:$n, owner:$o, architecture:$a,
          catalog_manifest:{catalog_id:$cid, version:$v, architecture:$a, connection:$con,
                            specs:{cpu:$cpu, memory:$mem}},
          start_on_create:false}')
  code=$(REQ_OUT="$QA_TMP/create-$name.json" req POST "$base$path" "$tk" "$body")
  local jid; jid=$(jq -r '.id // empty' "$QA_TMP/create-$name.json" 2>/dev/null)
  if [ "$code" = 202 ] && [ -n "$jid" ]; then
    log "  create $name cpu=$cpu mem=$mem -> 202, job ${jid:0:8}"
  else
    log "  create $name cpu=$cpu mem=$mem -> HTTP $code (POST $base$path)"
    log "         body: $(head -c 400 "$QA_TMP/create-$name.json" 2>/dev/null)"
  fi
  echo "$code $jid"
}
host_create() { create_vm "$1" "$2" 1024 /v1/machines/async "$HOST" "$TOK_HOST"; }   # straight to the host agent

job_json() { curl -fsS -H "Authorization: Bearer ${2:-$TOK}" "${3:-$ORCH}/v1/jobs/$1"; }
job() { job_json "$@" | jq '{id,state,message,error,progress}'; }   # pretty view, for manual use
job_error() { job_json "$@" 2>/dev/null | jq -r '.error // .message // ""'; }

# diag_stall: evidence for a job that has stopped moving - is Parallels answering, and what does the
# host agent itself say about its jobs? (Its log lines live in the terminal running `make dev-host-run`.)
diag_stall() {
  log "  diag  job has not moved for 60s. Checking the host side:"
  local t0 t1 pid
  t0=$(date +%s); prlctl list -a >/dev/null 2>&1 & pid=$!
  local i=0; while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 8 ]; do sleep 1; i=$((i + 1)); done
  if kill -0 "$pid" 2>/dev/null; then
    kill "$pid" 2>/dev/null
    log "  diag  prlctl list did NOT answer within 8s - Parallels Desktop is hung or waiting on a dialog (license, update, permission)"
  else
    t1=$(date +%s); log "  diag  prlctl list answered in $((t1 - t0))s - Parallels is responsive"
  fi
  if [ -n "${TOK_HOST:-}" ]; then
    log "  diag  host agent's newest jobs:"
    curl -fsS -m 10 -H "Authorization: Bearer $TOK_HOST" "$HOST/v1/jobs" 2>/dev/null \
      | jq -c '(if type=="array" then . else (.jobs // []) end) | sort_by(.updated_at // .created_at // "") | reverse | .[0:3][] | {id:(.id[0:8]),state,progress,message,error}' 2>/dev/null \
      | cut -c1-400 | sed 's/^/          /' >&2
  fi
  log "  diag  now read the terminal running 'make dev-host-run' - the host's own log shows the step it is in"
}

wait_job() { # wait_job <id> [timeout-s] [base] [token] -> prints the terminal state; narrates progress on stderr
  local id=$1 t=${2:-300} base=${3:-$ORCH} tk=${4:-$TOK} js s line last="" i=0 same=0 diagnosed=0
  if [ -z "$id" ] || [ "$id" = null ]; then
    log "  wait  no job id (the create was not accepted) - nothing to wait for"
    echo nojob; return 1
  fi
  while [ "$i" -lt "$t" ]; do
    js=$(job_json "$id" "$tk" "$base" 2>/dev/null)
    s=$(echo "$js" | jq -r '.state // empty' 2>/dev/null)
    line="state=${s:-?} progress=$(echo "$js" | jq -r '(.progress // "")|tostring' 2>/dev/null) $(echo "$js" | jq -r '.message // ""' 2>/dev/null | cut -c1-90)"
    if [ "$line" != "$last" ]; then log "  wait  job ${id:0:8} +${i}s $line"; last=$line; same=0
    else
      same=$((same + 2))
      [ $((same % 30)) -eq 0 ] && log "  wait  job ${id:0:8} +${i}s (no change for ${same}s) $line"
    fi
    case $s in completed|failed|cancelled|canceled) echo "$s"; return 0 ;; esac
    if [ "$same" -ge 60 ] && [ "$diagnosed" = 0 ] && [ "$base" = "$ORCH" ]; then diag_stall >&2; diagnosed=1; fi
    sleep 2; i=$((i + 2))
  done
  log "  wait  job ${id:0:8} not finished after ${t}s (last: $line)"
  echo timeout; return 1
}

# Delete every qa-plc-* VM (orchestrator view, then the host's own), except the name in $1.
cleanup_vms() {
  local keep=${1:-} id
  for id in $(curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/machines" 2>/dev/null \
      | jq -r --arg k "$keep" '.[]? | select(((.Name // "")|startswith("qa-plc-")) and ((.Name // "") != $k)) | .ID'); do
    curl -sS -o /dev/null -X DELETE "$ORCH/v1/orchestrator/machines/$id" -H "Authorization: Bearer $TOK"
  done
  if [ -n "${TOK_HOST:-}" ]; then
    for id in $(curl -fsS -H "Authorization: Bearer $TOK_HOST" "$HOST/v1/machines" 2>/dev/null \
        | jq -r --arg k "$keep" '.[]? | select(((.Name // .name // "")|startswith("qa-plc-")) and ((.Name // .name // "") != $k)) | (.ID // .id)'); do
      curl -sS -o /dev/null -X DELETE "$HOST/v1/machines/$id" -H "Authorization: Bearer $TOK_HOST"
    done
  fi
}

# Between cases: let in-flight claims drain, delete leftovers, require an empty ledger.
reset_state() {
  local i=0 n
  n=$(res_count)
  while [ "$n" != 0 ] && [ "$i" -lt 180 ]; do
    [ $((i % 10)) -eq 0 ] && log "  wait  ledger still holds $n reservation(s) (+${i}s)"
    sleep 1; i=$((i + 1)); n=$(res_count)
  done
  [ "$n" = 0 ] || log "  warn  ledger still holds $n reservation(s) after 180s"
  log "  clean leftover qa-plc-* VMs (keeping '${KEEP_NAME:-none}')"
  cleanup_vms "${KEEP_NAME:-}"
  sleep 2
}

ensure_smoke() { # the E3 name guard needs one registered VM
  curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/machines" 2>/dev/null \
    | jq -e --arg n qa-plc-smoke '[.[]? | select(.Name == $n)] | length > 0' >/dev/null && return 0
  local out; out=$(create_vm qa-plc-smoke 1 1024)
  [ "$(wait_job "${out##* }" 600)" = completed ]
}

# ---------------------------------------------------------------- results

QA_RESULTS=()
CASE=""; CASE_FAIL=0; CASE_NOTES=""; CASE_SKIP=""

case_begin() { CASE=$1; CASE_FAIL=0; CASE_NOTES=""; CASE_SKIP=""; CASE_T0=$(date +%s); log ""; log "== $1: $2"; }
ck()   { local d=$1; shift; if eval "$*"; then log "  ok    $d"; else log "  FAIL  $d"; CASE_FAIL=1; CASE_NOTES="$CASE_NOTES; $d"; fi; }
note() { log "  note  $*"; CASE_NOTES="$CASE_NOTES; $*"; }
case_skip() { CASE_SKIP=$1; log "  skip  $1"; }
case_end() {
  local st=PASS msg=${CASE_NOTES#; }
  [ "$CASE_FAIL" = 1 ] && st=FAIL
  [ -n "$CASE_SKIP" ] && { st=SKIP; msg=$CASE_SKIP; }
  QA_RESULTS+=("$CASE|$st|$msg")
  log "-- $CASE $st ($(( $(date +%s) - CASE_T0 ))s)"
}

# ---------------------------------------------------------------- setup

# qa_setup: verify the running stack, authenticate, discover the fixture, mint an API key.
qa_setup() {
  local c cat_row pin f
  for c in docker curl jq; do command -v "$c" >/dev/null || { log "missing tool: $c"; return 1; }; done

  for c in "$PG_CONTAINER" "$CAT_CONTAINER" "$ORCH_CONTAINER"; do
    [ "$(docker inspect -f '{{.State.Running}}' "$c" 2>/dev/null)" = true ] \
      || { log "container $c is not running - start the stack first (make dev-local-up)"; return 1; }
  done

  log "[setup] checking containers, reading config, authenticating"
  PASS_ORCH=${QA_ROOT_PASSWORD:-$(cfg_value "$REPO_ROOT/developer/config/orchestrator.yaml" ROOT_PASSWORD)}
  PASS_CAT=${QA_ROOT_PASSWORD:-$(cfg_value "$REPO_ROOT/developer/config/catalog.yaml" ROOT_PASSWORD)}
  PASS_HOST=${QA_ROOT_PASSWORD:-$(cfg_value "$REPO_ROOT/developer/config/host.yaml" ROOT_PASSWORD)}
  ORCH_PIN=$(cfg_value "$REPO_ROOT/developer/config/orchestrator.yaml" ORCHESTRATOR_NODE_ID)

  TOK=$(tok "$ORCH" "$PASS_ORCH");     [ -n "$TOK" ]     || { log "cannot authenticate to the orchestrator ($ORCH)"; return 1; }
  TOK_CAT=$(tok "$CAT" "$PASS_CAT");   [ -n "$TOK_CAT" ] || { log "cannot authenticate to the catalog ($CAT)"; return 1; }
  TOK_HOST=$(tok "$HOST" "$PASS_HOST")
  [ -n "$TOK_HOST" ] || log "warn: host agent at $HOST not reachable or ROOT_PASSWORD not set in developer/config/host.yaml - host-direct cases will be skipped"

  log "[setup] finding the host registered with the orchestrator"
  # The host the placement runs against
  HOST_ID=$(oget /v1/orchestrator/hosts | jq -r --arg n "$QA_HOST_NAME" \
            '[.[] | select($n == "" or .host == $n or .name == $n)][0].id // empty')
  [ -n "$HOST_ID" ] || { log "no host registered with the orchestrator (make dev-host-register ...)"; return 1; }

  log "[setup] looking up catalog machine $CATALOG_ID"
  # The fixture: EMPTY-VM as the catalog stores it
  cat_row=$(qc "select catalog_id||'|'||version||'|'||architecture from catalog_manifests where lower(catalog_id)=lower('$CATALOG_ID') limit 1" 2>/dev/null)
  if [ -z "$cat_row" ]; then
    log "catalog machine '$CATALOG_ID' not found in the catalog's catalog_manifests table"
    return 1
  fi
  CATALOG_ID=${cat_row%%|*}; cat_row=${cat_row#*|}
  [ -n "$VERSION" ] || VERSION=${cat_row%%|*}
  [ -n "$ARCH" ]    || ARCH=${cat_row#*|}
  [ -n "$ARCH" ]    || { case $(uname -m) in arm64) ARCH=arm64 ;; *) ARCH=amd64 ;; esac; }

  # A throwaway API key on the catalog node: the orchestrator reads the manifest with it and the
  # host pulls the pack with it. Fresh random secret per run. The server normalises the key name
  # (upper-case) and returns `encoded` = base64(key:secret), which is what X-Api-Key must carry.
  log "[setup] creating a throwaway catalog API key"
  QA_KEY="qa-$(date +%s)"; QA_SECRET=$(openssl rand -hex 12)
  c=$(REQ_OUT="$QA_TMP/key.json" req POST "$CAT/v1/auth/api_keys" "$TOK_CAT" \
      "$(jq -nc --arg k "$QA_KEY" --arg s "$QA_SECRET" '{name:$k,key:$k,secret:$s}')")
  case $c in 2*) ;; *) log "could not create a catalog API key (HTTP $c): $(head -c 300 "$QA_TMP/key.json")"; return 1 ;; esac
  QA_KEY_ENC=$(jq -r '.encoded // empty' "$QA_TMP/key.json")
  QA_KEY=$(jq -r '.key // empty' "$QA_TMP/key.json")
  [ -n "$QA_KEY_ENC" ] && [ -n "$QA_KEY" ] || { log "API key response had no key/encoded fields: $(head -c 300 "$QA_TMP/key.json")"; return 1; }
  # api_key= takes the `encoded` value (base64 of key:secret): the orchestrator sends it verbatim as X-Api-Key.
  CAT_CON="provider=local-storage;host=catalog:5080;api_key=$QA_KEY_ENC"

  log "[setup] checking 'catalog' resolves from the mac and from the orchestrator container"
  # `catalog` must resolve from the mac (host agent pulls) and from the container (manifest read)
  curl -fsS -o /dev/null http://catalog:5080/api/health/probe 2>/dev/null \
    || { log "the mac cannot resolve 'catalog' - add '127.0.0.1 catalog' to /etc/hosts (sudo; the script will not do it)"; return 1; }
  docker exec "$ORCH_CONTAINER" sh -c 'curl -fsS -o /dev/null http://catalog:5080/api/health/probe' 2>/dev/null \
    || { log "the orchestrator container cannot reach catalog:5080"; return 1; }

  log "[setup] checking the catalog serves $CATALOG_ID $VERSION $ARCH with that key"
  c=$(curl -sS -o "$QA_TMP/pack-check.txt" -w '%{http_code}' -r 0-0 -H "X-Api-Key: $QA_KEY_ENC" \
      "$CAT/v1/catalog/local/$CATALOG_ID/$VERSION/$ARCH/pack")
  case $c in
    200|206) ;;
    *) log "the catalog pack route answered HTTP $c for $CATALOG_ID/$VERSION/$ARCH"
       log "  body: $(head -c 300 "$QA_TMP/pack-check.txt" 2>/dev/null)"
       case $c in
         401) log "  -> the API key was not accepted" ;;
         404) if grep -q 'resource .* not found' "$QA_TMP/pack-check.txt" 2>/dev/null; then
                log "  -> the route is NOT registered: CATALOG_LOCAL_HTTP_ENABLED / CATALOG_LOCAL_PATH in developer/config/catalog.yaml,"
                log "     or the catalog image is older than the feature (make dev-local-build, then recreate the container)"
              else
                log "  -> the route exists but has no artifact: the manifest row has no pack file under the served directory."
                log "     manifest row in the catalog database (catalog_id | path | pack_file | pack_size):"
                qc "select catalog_id||' | '||coalesce(path,'')||' | '||coalesce(pack_file,'')||' | '||coalesce(pack_size::text,'') from catalog_manifests where lower(catalog_id)=lower('$CATALOG_ID')" 2>&1 | sed 's/^/       /' >&2
                log "     what the catalog CONTAINER sees under /var/lib/devops/catalog-machines:"
                docker exec "$CAT_CONTAINER" find /var/lib/devops/catalog-machines -maxdepth 3 2>&1 | head -20 | sed 's/^/       /' >&2
                log "     catalog log lines about the local catalog / uploads:"
                docker logs --tail 400 "$CAT_CONTAINER" 2>&1 | grep -iE 'catalog/local|local catalog|artifact|upload|resolves outside|not usable|root' | tail -8 | sed 's/^/       /' >&2
                log "     Files on the Mac in developer/data/catalog-machines (the bind mount):"
                ( cd "$REPO_ROOT/developer/data/catalog-machines" 2>/dev/null && find . -maxdepth 3 | head -20 | sed 's/^/       /' ) >&2
                log "     Empty? Push the machine again:  prldevops push developer/pdfile/push-to-local.pdfile"
              fi ;;
       esac
       return 1 ;;
  esac

  log "[setup] waiting for the host to report resources (up to 90s)"
  # Baseline numbers
  poll_until 90 'F_CPU=$(resources 2>/dev/null | jq -r ".total_available.logical_cpu_count // empty"); [ -n "$F_CPU" ] && [ "$F_CPU" != null ]' \
    || { log "host has not reported its resources yet"; return 1; }
  MID=$(hardware | jq -r '.machine_id // empty')
  KEEP_NAME=qa-plc-smoke

  log "stack ok: host=$HOST_ID  F_CPU=$F_CPU  machine_id=$MID  node_pin=${ORCH_PIN:-<none>}"
  log "fixture : $CATALOG_ID $VERSION $ARCH   (api key $QA_KEY)   vm owner: $QA_OWNER"
  log "scratch : $QA_TMP"
  return 0
}

# node_diag <KEY>: what the node layer actually holds for a key - stored rows, this process's
# machine id, and the effective entry as the API reports it.
node_diag() {
  log "  diag  machine_id=$(hardware | jq -r '.machine_id // "-"')  node_id=$(hardware | jq -r '.orchestrator_node_id // "-"')"
  log "  diag  setting_values rows for $1:"
  q "select scope||' = '||value from setting_values where key='$1' order by scope" 2>&1 | sed 's/^/          /' >&2
  log "  diag  effective entry:"
  oget /v1/settings/values 2>/dev/null | jq -c --arg k "$1" '.effective[]? | select(.key==$k) | {effective,source,node_value,orchestrator_value,shadowed_by}' 2>&1 | sed 's/^/          /' >&2
  log "  diag  boot lines: $(orch_log 10m | grep -E 'Node identity|Machine id was already observed|Capacity reservations enabled' | tail -3 | tr '\n' '|')"
}
