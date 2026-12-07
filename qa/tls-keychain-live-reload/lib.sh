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

# fresh_cert <name> — gen_cert after a >1 s pause so its NotBefore is strictly newer than every
# certificate made before it. The service refuses a candidate whose NotBefore is OLDER than the one
# being served (rollback protection), so a swap sequence must always move to a newer certificate.
fresh_cert() { sleep 1.2; gen_cert "$1" "${2:-rsa}" 2 0; }

# gen_cert_dated <name> <start YYYYmmddHHMMSSZ> <end> [cn] — RSA self-signed cert with explicit
# validity (expired, not-yet-valid, back-dated). LibreSSL's `req` cannot set dates, so the CSR is
# signed with `openssl ca -selfsign`. Writes $QA_TMP/<name>.crt/.key/.pem/.serial; cn defaults to
# <name>.$CN_BASE (pass the same cn twice to make same-CN renewals).
gen_cert_dated() {
  local name=$1 start=$2 end=$3 cn=${4:-$1.$CN_BASE}
  local ca="$QA_TMP/ca-$name" key="$QA_TMP/$name.key" crt="$QA_TMP/$name.crt"
  mkdir -p "$ca"; : > "$ca/index.txt"
  printf '00%s\n' "$("$O" rand -hex 7)" > "$ca/serial"      # distinct serial per cert (served_serial compares them)
  cat > "$ca/ca.cnf" <<CNF
[ca]
default_ca=x
[x]
database=$ca/index.txt
serial=$ca/serial
new_certs_dir=$ca
default_md=sha256
policy=p
unique_subject=no
[p]
commonName=supplied
[req]
distinguished_name=dn
[dn]
CNF
  "$O" genrsa -out "$key" 2048 2>/dev/null
  "$O" req -new -key "$key" -subj "/CN=$cn" -config "$ca/ca.cnf" -out "$ca/c.csr" 2>/dev/null
  "$O" ca -batch -config "$ca/ca.cnf" -selfsign -keyfile "$key" -in "$ca/c.csr" \
    -startdate "$start" -enddate "$end" -notext -out "$crt" >/dev/null 2>&1
  [ -s "$crt" ] || { log "gen_cert_dated $name: openssl ca failed"; return 1; }
  cat "$crt" "$key" > "$QA_TMP/$name.pem"
  serial_of "$crt" > "$QA_TMP/$name.serial"
  log "gen_cert_dated $name cn=$cn $start..$end serial=$(cat "$QA_TMP/$name.serial")"
}

# serial_of <cert.pem> -> hex serial
serial_of() { "$O" x509 -in "$1" -noout -serial 2>/dev/null | cut -d= -f2; }

# b64 file content (base64 env source values)
b64of() { base64 < "$1" | tr -d '\n'; }

# ---------------------------------------------------------------------------
# Build and sign the binary under test
# ---------------------------------------------------------------------------

# qa_build — compiles the CURRENT checkout into $BIN (cgo on: Keychain support)
# and signs it. Always rebuilds, so a stale binary from an earlier branch can
# never be what gets tested. QA_SKIP_BUILD=1 reuses an existing $BIN as-is
# (e.g. a release build someone else signed).
#
# Signing identity: QA_SIGN_IDENTITY (name or hash) if set, else the first
# "Developer ID Application" identity of team $TEAM in the keychain search
# list, else ad-hoc (the run still works but ACL cases like Q3 do not reflect
# production, and the gate says so).
qa_build() {
  if [ "${QA_SKIP_BUILD:-0}" = 1 ]; then
    [ -x "$BIN" ] || { log "QA_SKIP_BUILD=1 but $BIN does not exist"; return 1; }
    log "qa_build: skipped, using existing $BIN"
    return 0
  fi
  command -v go >/dev/null || { log "qa_build: go is not on PATH"; return 1; }
  log "qa_build: building $(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null) -> $BIN"
  local ver="qa-$(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null || echo dev)${QA_VER_SUFFIX:-}"
  ( cd "$REPO_ROOT/src" && CGO_ENABLED=1 go build \
      -ldflags="-X 'github.com/Parallels/prl-devops-service/version.buildVersion=$ver'" \
      -o "$BIN" . ) >"$QA_TMP/build.log" 2>&1 \
    || { log "qa_build: go build failed:"; tail -30 "$QA_TMP/build.log" >&2; return 1; }

  local ident=${QA_SIGN_IDENTITY:-}
  if [ -z "$ident" ]; then
    ident=$(/usr/bin/security find-identity -v -p codesigning 2>/dev/null \
      | grep "Developer ID Application" | grep "($TEAM)" | head -1 \
      | sed -E 's/^ *[0-9]+\) ([0-9A-F]{40}) .*/\1/')
  fi
  if [ -n "$ident" ]; then
    codesign --force --sign "$ident" --options runtime --timestamp "$BIN" >>"$QA_TMP/build.log" 2>&1 \
      || { log "qa_build: codesign failed:"; tail -10 "$QA_TMP/build.log" >&2; return 1; }
  else
    log "qa_build: no Developer ID identity for team $TEAM found; signing ad-hoc (set QA_SIGN_IDENTITY to override)"
    codesign --force --sign - "$BIN" >>"$QA_TMP/build.log" 2>&1 \
      || { log "qa_build: ad-hoc codesign failed:"; tail -10 "$QA_TMP/build.log" >&2; return 1; }
  fi
  codesign --verify --strict "$BIN" >>"$QA_TMP/build.log" 2>&1 \
    || { log "qa_build: signature verification failed"; return 1; }
}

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
  gen_cert_dated exp 20200101000000Z 20200102000000Z "expired.$CN_BASE" || { log "qa_setup: could not create an expired certificate"; return 1; }
  local crt="$QA_TMP/exp.crt" key="$QA_TMP/exp.key"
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
  QA_TOK=$(curl -fsS --max-time 10 -X POST "$QA_API/v1/auth/token" -H 'Content-Type: application/json' \
    -d "{\"username\":\"root\",\"password\":\"$pw\"}" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
  [ -n "$QA_TOK" ]
}

