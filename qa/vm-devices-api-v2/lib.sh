#!/usr/bin/env bash
# Shared helpers for the vm-devices-api-v2 QA run.
#
# Source it to drive the runbook by hand:
#   source qa/vm-devices-api-v2/lib.sh && qa_setup
# run.sh sources it and runs the cases.
#
# Written for bash 3.2 (macOS default): no associative arrays, no mapfile, no `set -u`.
# MUST run on the mac that runs the host module — it checks the .pvm filesystem and
# consults prlctl directly, so it is a Mac-only script by nature.
# Assumes qa-1 / qa-2 are throwaway clones (Parallels VMs) and Parallels Desktop is up.

QA_LIB_DIR=$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" && pwd)   # $0 covers `source` from zsh, where BASH_SOURCE is empty
REPO_ROOT=$(cd "$QA_LIB_DIR/../.." && pwd)

: "${HOST_API:=http://127.0.0.1:5090/api}"        # host module (developer/config/host.yaml API_PORT)
: "${ORCH_API:=http://127.0.0.1:5081/api}"        # orchestrator (make dev-local-up)
: "${VM:=qa-1}"                                    # throwaway clone, stopped when the run starts
: "${VM2:=qa-2}"                                   # second throwaway clone (image_in_use guard)
: "${ISO:=}"                                       # required: absolute .iso path on this mac
: "${ORCH_HOST_ID:=}"                              # host id or name registered with the orchestrator (O-cases)

QA_TMP=${QA_TMP:-$(mktemp -d "${TMPDIR:-/tmp}/qa-devices.XXXXXX")}
QA_LAST="$QA_TMP/last.json"
QA_RESULTS=()
CREATED_DEVICES=""
CREATED_VMS_TAMED=""

log() { printf '%s\n' "$*" >&2; }

# Parse `KEY: value` from a developer config yaml (keeps secrets out of this repo's scripts).
cfg_value() { sed -n "s/^[[:space:]]*${2}:[[:space:]]*\"\{0,1\}\([^\"#]*\)\"\{0,1\}.*/\1/p" "$1" 2>/dev/null | tr -d ' ' | head -1; }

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

# dv <METHOD> <path> [body] [base] [token]  -> prints the HTTP code; body lands in $QA_LAST.
# <path> carries the version segment itself, e.g. /v2/machines/qa-1/devices.
dv() {
  local m=$1 p=$2 b=${3:-} base=${4:-$HOST_API} t=${5:-$TOK_HOST}
  REQ_OUT=$QA_LAST req "$m" "$base$p" "$t" "$b"
}

jq_get() { jq -r "($1) | if . == null then empty else . end" "$QA_LAST" 2>/dev/null; }          # jq_get '.device.name'
jq_has() { jq -e "$1" "$QA_LAST" >/dev/null 2>&1; }                # jq_has '.stack[0].error=="not_found"'
body_head() { head -c 400 "$QA_LAST" 2>/dev/null; }

# ---- prlctl (the QA box IS the host) ----

prl_field() { prlctl list "$1" -i --json 2>/dev/null | jq -r "(if type==\"array\" then .[0] else . end) | $2 // empty"; }   # prl_field qa-1 .State
prl_vm_exists() { prlctl list --json -a 2>/dev/null | jq -e --arg n "$1" '(if type=="array" then .[] else . end) | select((.Name // .name)==$n)' >/dev/null 2>&1; }
vm_home() { prl_field "$1" '.Home'; }
prl_hardware_dump() { prlctl list "$1" -i --json 2>/dev/null; }   # land it in $QA_TMP for the record

wait_state() { # wait_state <vm> <state> <seconds>
  local i s; for i in $(seq 1 "$3"); do s=$(prl_field "$1" '.State'); [ "$s" = "$2" ] && return 0; sleep 1; done
  log "  note  $1 stayed in state '${s:-?}', wanted $2 after ${3}s"; return 1
}

# ---- device-API shorthands ----

d_list()   { dv GET  "/v2/machines/$VM/devices"; }
d_get()    { dv GET  "/v2/machines/$VM/devices/$1"; }
d_add()    { dv POST "/v2/machines/$VM/devices" "$1"; }
d_patch()  { dv PATCH "/v2/machines/$VM/devices/$1" "$2"; }
d_del()    { dv DELETE "/v2/machines/$VM/devices/$1"; }
track()    { CREATED_DEVICES="$CREATED_DEVICES $1"; }

# snapshot shorthands (v1 API — the feature reuses the existing snapshots surface)
snap_take() { dv POST "/v1/machines/$VM/snapshots" "$(jq -nc --arg n "$1" '{snapshot_name:$n}')"; }
snap_list() { prlctl snapshot-list "$VM" -j 2>/dev/null | jq -r 'keys[]'; }   # prlctl, not the v1 list: that one reads a DB mirror that can be empty
snap_ids_by_name() { prlctl snapshot-list "$VM" -j 2>/dev/null | jq -r --arg n "$1" 'to_entries[]|select(.value.name==$n)|.key'; }
snap_delete() { prlctl snapshot-delete "$VM" -i "$1" >/dev/null 2>&1; }

# ---- state control ----

# reset_devices leaves the VM with only its boot disk: all snapshots gone, every
# non-hdd0 device destroyed. Cases call it first so they start from a known shape.
reset_devices() {
  local id name type
  for id in $(snap_list); do snap_delete "$id" >/dev/null; done
  d_list >/dev/null
  for name in $(jq -r '.devices[]?.name' "$QA_LAST" 2>/dev/null); do
    [ "$name" = "hdd0" ] && continue
    type=$(jq -r --arg n "$name" '.devices[]?|select(.name==$n)|.type' "$QA_LAST")
    if [ "$type" = "hdd" ]; then d_del "$name?image=destroy" >/dev/null; else d_del "$name" >/dev/null; fi
  done
  CREATED_DEVICES=""
}

