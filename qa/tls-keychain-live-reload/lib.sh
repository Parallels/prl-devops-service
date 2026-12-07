#!/usr/bin/env bash
# Shared helpers for the TLS Keychain & live-reload QA run.
#
# Source it to drive the runbook by hand:
#   source qa/tls-keychain-live-reload/lib.sh && qa_setup
# run.sh sources it and runs the automated cases.
#
# Written for bash 3.2 (macOS default): no associative arrays, no mapfile, no `set -u`.
# Mac-only by nature: the Keychain cases call /usr/bin/security and codesign.
#
# Secrets rule (runbook §Rules): nothing here takes a password as an argument from
# a human. Throwaway keychain/p12 passwords are RANDOM and land in files under
# $QA_TMP (0600); real credentials (the API token) are minted, never pasted.

QA_LIB_DIR=$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" && pwd)
REPO_ROOT=$(cd "$QA_LIB_DIR/../.." && pwd)

: "${BIN:=$REPO_ROOT/prldevops}"                    # the signed-under-test binary (Build and sign)
: "${QA_PORT:=15443}"                               # TLS port the qa service listens on
: "${QA_API_PORT:=15080}"                            # plain HTTP port
: "${SYSKC:=/Library/Keychains/System.keychain}"
: "${TEAM:=4C6364ACXT}"                              # company Developer ID team
CN_BASE="prl-devops-qa-delete-me"                    # every test identity is named *-delete-me

QA_TMP=${QA_TMP:-$(mktemp -d "${TMPDIR:-/tmp}/qa-tls.XXXXXX")}
chmod 700 "$QA_TMP"
QA_RESULTS=""
QA_SVC_PID=""
O=/usr/bin/openssl    # LibreSSL on purpose: Homebrew openssl 3/4 builds p12s `security import` rejects

log() { printf '%s\n' "$*" >&2; }

# ---------------------------------------------------------------------------
# Certificates (self-signed, throwaway, everything under $QA_TMP)
# ---------------------------------------------------------------------------

# gen_cert <name> <rsa|ec> [days] [not_after_offset_days]
# Writes $QA_TMP/<name>.crt/.key (plus <name>.pem concatenated for env source).
gen_cert() {
  local name=$1 kind=${2:-rsa} days=${3:-2} shift_after=${4:-0}
  local key="$QA_TMP/$name.key" crt="$QA_TMP/$name.crt"
  local cn="$name.$CN_BASE"
  local nb; nb=$(date -u -v-1H +"%Y%m%d%H%M%SZ")
  local na; na=$(date -u -v+"$((days * 24 + shift_after * 24))"H +"%Y%m%d%H%M%SZ" 2>/dev/null || date -u -v+2d +"%Y%m%d%H%M%SZ")

  if [ "$kind" = ec ]; then
    "$O" ecparam -name prime256v1 -genkey -noout -out "$key" 2>/dev/null
    "$O" req -new -x509 -key "$key" -out "$crt" -days "$days" \
      -subj "/CN=$cn" -not_before "$nb" -not_after "$na" 2>/dev/null \
    || "$O" req -new -x509 -key "$key" -out "$crt" -days "$days" -subj "/CN=$cn"
  else
    "$O" genrsa -out "$key" 2048 2>/dev/null
    "$O" req -new -x509 -key "$key" -out "$crt" -days "$days" \
      -subj "/CN=$cn" -not_before "$nb" -not_after "$na" 2>/dev/null \
    || "$O" req -new -x509 -key "$key" -out "$crt" -days "$days" -subj "/CN=$cn"
  fi
  cat "$crt" "$key" > "$QA_TMP/$name.pem"
  serial_of "$crt" > "$QA_TMP/$name.serial"
  log "gen_cert $name ($kind) serial=$(cat "$QA_TMP/$name.serial")"
}

# serial_of <cert.pem> -> hex serial
serial_of() { "$O" x509 -in "$1" -noout -serial 2>/dev/null | cut -d= -f2; }

# b64 file content (base64 env source values)
b64of() { base64 < "$1" | tr -d '\n'; }

# ---------------------------------------------------------------------------
# Setup
# ---------------------------------------------------------------------------