# api <METHOD> <path-with-leading-slash> [json-body] -> code to stdout, body to $QA_TMP/last.json
api() {
  local m=$1 p=$2 b=${3:-}
  if [ -n "$b" ]; then
    curl -sS --max-time 30 -o "$QA_TMP/last.json" -w '%{http_code}' -X "$m" "$QA_API$p" \
      -H "Authorization: Bearer $QA_TOK" -H 'Content-Type: application/json' -d "$b"
  else
    curl -sS --max-time 30 -o "$QA_TMP/last.json" -w '%{http_code}' -X "$m" "$QA_API$p" \
      -H "Authorization: Bearer $QA_TOK"
  fi
}

# probe_status -> the /health/probe status string (OK | DRAINING)
probe_status() { # a pipeline would report sed's status, not curl's: capture first
  local out; out=$(curl -fsS --max-time 5 "$QA_API/health/probe" 2>/dev/null) || return 1
  printf '%s' "$out" | sed -n 's/.*"status":"\([^"]*\)".*/\1/p'
}

# served_serial <port> -> serial of the cert served on the TLS port
served_serial() {
  echo | "$O" s_client -connect "127.0.0.1:${1:-$QA_PORT}" 2>/dev/null \
    | "$O" x509 -noout -serial 2>/dev/null | cut -d= -f2
}

# tls_handshake_ok <port> [tls1_2|tls1_3] -> 0 only when the handshake COMPLETED (a cipher was
# negotiated). The server sends its certificate BEFORE it signs the key exchange, so seeing a
# certificate proves nothing: a blocked/untrusted keychain key still shows the cert and then dies
# ("New, (NONE), Cipher is (NONE)"). Completion is the only evidence the key actually signed.
tls_handshake_ok() {
  local port=${1:-$QA_PORT} ver=${2:-tls1_2}
  local flag; [ "$ver" = tls1_3 ] && flag=-tls1_3 || flag=-tls1_2
  local out
  out=$(echo | perl -e 'alarm 20; exec @ARGV' "$O" s_client -connect "127.0.0.1:$port" "$flag" </dev/null 2>&1)
  printf '%s' "$out" | grep -q 'Cipher is' && ! printf '%s' "$out" | grep -q 'Cipher is (NONE)'
}

# ---------------------------------------------------------------------------
# The qa service under test
# ---------------------------------------------------------------------------

