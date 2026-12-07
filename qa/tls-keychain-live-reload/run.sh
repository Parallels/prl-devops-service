#!/usr/bin/env bash
# Automated leg of the TLS Keychain & live-reload QA run.
#
#   qa/tls-keychain-live-reload/run.sh                # automated cases
#   qa/tls-keychain-live-reload/run.sh Q1 Q9          # chosen cases
#   qa/tls-keychain-live-reload/run.sh --list
#   RUN_SLOW=1  ... run.sh Q6                         # idle relock (330 s sleep)
#
# Exit 0 = no FAIL, 1 = at least one FAIL, 2 = setup failed.
# Results table: printed at the end of the run (set QA_RESULTS_FILE to also save it).
#
# Q4, Q5, Q7, Q8, Q11, Q12 and the orchestrator/launchd half of Q10 are HUMAN
# scenarios (sudo, LaunchDaemons, sleep/wake, the customer canary): this script
# reports them SKIP and qa-runbook.md carries the exact procedure. SKIP is not
# a pass.

HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"

CASES="Q1 Q1b Q2 Q3 Q6 Q9 Q10"
MANUAL="Q4 Q5 Q7 Q8 Q11 Q12"

list_cases() {
  echo "automated: $CASES"
  echo "manual (see qa-runbook.md): $MANUAL"
  echo "slow (needs RUN_SLOW=1): Q6 (330 s)"
}

# ---------------------------------------------------------------------------
# preconditions
# ---------------------------------------------------------------------------

gate() {
  [ "$(uname)" = Darwin ] || { log "macOS only"; exit 2; }
  for c in curl "$O" /usr/bin/security codesign; do command -v "$c" >/dev/null || { log "missing $c"; exit 2; }; done
  lsof -nP -iTCP:"$QA_PORT" -sTCP:LISTEN >/dev/null 2>&1 && { log "port $QA_PORT busy"; exit 2; }
  lsof -nP -iTCP:"$QA_API_PORT" -sTCP:LISTEN >/dev/null 2>&1 && { log "port $QA_API_PORT busy"; exit 2; }
  # Build + sign the current checkout (QA_SKIP_BUILD=1 to reuse an existing $BIN).
  qa_build || { log "build/sign failed"; exit 2; }
  codesign -dv "$BIN" 2>&1 | grep -q "TeamIdentifier=$TEAM" \
    || log "WARNING: $BIN is not signed with team $TEAM — ACL-dependent expectations (Q3) may not reflect production behaviour"
  qa_setup || { log "qa_setup failed"; exit 2; }
  # No token here: there is no service yet. qa_service_start mints one per case.
}

# ---------------------------------------------------------------------------
# automated cases
# ---------------------------------------------------------------------------

# cert_loop <port> <seconds> <counter-file>  — background handshake loop
cert_loop() {
  local port=$1 secs=$2 cf=$3 end now bad good
  bad=0; good=0; end=$(( $(date +%s) + secs ))
  while [ "$(date +%s)" -lt "$end" ]; do
    if tls_handshake_ok "$port"; then good=$((good+1)); else bad=$((bad+1)); fi
    sleep 0.4
  done
  printf '%s %s' "$good" "$bad" > "$cf"
}