# qa_setup — throwaway root password + the test certificates (A, B, EC, expired,
# mismatched key). Run once before the cases.
qa_setup() {
  randfile "$QA_TMP/rootpw"
  gen_cert a rsa 2 0
  gen_cert b rsa 2 0
  gen_cert ec ec 2 0
  # a genuinely expired cert:
  local crt="$QA_TMP/exp.crt" key="$QA_TMP/exp.key"
  "$O" genrsa -out "$key" 2048 2>/dev/null
  "$O" req -new -x509 -key "$key" -out "$crt" -days 1 -subj "/CN/expired.$CN_BASE" \
    -not_before 20200101000000Z -not_after 20200102000000Z 2>/dev/null \
  || "$O" req -new -x509 -key "$key" -out "$crt" -subj "/CN=expired.$CN_BASE" -set_serial 99 \
       -days -3650 2>/dev/null
  cat "$crt" "$key" > "$QA_TMP/exp.pem"
  # a key-mismatch pair: cert b with cert a's key
  cp "$QA_TMP/b.crt" "$QA_TMP/mismatch.crt"
  cp "$QA_TMP/a.key" "$QA_TMP/mismatch.key"
  log "qa_setup done in $QA_TMP"
}

# ---------------------------------------------------------------------------
# API helpers
# ---------------------------------------------------------------------------

QA_API="http://127.0.0.1:${QA_API_PORT}/api"