# qa_service_start [extra env assignments...]  (QA_TLS_SRC: env|file|keychain)
# Runs a COPY of the binary inside $QA_TMP so the prldevops_config.yaml it loads
# lives next to the executable (that is where the loader and the file reloader
# look), and so Keychain ACLs can name an exact, stable path.
qa_service_start() {
  # A previous case may have left its service up (early return on failure): stop it
  # and start from an empty database so cases cannot leak state into each other.
  qa_service_stop
  rm -rf "$QA_TMP/db"
  RUN_BIN="$QA_TMP/prldevops"
  [ "${QA_NO_COPY:-0}" = 1 ] || cp -f "$BIN" "$RUN_BIN" || return 1   # QA_NO_COPY=1: run RUN_BIN as it is (Q8 swaps it first)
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
  # The port must be free: a leftover process (an earlier run, an orphan) would answer
  # the probe with ITS database and we would test the wrong service.
  local busy p; busy=$(listener_pids "$QA_API_PORT" "$QA_PORT")
  for p in "$QA_API_PORT" "$QA_PORT"; do port_in_use "$p" && busy="${busy:-other-user} (port $p)"; done
  if [ -n "$busy" ]; then
    log "qa_service_start: ports $QA_API_PORT/$QA_PORT are already in use: ${busy}"
    log "  Something else answers there (possibly root-owned, e.g. the com.parallels.qatls LaunchDaemon from Q4/Q11:"
    log "  run manual.sh --cleanup, or: sudo launchctl bootout system/com.parallels.qatls). Not starting: its"
    log "  database and root password are not ours, and failed logins against it are rate-limited."
    return 1
  fi
  # exec so the pid we save IS the service (not a wrapper subshell): kill/SIGHUP must reach it.
  ( cd "$QA_TMP" && exec env ROOT_PASSWORD="$(cat "$QA_TMP/rootpw")" "$@" "$RUN_BIN" >"$QA_TMP/service.log" 2>&1 ) &
  QA_SVC_PID=$!
  local i
  for i in $(seq 1 120); do
    kill -0 "$QA_SVC_PID" 2>/dev/null || break      # crashed: stop waiting
    if grep -q 'Failed to bind the HTTP server' "$QA_TMP/service.log" 2>/dev/null; then
      log "qa_service_start: the service could not bind its port (taken by another process); last log lines:"
      tail -8 "$QA_TMP/service.log" >&2
      return 1
    fi
    if probe_status >/dev/null 2>&1; then
      # The API token belongs to THIS service instance (fresh database, fresh
      # root password handling), so it is minted here, never before the service runs.
      local t
      for t in 1 2 3 4 5; do qa_token 2>/dev/null && return 0; sleep 1; done
      log "qa_service_start: service is up but no API token could be minted; last log lines:"
      tail -20 "$QA_TMP/service.log" >&2
      return 1
    fi
    sleep 0.5
  done
  log "qa_service_start: service did not come up; last log lines:"
  tail -20 "$QA_TMP/service.log" >&2
  return 1
}

# port_in_use <port> -> 0 when something accepts connections there, whoever owns it
# (lsof run as a normal user cannot see root-owned listeners such as the Q4 LaunchDaemon).
port_in_use() { ( exec 3<>"/dev/tcp/127.0.0.1/$1" ) 2>/dev/null; }

# listener_pids <port>... -> pids listening on any of the ports
listener_pids() {
  local p; for p in "$@"; do lsof -nP -tiTCP:"$p" -sTCP:LISTEN 2>/dev/null; done | sort -u | tr '\n' ' '
}

# svc_listener_pid -> pid that owns the API port right now (the true service pid)
svc_listener_pid() { lsof -nP -tiTCP:"$QA_API_PORT" -sTCP:LISTEN 2>/dev/null | head -1; }

qa_service_stop() {
  if [ -n "$QA_SVC_PID" ]; then
    kill "$QA_SVC_PID" 2>/dev/null
    local i; for i in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$QA_SVC_PID" 2>/dev/null || break; sleep 0.3; done
    kill -9 "$QA_SVC_PID" 2>/dev/null
    wait "$QA_SVC_PID" 2>/dev/null
  fi
  QA_SVC_PID=""
  # Whatever still owns our ports is ours (the ports are checked free before every start).
  local left; left=$(listener_pids "$QA_API_PORT" "$QA_PORT")
  [ -n "$left" ] && { kill -9 $left 2>/dev/null; sleep 0.5; }
}

# qa_sighup -> SIGHUP the service (config reload trigger)
qa_sighup() { kill -HUP "$QA_SVC_PID" 2>/dev/null; }

# ---------------------------------------------------------------------------
# Keychain helpers (throwaway keychain unless a case names SYSKC explicitly)
# ---------------------------------------------------------------------------

# qa_keychain_init -> creates $QA_TMP/qa.keychain-db unlocked for the run
qa_keychain_init() {
  QA_KC="$QA_TMP/qa-$RANDOM.keychain-db"
  # QA_KC_EMPTY_PW=1 mimics the System keychain (empty password), which is what `prldevops tls trust`
  # needs for its partition-list route; the default is a random throwaway password.
  if [ "${QA_KC_EMPTY_PW:-0}" = 1 ]; then ( umask 077; : > "$QA_TMP/qa-kc.pw" ); else randfile "$QA_TMP/qa-kc.pw"; fi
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
  [ "$2" = FAIL ] && qa_dump_log
}

# qa_dump_log — last service log lines, printed inline on a FAIL (the temp dir is
# deleted at exit, so this is the only chance to see them).
qa_dump_log() {
  [ -s "$QA_TMP/service.log" ] || return 0
  printf '      ---- service.log (last 15 lines) ----\n' >&2
  tail -15 "$QA_TMP/service.log" | cut -c1-220 | sed 's/^/      | /' >&2
  printf '      -------------------------------------\n' >&2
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