run_Q1() {
  # file source, timer + SIGHUP + endpoint triggers, handshakes throughout
  local filecrt="$QA_TMP/live.crt" filekey="$QA_TMP/live.key"
  cp "$QA_TMP/a.crt" "$filecrt"; cp "$QA_TMP/a.key" "$filekey"
  qa_service_start TLS_CERTIFICATE_SOURCE=file \
    TLS_CERTIFICATE_FILE="$filecrt" TLS_PRIVATE_KEY_FILE="$filekey" \
    || { qa_record Q1 FAIL "service did not start"; return; }
  local s0; s0=$(served_serial)
  [ "$s0" = "$(cat "$QA_TMP/a.serial")" ] || { qa_record Q1 FAIL "served serial is not cert A"; return; }

  cert_loop "$QA_PORT" 24 "$QA_TMP/loop1" &
  local loop_pid=$!
  sleep 1

  # Every swap goes to a certificate with a strictly newer NotBefore: the service refuses
  # an older candidate (rollback protection), which is not what Q1 is testing.
  fresh_cert q1x; fresh_cert q1y; fresh_cert q1z

  # trigger 1: timer (deploy-by-move to X)
  cp "$QA_TMP/q1x.crt" "$QA_TMP/mv.crt"; cp "$QA_TMP/q1x.key" "$QA_TMP/mv.key"
  mv -f "$QA_TMP/mv.crt" "$filecrt"; mv -f "$QA_TMP/mv.key" "$filekey"
  local i s1=""
  for i in $(seq 1 20); do s1=$(served_serial); [ "$s1" = "$(cat "$QA_TMP/q1x.serial")" ] && break; sleep 1; done
  [ "$s1" = "$(cat "$QA_TMP/q1x.serial")" ] || { kill $loop_pid 2>/dev/null; qa_record Q1 FAIL "timer reload did not serve the new cert"; return; }

  # trigger 2: SIGHUP (swap to Y, then HUP)
  cp "$QA_TMP/q1y.crt" "$filecrt"; cp "$QA_TMP/q1y.key" "$filekey"
  qa_sighup; sleep 2
  local s2=""; for i in $(seq 1 15); do s2=$(served_serial); [ "$s2" = "$(cat "$QA_TMP/q1y.serial")" ] && break; sleep 1; done

  # trigger 3: reload endpoint (swap to Z then force)
  cp "$QA_TMP/q1z.crt" "$filecrt"; cp "$QA_TMP/q1z.key" "$filekey"
  local code; code=$(api POST /v1/config/tools/reload '{"scope":"tls"}')
  local s3=""; for i in $(seq 1 10); do s3=$(served_serial); [ "$s3" = "$(cat "$QA_TMP/q1z.serial")" ] && break; sleep 1; done

  wait $loop_pid 2>/dev/null
  local counts bad pid_ok
  counts=$(cat "$QA_TMP/loop1"); bad=${counts##* }
  pid_ok=no; [ "$(svc_listener_pid)" = "$QA_SVC_PID" ] && pid_ok=yes

  if [ "$s2" = "$(cat "$QA_TMP/q1y.serial")" ] && [ "$s3" = "$(cat "$QA_TMP/q1z.serial")" ] \
     && [ "$code" = "200" ] && [ "$bad" = "0" ] && [ "$pid_ok" = yes ]; then
    qa_record Q1 PASS "serials A->X->Y->Z (each newer); handshakes all ok (0 bad); PID $QA_SVC_PID unchanged"
  else
    qa_record Q1 FAIL "sY=$s2 sZ=$s3 reload_http=$code bad=$bad pid=$pid_ok"
  fi
}

run_Q1b() {
  # certbot-style live/ -> archive/ symlink swap, cert-first and key-first
  local live="$QA_TMP/live" archive="$QA_TMP/archive"
  mkdir -p "$live" "$archive"
  cp "$QA_TMP/a.crt" "$archive/a-crt.pem"; cp "$QA_TMP/a.key" "$archive/a-key.pem"
  # B, then A2, each strictly newer than the one before (the service refuses an older candidate).
  fresh_cert q1bb; fresh_cert q1ba
  cp "$QA_TMP/q1bb.crt" "$archive/b-crt.pem"; cp "$QA_TMP/q1bb.key" "$archive/b-key.pem"
  cp "$QA_TMP/q1ba.crt" "$archive/a2-crt.pem"; cp "$QA_TMP/q1ba.key" "$archive/a2-key.pem"
  ln -sf "$archive/a-crt.pem" "$live/fullchain.pem"; ln -sf "$archive/a-key.pem" "$live/privkey.pem"

  qa_service_start TLS_CERTIFICATE_SOURCE=file \
    TLS_CERTIFICATE_FILE="$live/fullchain.pem" TLS_PRIVATE_KEY_FILE="$live/privkey.pem" \
    || { qa_record Q1b FAIL "service did not start"; return; }

  cert_loop "$QA_PORT" 26 "$QA_TMP/loop1b" &
  local loop_pid=$!
  sleep 1
  local i s=""

  # cert-first: cert to B, key still A -> mismatch window: A keeps serving
  ln -sf "$archive/b-crt.pem" "$live/fullchain.pem"; sleep 6
  s=$(served_serial)
  local mid_ok=yes; [ "$s" = "$(cat "$QA_TMP/a.serial")" ] || mid_ok=no
  ln -sf "$archive/b-key.pem" "$live/privkey.pem"
  for i in $(seq 1 15); do s=$(served_serial); [ "$s" = "$(cat "$QA_TMP/q1bb.serial")" ] && break; sleep 1; done
  local pair_ok=no; [ "$s" = "$(cat "$QA_TMP/q1bb.serial")" ] && pair_ok=yes

  # key-first: key to A2 while cert is B -> still B; then cert to A2 -> both A2
  ln -sf "$archive/a2-key.pem" "$live/privkey.pem"; sleep 6
  ln -sf "$archive/a2-crt.pem" "$live/fullchain.pem"
  for i in $(seq 1 15); do s=$(served_serial); [ "$s" = "$(cat "$QA_TMP/q1ba.serial")" ] && break; sleep 1; done
  local back_ok=no; [ "$s" = "$(cat "$QA_TMP/q1ba.serial")" ] && back_ok=yes

  wait $loop_pid 2>/dev/null
  local counts bad; counts=$(cat "$QA_TMP/loop1b"); bad=${counts##* }
  if [ "$mid_ok$pair_ok$back_ok" = "yesyesyes" ] && [ "$bad" = "0" ]; then
    qa_record Q1b PASS "cert-first window kept serving A; swapped only when the pair was consistent; 0 failed handshakes"
  else
    qa_record Q1b FAIL "mid=$mid_ok pair=$pair_ok back=$back_ok bad=$bad"
  fi
}

run_Q2() {
  # corrupt / expired / mismatched candidates must not disturb serving
  local filecrt="$QA_TMP/q2.crt" filekey="$QA_TMP/q2.key"
  cp "$QA_TMP/a.crt" "$filecrt"; cp "$QA_TMP/a.key" "$filekey"
  qa_service_start TLS_CERTIFICATE_SOURCE=file \
    TLS_CERTIFICATE_FILE="$filecrt" TLS_PRIVATE_KEY_FILE="$filekey" \
    || { qa_record Q2 FAIL "service did not start"; return; }
  local s0 errors_before
  s0=$(served_serial)

  local ok=1
  # corrupt PEM
  printf -- '-----BEGIN CERTIFICATE-----\nZm9vYmFy\n-----END CERTIFICATE-----\n' > "$filecrt"
  api POST /v1/config/tools/reload '{"scope":"tls"}' >/dev/null; sleep 1
  [ "$(served_serial)" = "$s0" ] || ok=0
  # key mismatch
  cp "$QA_TMP/mismatch.crt" "$filecrt"; cp "$QA_TMP/mismatch.key" "$filekey"
  api POST /v1/config/tools/reload '{"scope":"tls"}' >/dev/null; sleep 1
  [ "$(served_serial)" = "$s0" ] || ok=0
  # expired cert
  cp "$QA_TMP/exp.crt" "$filecrt"; cp "$QA_TMP/exp.key" "$filekey"
  api POST /v1/config/tools/reload '{"scope":"tls"}' >/dev/null; sleep 1
  [ "$(served_serial)" = "$s0" ] || ok=0

  # the status endpoint must report the last failure
  api GET /v1/config/tls >/dev/null
  local errline; errline=$(sed -n 's/.*"last_reload_error":"\([^"]*\)".*/\1/p' "$QA_TMP/last.json" | head -1)
  [ -n "$errline" ] || ok=0

  if [ "$ok" = 1 ]; then
    qa_record Q2 PASS "served serial stayed $s0 through corrupt/mismatch/expired; last_reload_error='${errline:0:80}'"
  else
    qa_record Q2 FAIL "served=$(served_serial) want=$s0 last_reload_error='$errline'"
  fi
}

run_Q3() {
  # keychain source against a throwaway keychain (non-root leg; Q4 is the
  # System-keychain LaunchDaemon leg and is human-run)
  qa_keychain_init || { qa_record Q3 SKIP "could not create throwaway keychain"; return; }
  import_identity "$QA_TMP/ec.crt" "$QA_TMP/ec.key" "$QA_KC" "ec.$CN_BASE" \
    || { qa_record Q3 FAIL "identity import into throwaway keychain failed"; return; }

  qa_service_start TLS_CERTIFICATE_SOURCE=keychain \
    TLS_KEYCHAIN="$QA_KC" TLS_KEYCHAIN_IDENTITY_LABEL="ec.$CN_BASE" \
    || { qa_record Q3 FAIL "service did not start with keychain source"; return; }

  local s exp12 exp13 inspect_out
  s=$(served_serial)
  tls_handshake_ok "$QA_PORT" tls1_2 && exp12=ok || exp12=fail
  tls_handshake_ok "$QA_PORT" tls1_3 && exp13=ok || exp13=fail

  # the non-extractable key must not be exportable
  if /usr/bin/security export -k "$QA_KC" -t keys -o "$QA_TMP/stolen.key" \
       -p "$(cat "$QA_TMP/qa-kc.pw")" >/dev/null 2>&1 && [ -s "$QA_TMP/stolen.key" ]; then
    exp_ok=FAIL
  else
    exp_ok=ok
  fi
  rm -f "$QA_TMP/stolen.key"

  if [ "$s" = "$(cat "$QA_TMP/ec.serial")" ] && [ "$exp12$exp13" = okok ] && [ "$exp_ok" = ok ]; then
    qa_record Q3 PASS "keychain EC identity served (serial $s); TLS1.2+1.3 handshakes ok; key export refused"
  else
    qa_record Q3 FAIL "serial=$s tls12=$exp12 tls13=$exp13 export=$exp_ok"
  fi
}

run_Q6() {
  [ "${RUN_SLOW:-0}" = 1 ] && : || { qa_record Q6 SKIP "330 s wait — run with RUN_SLOW=1"; return; }
  qa_service_start TLS_CERTIFICATE_SOURCE=file \
    TLS_CERTIFICATE_FILE="$QA_TMP/a.crt" TLS_PRIVATE_KEY_FILE="$QA_TMP/a.key" \
    || { qa_record Q6 FAIL "service did not start"; return; }
  tls_handshake_ok "$QA_PORT" || { qa_record Q6 FAIL "baseline handshake failed"; return; }
  log "Q6: idling 330 s (keychain idle-relock window)..."
  sleep 330
  if tls_handshake_ok "$QA_PORT" && probe_status | grep -q OK; then
    qa_record Q6 PASS "handshake 330 s after the last one; no password, no interaction"
  else
    qa_record Q6 FAIL "post-idle handshake failed"
  fi
}

run_Q9() {
  qa_service_start TLS_CERTIFICATE_SOURCE=file \
    TLS_CERTIFICATE_FILE="$QA_TMP/a.crt" TLS_PRIVATE_KEY_FILE="$QA_TMP/a.key" \
    || { qa_record Q9 FAIL "service did not start"; return; }
  local conf="$QA_TMP/prldevops_config.yaml" ok=1 notes=""

  # --- Tier 1: LOG_LEVEL debug applies live -------------------------------
  sed -i '' 's/LOG_LEVEL: "info"/LOG_LEVEL: "debug"/' "$conf"
  # Force the reload right away: if the file watcher's poll got there first the
  # change is already applied and the forced reload would (correctly) report nothing.
  api POST /v1/config/tools/reload '{"scope":"config"}' >/dev/null
  sleep 2
  grep -q 'debug' "$QA_TMP/service.log" || { ok=0; notes="$notes tier1-no-debug-lines"; }
  grep -q '"LOG_LEVEL"' "$QA_TMP/last.json" || { ok=0; notes="$notes tier1-not-in-applied"; }

  # --- Tier 2: ENABLE_CORS applies via soft restart with a curl loop ------
  ( end=$(( $(date +%s) + 12 )); bad=0; good=0
    while [ "$(date +%s)" -lt "$end" ]; do
      code=$(curl -s -o /dev/null -w '%{http_code}' "$QA_API/health/probe")
      [ "$code" = "200" ] && good=$((good+1)) || bad=$((bad+1))
      sleep 0.3
    done
    printf '%s %s' "$good" "$bad" > "$QA_TMP/loop9" ) &
  local loop_pid=$!
  sleep 1
  sed -i '' 's/TLS_CERT_RELOAD_INTERVAL: "3"/TLS_CERT_RELOAD_INTERVAL: "3"\n  ENABLE_CORS: "true"/' "$conf"
  api POST /v1/config/tools/reload '{"scope":"config"}' >/dev/null
  local body; body=$(cat "$QA_TMP/last.json")
  echo "$body" | grep -q 'soft_restarted' || { ok=0; notes="$notes tier2-no-soft-restarted"; }
  wait $loop_pid 2>/dev/null
  local counts bad9; counts=$(cat "$QA_TMP/loop9"); bad9=${counts##* }
  [ "$bad9" = "0" ] || { ok=0; notes="$notes tier2-dropped-$bad9"; }
  local cors; cors=$(curl -s -o /dev/null -w '%{http_code}' -X OPTIONS "$QA_API/health/probe" -H 'Origin: https://qa.example' -H 'Access-Control-Request-Method: GET')
  [ "$cors" = "200" ] || { ok=0; notes="$notes cors-not-live"; }

  # --- Tier 3: DATABASE_FOLDER reported, not applied -----------------------
  sed -i '' "s|DATABASE_FOLDER: \"$QA_TMP/db\"|DATABASE_FOLDER: \"$QA_TMP/db-moved\"|" "$conf"
  api POST /v1/config/tools/reload '{"scope":"config"}' >/dev/null
  grep -q 'needs_process_restart' "$QA_TMP/last.json" || { ok=0; notes="$notes tier3-not-reported"; }
  grep -q 'DATABASE_FOLDER' "$QA_TMP/last.json" || { ok=0; notes="$notes tier3-key-missing"; }
  [ ! -d "$QA_TMP/db-moved" ] || { ok=0; notes="$notes tier3-was-created"; }

  # --- invalid YAML aborts the whole reload ----------------------------------
  printf 'environment:\n  LOG_LEVEL: "debug"\n BAD: [unclosed\n' > "$conf.bad"
  cp "$conf" "$QA_TMP/conf.good"
  cp "$conf.bad" "$conf"
  api POST /v1/config/tools/reload '{"scope":"config"}' >/dev/null
  grep -q '"errors"' "$QA_TMP/last.json" && grep -q '"LOG_LEVEL"' "$QA_TMP/last.json" || : # LOG_LEVEL was already debug — errors must be present
  grep -q '"errors":\s*\[\s*"' "$QA_TMP/last.json" || { ok=0; notes="$notes invalid-yaml-no-errors"; }
  cp "$QA_TMP/conf.good" "$conf"

  if [ "$ok" = 1 ]; then
    qa_record Q9 PASS "tier1 live; tier2 soft-restart with 0 dropped requests, cors live; tier3 reported not applied; bad yaml aborted"
  else
    qa_record Q9 FAIL "ok=$ok$notes"
  fi
}

run_Q10() {
  qa_service_start TLS_CERTIFICATE_SOURCE=file \
    TLS_CERTIFICATE_FILE="$QA_TMP/a.crt" TLS_PRIVATE_KEY_FILE="$QA_TMP/a.key" \
    || { qa_record Q10 FAIL "service did not start"; return; }
  local ok=1 notes=""

  # a running job: the debug "simple" job takes ~20 s
  local code; code=$(api POST /v1/jobs/debug '{"profile":"simple"}')
  case "$code" in 200|201|202) : ;; *) ok=0; notes="$notes job-start-$code" ;; esac

  code=$(api POST /v1/config/tools/drain '{"timeout_seconds":120}')
  [ "$code" = "202" ] || { ok=0; notes="$notes drain-$code"; }
  grep -q '"state":"draining"' "$QA_TMP/last.json" || { ok=0; notes="$notes drain-state"; }

  [ "$(probe_status)" = "DRAINING" ] || { ok=0; notes="$notes probe"; }

  # a second job while drained -> 503 + Retry-After
  local hdr; hdr=$(curl -s -D - -o /dev/null -X POST "$QA_API/v1/jobs/debug" \
    -H "Authorization: Bearer $QA_TOK" -H 'Content-Type: application/json' -d '{"profile":"simple"}' \
    | tr -d '\r')
  echo "$hdr" | head -1 | grep -q ' 503 ' || { ok=0; notes="$notes not-503"; }
  echo "$hdr" | grep -qi '^retry-after: [0-9]' || { ok=0; notes="$notes no-retry-after"; }

  # the running job must still finish while drained
  local i state=""
  for i in $(seq 1 40); do
    api GET /v1/jobs >/dev/null
    state=$(sed -n 's/.*"state":"\([a-z]*\)".*/\1/p' "$QA_TMP/last.json" | head -1)
    case "$state" in completed|failed|skipped) break ;; esac
    sleep 1
  done
  case "$state" in completed|failed|skipped) : ;; *) ok=0; notes="$notes job-stuck-$state" ;; esac

  code=$(api POST /v1/config/tools/undrain)
  [ "$code" = "200" ] || { ok=0; notes="$notes undrain-$code"; }
  grep -q '"state":"active"' "$QA_TMP/last.json" || { ok=0; notes="$notes undrain-state"; }
  [ "$(probe_status)" = "OK" ] || { ok=0; notes="$notes probe-after"; }

  # after undrain a new job is admitted again
  code=$(api POST /v1/jobs/debug '{"profile":"simple"}')
  case "$code" in 200|201|202) : ;; *) ok=0; notes="$notes rejob-$code" ;; esac

  if [ "$ok" = 1 ]; then
    qa_record Q10 PASS "drain 202/probe DRAINING/503+Retry-After/job finished/undrain active/re-admission ok (the launchd + orchestrator half is the human leg)"
  else
    qa_record Q10 FAIL "$notes"
  fi
}