# qa_token -> mints a root token into QA_TOK (token value never printed)
qa_token() {
  local pw; pw=$(cat "$QA_TMP/rootpw" 2>/dev/null || true)
  [ -n "$pw" ] || { log "qa_token: no rootpw file"; return 1; }
  QA_TOK=$(curl -fsS -X POST "$QA_API/v1/auth/token" -H 'Content-Type: application/json' \
    -d "{\"username\":\"root\",\"password\":\"$pw\"}" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
  [ -n "$QA_TOK" ]
}

# api <METHOD> <path-with-leading-slash> [json-body] -> code to stdout, body to $QA_TMP/last.json
api() {
  local m=$1 p=$2 b=${3:-}
  if [ -n "$b" ]; then
    curl -sS -o "$QA_TMP/last.json" -w '%{http_code}' -X "$m" "$QA_API$p" \
      -H "Authorization: Bearer $QA_TOK" -H 'Content-Type: application/json' -d "$b"
  else
    curl -sS -o "$QA_TMP/last.json" -w '%{http_code}' -X "$m" "$QA_API$p" \
      -H "Authorization: Bearer $QA_TOK"
  fi
}

# probe_status -> the /health/probe status string (OK | DRAINING)
probe_status() { curl -fsS "$QA_API/health/probe" | sed -n 's/.*"status":"\([^"]*\)".*/\1/p'; }

# served_serial <port> -> serial of the cert served on the TLS port
served_serial() {
  echo | "$O" s_client -connect "127.0.0.1:${1:-$QA_PORT}" 2>/dev/null \
    | "$O" x509 -noout -serial 2>/dev/null | cut -d= -f2
}

# tls_handshake_ok <port> [tls1_2|tls1_3] -> 0 when a full handshake completes
# (the server certificate actually arrived — a blocked keychain sign yields an
# alert/close with no certificate instead)
tls_handshake_ok() {
  local port=${1:-$QA_PORT} ver=${2:-tls1_2}
  local flag; [ "$ver" = tls1_3 ] && flag=-tls1_3 || flag=-tls1_2
  echo | perl -e 'alarm 20; exec @ARGV' "$O" s_client -connect "127.0.0.1:$port" "$flag" </dev/null 2>&1 \
    | grep -q 'subject=\|BEGIN CERTIFICATE'
}

# ---------------------------------------------------------------------------
# The qa service under test
# ---------------------------------------------------------------------------

# qa_service_start [extra env assignments...]  (QA_TLS_SRC: env|file|keychain)
# Runs a COPY of the binary inside $QA_TMP so the prldevops_config.yaml it loads
# lives next to the executable (that is where the loader and the file reloader
# look), and so Keychain ACLs can name an exact, stable path.
qa_service_start() {
  RUN_BIN="$QA_TMP/prldevops"
  cp -f "$BIN" "$RUN_BIN" || return 1
  local conf="$QA_TMP/prldevops_config.yaml"
  cat > "$conf" <<EOF
environment:
  API_PORT: "$QA_API_PORT"
  TLS_ENABLED: "true"
  TLS_PORT: "$QA_PORT"
  TLS_CERT_RELOAD_INTERVAL: "3"
  LOG_LEVEL: "info"
  DATABASE_FOLDER: "$QA_TMP/db"
EOF
  local i
  ( cd "$QA_TMP" && env ROOT_PASSWORD="$(cat "$QA_TMP/rootpw")" "$@" "$RUN_BIN" >"$QA_TMP/service.log" 2>&1 & echo $! > "$QA_TMP/svc.pid" )
  QA_SVC_PID=$(cat "$QA_TMP/svc.pid")
  for i in $(seq 1 60); do
    probe_status >/dev/null 2>&1 && return 0
    sleep 0.5
  done
  log "qa_service_start: service did not come up; last log lines:"
  tail -20 "$QA_TMP/service.log" >&2
  return 1
}

qa_service_stop() {
  [ -n "$QA_SVC_PID" ] && kill "$QA_SVC_PID" 2>/dev/null
  wait "$QA_SVC_PID" 2>/dev/null
  QA_SVC_PID=""
}

# qa_sighup -> SIGHUP the service (config reload trigger)
qa_sighup() { kill -HUP "$QA_SVC_PID" 2>/dev/null; }

# ---------------------------------------------------------------------------
# Keychain helpers (throwaway keychain unless a case names SYSKC explicitly)
# ---------------------------------------------------------------------------

# qa_keychain_init -> creates $QA_TMP/qa.keychain-db unlocked for the run
qa_keychain_init() {
  QA_KC="$QA_TMP/qa-$RANDOM.keychain-db"
  randfile "$QA_TMP/qa-kc.pw"
  /usr/bin/security create-keychain -p "$(cat "$QA_TMP/qa-kc.pw")" "$QA_KC" || return 1
  /usr/bin/security set-keychain-settings -u "$QA_KC" >/dev/null 2>&1
  /usr/bin/security unlock-keychain -p "$(cat "$QA_TMP/qa-kc.pw")" "$QA_KC"
}

# import_identity <cert> <key> <keychain> <label> — non-extractable (-x), ACL
# naming the RUN binary ($RUN_BIN, the copy under test) and /usr/bin/security.
import_identity() {
  local crt=$1 key=$2 kc=$3 label=$4
  randfile "$QA_TMP/p12.pw"
  "$O" pkcs12 -export -out "$QA_TMP/id.p12" -inkey "$key" -in "$crt" \
    -passout "file:$QA_TMP/p12.pw" -name "$label" >/dev/null 2>&1 || return 1
  /usr/bin/security import "$QA_TMP/id.p12" -k "$kc" -P "$(cat "$QA_TMP/p12.pw")" \
    -x -T "${RUN_BIN:-$BIN}" -T /usr/bin/security >/dev/null 2>&1 || return 1
  printf '%s\n' "$label" >> "$QA_TMP/identities.txt"
}

randfile() { # randfile <path> — 16 random hex chars, file mode 0600, never printed
  ( umask 077; "$O" rand -hex 16 > "$1" )
}

# ---------------------------------------------------------------------------
# Result recording
# ---------------------------------------------------------------------------

qa_record() { # qa_record <ID> <PASS|FAIL|SKIP> <evidence>
  QA_RESULTS="$QA_RESULTS| $1 | $2 | $3 |
"
  printf '%-5s %s  %s\n' "$1" "$2" "$3"
}

qa_results_md() {
  {
    printf '| ID | RESULT | EVIDENCE |\n|---|---|---|\n'
    printf '%s' "$QA_RESULTS"
  }
}

# ---------------------------------------------------------------------------
# Teardown — removes every *-delete-me artifact this run created
# ---------------------------------------------------------------------------

qa_teardown() {
  qa_service_stop
  # Every identity this run imported (each was named *-delete-me), from the
  # throwaway and the System keychain. Nothing else is ever touched.
  if [ -f "$QA_TMP/identities.txt" ]; then
    while IFS= read -r cn; do
      [ -n "$cn" ] || continue
      /usr/bin/security delete-identity -c "$cn" "${QA_KC:-/nonexistent}" >/dev/null 2>&1
      /usr/bin/security delete-identity -c "$cn" "$SYSKC" >/dev/null 2>&1
    done < "$QA_TMP/identities.txt"
  fi
  [ -n "${QA_KC:-}" ] && /usr/bin/security delete-keychain "$QA_KC" >/dev/null 2>&1
  launchctl bootout "system/com.parallels.qatls" >/dev/null 2>&1
  rm -rf "$QA_TMP"
}