ensure_stopped() { [ "$(prl_field "$1" '.State')" = "stopped" ] || { prlctl stop "$1" >/dev/null 2>&1; wait_state "$1" stopped 60; }; }
ensure_running() { [ "$(prl_field "$1" '.State')" = "running" ] || { prlctl start "$1" >/dev/null 2>&1; wait_state "$1" running 90; }; }

# ---------------------------------------------------------------- case machinery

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

qa_setup() {
  local c
  for c in curl jq prlctl; do command -v "$c" >/dev/null || { log "missing tool: $c (run the QA on the Parallels Desktop mac)"; return 1; }; done

  [ -n "$ISO" ] || { log "ISO=/absolute/path/to.some.iso is required (export ISO=...)"; return 1; }
  case "$ISO" in /*) ;; *) log "ISO must be an absolute path: $ISO"; return 1 ;; esac
  [ -f "$ISO" ] || { log "ISO not found: $ISO"; return 1; }

  prl_vm_exists "$VM"  || { log "prlctl does not know VM '$VM' — create it as a throwaway clone first"; return 1; }
  prl_vm_exists "$VM2" || { log "prlctl does not know VM '$VM2' — create it as a throwaway clone first"; return 1; }

  TOK_HOST=${TOK:-$(tok "$HOST_API" "${QA_ROOT_PASSWORD:-$(cfg_value "$REPO_ROOT/developer/config/host.yaml" ROOT_PASSWORD)}")}
  [ -n "$TOK_HOST" ] || { log "no token for $HOST_API — export TOK or set ROOT_PASSWORD in developer/config/host.yaml"; return 1; }

  local code; code=$(dv GET "/v2/machines/$VM/devices")
  if [ "$code" != 200 ]; then
    log "GET /v2/machines/$VM/devices answered $code — is the host module up on $HOST_API with the v2 routes?"
    log "         body: $(body_head)"; return 1
  fi

  # orchestrator (O-cases) — missing orchestrator only disables those cases
  TOK_ORCH=""
  if [ -n "$ORCH_HOST_ID" ]; then
    TOK_ORCH=$(tok "$ORCH_API" "${QA_ROOT_PASSWORD:-$(cfg_value "$REPO_ROOT/developer/config/orchestrator.yaml" ROOT_PASSWORD)}")
    if [ -z "$TOK_ORCH" ]; then
      log "warn: orchestrator at $ORCH_API unreachable or no token — O-cases will SKIP"
    else
      code=$(REQ_OUT="$QA_TMP/hosts.json" req GET "$ORCH_API/v1/orchestrator/hosts" "$TOK_ORCH")
      if [ "$code" != 200 ] || ! jq -e --arg h "$ORCH_HOST_ID" '..|objects|select((.ID//.id//.Name//.name)==$h)' "$QA_TMP/hosts.json" >/dev/null 2>&1; then
        log "warn: host '$ORCH_HOST_ID' not found on the orchestrator — O-cases will SKIP"
        TOK_ORCH=""
      fi
    fi
  else
    log "note: ORCH_HOST_ID not set — O-cases will SKIP"
  fi

  ensure_stopped "$VM" || return 1
  log "setup ok: host=$HOST_API vm=$VM vm2=$VM2 iso=$ISO orch=${TOK_ORCH:+yes}${TOK_ORCH:-no}"
  return 0
}

qa_cleanup() {
  local d
  [ "${QA_KEEP:-0}" = 1 ] && { log "QA_KEEP=1 — leaving created devices and snapshots for inspection"; return 0; }
  for d in $CREATED_DEVICES; do d_del "$d?image=destroy" >/dev/null; done
  CREATED_DEVICES=""
  reset_devices >/dev/null 2>&1
}

report() {
  local r id st msg out="${QA_REPORT:-$QA_TMP/results.md}" npass=0 nfail=0 nskip=0
  {
    echo "# vm-devices-api-v2 QA run $(date '+%Y-%m-%d %H:%M')"
    echo
    echo "host=$HOST_API  vm=$VM  vm2=$VM2  iso=$ISO  prlctl=$(prlctl --version 2>/dev/null | head -1)"
    echo
    echo "| Case | Result | Notes |"
    echo "|---|---|---|"
  } >"$out"
  log ""; log "================ results ================"
  for r in "${QA_RESULTS[@]}"; do
    id=${r%%|*}; r=${r#*|}; st=${r%%|*}; msg=${r#*|}
    printf '%-4s %-5s %s\n' "$id" "$st" "$msg" >&2
    echo "| $id | $st | $msg |" >>"$out"
    case $st in PASS) npass=$((npass + 1)) ;; FAIL) nfail=$((nfail + 1)) ;; *) nskip=$((nskip + 1)) ;; esac
  done
  log "-----------------------------------------"
  log "pass=$npass fail=$nfail skip=$nskip   report: $out"
  log "prlctl: $(prlctl --version 2>/dev/null | head -1)   commit: $(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null)"
  [ "$nfail" = 0 ]
}

# slug_is <slug> — the last response's stack[0].error equals the slug.
slug_is() { jq -r '.stack[0].error // empty' "$QA_LAST" 2>/dev/null | grep -qx "$1"; }