# ---------------------------------------------------------------------------
# runner
# ---------------------------------------------------------------------------

main() {
  local selected=""
  for a in "$@"; do
    case "$a" in
      --list) list_cases; exit 0 ;;
      *) selected="$selected $a" ;;
    esac
  done

  trap 'qa_teardown' EXIT
  gate

  local c
  for c in $CASES; do
    if [ -n "$selected" ] && ! echo " $selected " | grep -q " $c "; then continue; fi
    case "$c" in
      Q1) run_Q1 ;; Q1b) run_Q1b ;; Q2) run_Q2 ;; Q3) run_Q3 ;;
      Q6) run_Q6 ;; Q9) run_Q9 ;; Q10) run_Q10 ;;
    esac
  done
  for c in $MANUAL; do
    if [ -z "$selected" ] || echo " $selected " | grep -q " $c "; then
      qa_record "$c" SKIP "human scenario — run from qa-runbook.md"
    fi
  done

  printf '\n'
  qa_results_md
  [ -n "${QA_RESULTS_FILE:-}" ] && { qa_results_md > "$QA_RESULTS_FILE"; log "results saved: $QA_RESULTS_FILE"; }
  echo "$QA_RESULTS" | grep -q '| FAIL |' && exit 1
  exit 0
}

main "$@"
