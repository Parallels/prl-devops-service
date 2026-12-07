#!/usr/bin/env bash
# Guided leg of the TLS Keychain & live-reload QA run: the scenarios run.sh cannot do alone
# (Q4, Q5, Q7, Q8, Q10 human leg, Q11, Q12). It does every step it safely can, PAUSES where a
# person has to look, act or decide, tells you the possible outcomes, and records your verdict.
#
#   qa/tls-keychain-live-reload/manual.sh              # all guided scenarios, in order
#   qa/tls-keychain-live-reload/manual.sh Q4 Q7        # chosen scenarios
#   qa/tls-keychain-live-reload/manual.sh Q11r         # Q11 second half, AFTER the reboot
#   qa/tls-keychain-live-reload/manual.sh --cleanup    # remove the daemon + System-keychain test identities
#   qa/tls-keychain-live-reload/manual.sh --list
#
# Privileged steps (System keychain import, LaunchDaemon install) use sudo. Nothing privileged runs
# before the scenario lists exactly what it will do and you answer y; every sudo command is echoed
# as it runs. Test identities are all named *-delete-me and are removed at the end (Q4/Q11 can keep
# the daemon for the reboot test, then `--cleanup`).
#
# Never type or paste passwords, tokens or key material into a verdict/evidence line.
# Exit 0 = no FAIL recorded, 1 = at least one FAIL.

HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"

MANUAL_CASES="Q4 Q5 Q7 Q8 Q10 Q11 Q12"
FIX_DIR=/usr/local/qa-tls                       # daemon binary, db and log (root-owned)
FIX_LABEL=com.parallels.qatls
FIX_PLIST=/Library/LaunchDaemons/$FIX_LABEL.plist
FIX_CN="q4.$CN_BASE"                             # identity shared by Q4 and Q11
SUDO_OK=0
KEEP_FIXTURE=0

# ---------------------------------------------------------------------------
# interaction helpers (all input from the terminal, never from a pipe)
# ---------------------------------------------------------------------------

say()  { printf '%s\n' "$*" >&2; }
rule() { printf '\n==================== %s ====================\n' "$*" >&2; }

# ask <prompt> -> ANS
ask() { printf '%s ' "$1" >&2; IFS= read -r ANS </dev/tty || ANS=q; }

# yn <prompt> [default y|n] -> 0 for yes
yn() {
  local d=${2:-n}
  ask "$1 [$( [ "$d" = y ] && echo Y/n || echo y/N )]"
  case "${ANS:-$d}" in y|Y|yes) return 0 ;; *) return 1 ;; esac
}

# pause <what you are about to do> — Enter continues, s skips the scenario, q quits.
pause() {
  say ""; say "  ▶ $*"
  ask "    [Enter] continue · [s] skip this scenario · [q] quit:"
  case "$ANS" in s|S) return 1 ;; q|Q) say "quitting (cleaning up)"; exit 130 ;; esac
  return 0
}

# verdict <ID> <auto PASS|FAIL> <automatic evidence> <outcome hints...>
# Shows what the script measured and the outcomes a person can choose from; Enter accepts the
# automatic result. Records through qa_record.
verdict() {
  local id=$1 auto=$2 ev=$3; shift 3
  say ""; say "  Automatic check: $auto — $ev"
  local h; for h in "$@"; do say "    • $h"; done
  ask "  Your verdict [p]ass [f]ail [s]kip (Enter = $auto):"
  local r
  case "$ANS" in p|P) r=PASS ;; f|F) r=FAIL ;; s|S) r=SKIP ;; *) r=$auto ;; esac
  ask "  One-line note for the report (no secrets/tokens; Enter = keep the automatic text):"
  [ -n "$ANS" ] && ev="$ev | $ANS"
  qa_record "$id" "$r" "$ev"
}

# ---------------------------------------------------------------------------
# privileged steps
# ---------------------------------------------------------------------------

# announce_sudo <what will happen...> — one explicit confirmation per scenario (org rule: say what
# will happen and wait for a yes). Returns 1 when declined.
announce_sudo() {
  say ""; say "  This scenario needs sudo to:"
  local a; for a in "$@"; do say "    - $a"; done
  if yn "  Proceed?" n; then SUDO_OK=1; sudo -v || { SUDO_OK=0; return 1; }; return 0; fi
  SUDO_OK=0; return 1
}

# S <cmd...> — run under sudo, echoing the command (S_DESC replaces the echoed text, used to keep
# even a throwaway password off the screen).
S() {
  [ "$SUDO_OK" = 1 ] || { say "  (privileged step not authorised)"; return 1; }
  say "  \$ sudo ${S_DESC:-$*}"
  sudo "$@"
}

delete_system_identity() { # <cn>
  S security delete-identity -c "$1" "$SYSKC" >/dev/null 2>&1
  S security delete-certificate -c "$1" "$SYSKC" >/dev/null 2>&1
  /usr/bin/security find-certificate -c "$1" "$SYSKC" >/dev/null 2>&1 \
    && say "  !! $1 is STILL in the System keychain: sudo security delete-identity -c $1 $SYSKC"
}

# ---------------------------------------------------------------------------
# the LaunchDaemon fixture (Q4 and Q11)
# ---------------------------------------------------------------------------

# probe_timed — one TLS 1.3 handshake against the service; sets PROBE_RES (ALLOWED|BLOCKED), PROBE_SECS
probe_timed() {
  local t0=$SECONDS
  if tls_handshake_ok "$QA_PORT" tls1_3; then PROBE_RES=ALLOWED; else PROBE_RES=BLOCKED; fi
  PROBE_SECS=$((SECONDS - t0))
  say "  probe: $PROBE_RES (${PROBE_SECS}s)"
}

wait_api() { local i; for i in $(seq 1 20); do probe_status >/dev/null 2>&1 && return 0; sleep 0.5; done; return 1; }

write_plist() { # <binary> -> $QA_TMP/qatls.plist
  cat > "$QA_TMP/qatls.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>$FIX_LABEL</string>
<key>ProgramArguments</key><array><string>$1</string></array>
<key>WorkingDirectory</key><string>$FIX_DIR</string>
<key>EnvironmentVariables</key><dict>
  <key>API_PORT</key><string>$QA_API_PORT</string>
  <key>TLS_ENABLED</key><string>true</string>
  <key>TLS_PORT</key><string>$QA_PORT</string>
  <key>TLS_CERT_RELOAD_INTERVAL</key><string>3</string>
  <key>TLS_CERTIFICATE_SOURCE</key><string>keychain</string>
  <key>TLS_KEYCHAIN</key><string>$SYSKC</string>
  <key>TLS_KEYCHAIN_IDENTITY_LABEL</key><string>$FIX_CN</string>
  <key>DATABASE_FOLDER</key><string>$FIX_DIR/db</string>
</dict>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
<key>StandardOutPath</key><string>$FIX_DIR/service.log</string>
<key>StandardErrorPath</key><string>$FIX_DIR/service.log</string>
</dict></plist>
EOF
}

# daemon_run <binary> — (re)start the LaunchDaemon with that binary
daemon_run() {
  S launchctl bootout system "$FIX_PLIST" >/dev/null 2>&1
  S mkdir -p "$FIX_DIR" && S cp -f "$1" "$FIX_DIR/prldevops" || return 1
  write_plist "$FIX_DIR/prldevops"
  S cp -f "$QA_TMP/qatls.plist" "$FIX_PLIST" && S chown root:wheel "$FIX_PLIST" && S chmod 644 "$FIX_PLIST" || return 1
  S launchctl bootstrap system "$FIX_PLIST" || return 1
  wait_api || say "  (API did not answer within 10 s; the TLS probe below tells the story)"
  sleep 2
}

# fixture_up — import the test identity into the System keychain (non-extractable, ACL = the
# daemon binary) and start the daemon with the SIGNED binary.
fixture_up() {
  S mkdir -p "$FIX_DIR" && S cp -f "$BIN" "$FIX_DIR/prldevops" || return 1
  gen_cert q4 ec 2 0
  randfile "$QA_TMP/p12.pw"
  "$O" pkcs12 -export -out "$QA_TMP/fx.p12" -inkey "$QA_TMP/q4.key" -in "$QA_TMP/q4.crt" \
    -passout "file:$QA_TMP/p12.pw" -name "$FIX_CN" >/dev/null 2>&1 || { say "p12 export failed"; return 1; }
  S_DESC="security import fx.p12 -k $SYSKC -P <throwaway> -x -T $FIX_DIR/prldevops -T /usr/bin/security" \
    S security import "$QA_TMP/fx.p12" -k "$SYSKC" -P "$(cat "$QA_TMP/p12.pw")" -x \
      -T "$FIX_DIR/prldevops" -T /usr/bin/security >/dev/null || { say "import into the System keychain failed"; return 1; }
  if codesign -dv "$BIN" 2>&1 | grep -q "TeamIdentifier=$TEAM"; then
    S security set-key-partition-list -S "teamid:$TEAM" -s -k "" "$SYSKC" >/dev/null 2>&1 \
      && say "  partition list set (empty keychain password)" \
      || say "  partition list NOT set (needs the System keychain password; the -T ACL still applies)"
  else
    say "  binary is not signed with team $TEAM: skipping the team-ID partition list"
  fi
  daemon_run "$BIN"
}

fixture_down() {
  SUDO_OK=1
  S launchctl bootout system "$FIX_PLIST" >/dev/null 2>&1
  S rm -f "$FIX_PLIST"
  S rm -rf "$FIX_DIR"
  delete_system_identity "$FIX_CN"
  say "  daemon and $FIX_CN removed"
}

# ensure_ports_free — the qa service needs $QA_API_PORT/$QA_PORT. A leftover root LaunchDaemon (Q4/Q11)
# holds them and is invisible to lsof as a normal user, so ask it to stop (it stays INSTALLED; Q11 restarts it).
ensure_ports_free() {
  port_in_use "$QA_API_PORT" || port_in_use "$QA_PORT" || return 0
  say "  Ports $QA_API_PORT/$QA_PORT are in use."
  if [ -f "$FIX_PLIST" ]; then
    say "  The Q4/Q11 LaunchDaemon ($FIX_LABEL) is holding them. It stays installed; it is only stopped."
    if yn "  Stop it now (sudo launchctl bootout)?" y; then
      sudo -v && SUDO_OK=1 && S launchctl bootout system "$FIX_PLIST" >/dev/null 2>&1
      sleep 2
    fi
  fi
  if port_in_use "$QA_API_PORT" || port_in_use "$QA_PORT"; then
    say "  Still in use by something else — free the port (or set QA_API_PORT/QA_PORT) and retry."
    return 1
  fi
}

# ---------------------------------------------------------------------------
# scenarios
# ---------------------------------------------------------------------------

run_Q4() {
  rule "Q4 — root LaunchDaemon against the real System keychain"
  say "  Proves the production shape: daemon, System keychain, no unlock. The SIGNED binary must sign"
  say "  with no dialog; an AD-HOC copy must be refused within ~0 s (-25308), never hang or prompt."
  announce_sudo "copy prldevops to $FIX_DIR and install LaunchDaemon $FIX_LABEL" \
                "import the throwaway identity $FIX_CN into $SYSKC (non-extractable)" \
                "start/stop the daemon, then remove the identity unless you keep it for Q11" || { qa_record Q4 SKIP "sudo declined"; return; }
  pause "install the identity + start the daemon with the signed binary" || { qa_record Q4 SKIP "skipped"; return; }
  fixture_up || { qa_record Q4 FAIL "fixture setup failed"; return; }
  probe_timed; local sres=$PROBE_RES ssecs=$PROBE_SECS

  pause "swap in an AD-HOC signed copy (no team ID) and probe again" || { qa_record Q4 SKIP "skipped after signed probe"; fixture_down; return; }
  cp -f "$BIN" "$QA_TMP/adhoc" && codesign --force --sign - "$QA_TMP/adhoc" >/dev/null 2>&1
  daemon_run "$QA_TMP/adhoc"
  probe_timed; local ares=$PROBE_RES asecs=$PROBE_SECS
  S grep -E '25308|DADenied|not trusted' "$FIX_DIR/service.log" 2>/dev/null | tail -2 | cut -c1-200 | sed 's/^/    log: /' >&2

  local auto=FAIL; [ "$sres" = ALLOWED ] && [ "$ares" = BLOCKED ] && auto=PASS
  yn "  Did a keychain/password DIALOG appear on screen at any point?" n && auto=FAIL
  verdict Q4 "$auto" "signed=$sres(${ssecs}s) adhoc=$ares(${asecs}s)" \
    "PASS: signed ALLOWED ≈0 s with no dialog, ad-hoc BLOCKED within seconds with -25308" \
    "FAIL: signed BLOCKED (ACL/partition list wrong), ad-hoc ALLOWED, any hang > 20 s, or any dialog"

  if yn "  Keep the daemon + identity installed for Q11 (sleep/reboot)?" n; then
    daemon_run "$BIN"; KEEP_FIXTURE=1; say "  kept; remove later with: manual.sh --cleanup"
  else
    fixture_down
  fi
}

run_Q5() {
  rule "Q5 — binary not trusted for the key"
  say "  Proves the documented error text and the no-hang guarantee."
  announce_sudo "import throwaway identity q5.$CN_BASE into $SYSKC with NO trusted app for prldevops" \
                "delete that identity afterwards" || { qa_record Q5 SKIP "sudo declined"; return; }
  pause "import the identity (ACL = /usr/bin/security only) and start the service against the System keychain" || { qa_record Q5 SKIP skipped; return; }
  ensure_ports_free || { qa_record Q5 SKIP "ports busy"; return; }
  local cn="q5.$CN_BASE"
  gen_cert q5 ec 2 0
  randfile "$QA_TMP/p12.pw"
  "$O" pkcs12 -export -out "$QA_TMP/q5.p12" -inkey "$QA_TMP/q5.key" -in "$QA_TMP/q5.crt" \
    -passout "file:$QA_TMP/p12.pw" -name "$cn" >/dev/null 2>&1
  S_DESC="security import q5.p12 -k $SYSKC -P <throwaway> -x -T /usr/bin/security" \
    S security import "$QA_TMP/q5.p12" -k "$SYSKC" -P "$(cat "$QA_TMP/p12.pw")" -x -T /usr/bin/security >/dev/null \
    || { qa_record Q5 FAIL "import failed"; return; }
  echo "$cn" >> "$QA_TMP/sys-identities.txt"

  qa_service_start TLS_CERTIFICATE_SOURCE=keychain TLS_KEYCHAIN="$SYSKC" TLS_KEYCHAIN_IDENTITY_LABEL="$cn" \
    || { qa_record Q5 FAIL "service did not start"; delete_system_identity "$cn"; return; }
  local t0=$SECONDS; tls_handshake_ok "$QA_PORT" && PROBE_RES=ALLOWED || PROBE_RES=BLOCKED
  local secs=$((SECONDS - t0))
  say "  handshake: $PROBE_RES in ${secs}s"
  api GET /v1/config/tls >/dev/null
  say "  GET /v1/config/tls:"; head -c 600 "$QA_TMP/last.json" | sed 's/^/    /' >&2; say ""
  say "  the handshake error the service logged (full line):"
  grep -E 'failed to sign|keychain signing' "$QA_TMP/service.log" | tail -1 | fold -s -w 110 | sed 's/^/    | /' >&2

  # "names the fix" = the signing error itself says how to fix it (not just any log line)
  local names_fix=no
  grep -E 'failed to sign|keychain signing' "$QA_TMP/service.log" | tail -1 \
    | grep -qE "prldevops tls trust|-T trusted app|partition list" && names_fix=yes
  local auto=FAIL; [ "$PROBE_RES" = BLOCKED ] && [ "$secs" -le 25 ] && [ "$names_fix" = yes ] && auto=PASS
  say ""
  say "  In a logged-in session macOS may show a consent dialog for a key the binary is not trusted for;"
  say "  that is the known behaviour the sign timeout covers (the dialog-free guarantee is Q4, the daemon)."
  local dlg=no; yn "  Did a macOS dialog (not sudo's terminal prompt) appear? (recorded, does not fail Q5 by itself)" n && dlg=yes
  verdict Q5 "$auto" "handshake=$PROBE_RES in ${secs}s; signing error names the fix=$names_fix; macOS dialog=$dlg" \
    "PASS: handshake fails within the sign timeout (≈10 s, or sooner if you dismissed the dialog) and the logged error names the fix ('prldevops tls trust' / -T trusted app / partition list)" \
    "FAIL: hang beyond ~25 s, a completed handshake despite no trust, or an error that does not say how to fix it"
  qa_service_stop
  delete_system_identity "$cn"
}

run_Q7() {
  rule "Q7 — renewal with a newer identity, same CN (throwaway keychain, no sudo)"
  say "  Proves renewal without restart, and that expired / not-yet-valid newer identities are ignored."
  pause "build the identities, start the service on the keychain source" || { qa_record Q7 SKIP skipped; return; }
  ensure_ports_free || { qa_record Q7 SKIP "ports busy"; return; }
  local cn="q7.$CN_BASE" fmt="+%Y%m%d%H%M%SZ"
  local d_2d d_1h d_30m d_10m d_p1d d_p3d d_p2d
  d_2d=$(date -u -v-2d "$fmt"); d_1h=$(date -u -v-1H "$fmt"); d_30m=$(date -u -v-30M "$fmt"); d_10m=$(date -u -v-10M "$fmt")
  d_p1d=$(date -u -v+1d "$fmt"); d_p2d=$(date -u -v+2d "$fmt"); d_p3d=$(date -u -v+3d "$fmt")
  gen_cert_dated q7v1 "$d_2d" "$d_p2d" "$cn" || { qa_record Q7 FAIL "cert gen"; return; }
  gen_cert_dated q7v2 "$d_1h" "$d_p3d" "$cn"
  gen_cert_dated q7old "$d_30m" "$d_10m" "$cn"      # newer NotBefore than v2 but already expired
  gen_cert_dated q7fut "$d_p1d" "$d_p3d" "$cn"      # newer NotBefore than v2, not valid yet
  qa_keychain_init && import_identity "$QA_TMP/q7v1.crt" "$QA_TMP/q7v1.key" "$QA_KC" "$cn" \
    || { qa_record Q7 FAIL "keychain setup"; return; }
  qa_service_start TLS_CERTIFICATE_SOURCE=keychain TLS_KEYCHAIN="$QA_KC" TLS_KEYCHAIN_IDENTITY_LABEL="$cn" \
    || { qa_record Q7 FAIL "service did not start"; return; }
  local s0; s0=$(served_serial)

  cert_poll() { local want=$1 i s; for i in $(seq 1 12); do s=$(served_serial); [ "$s" = "$want" ] && return 0; sleep 1; done; return 1; }
  local ok=1 notes=""
  [ "$s0" = "$(cat "$QA_TMP/q7v1.serial")" ] || { ok=0; notes="$notes baseline-not-v1"; }

  say "  importing the newer valid identity (same CN)…"
  import_identity "$QA_TMP/q7v2.crt" "$QA_TMP/q7v2.key" "$QA_KC" "$cn" || { ok=0; notes="$notes import-v2"; }
  local t0=$SECONDS
  cert_poll "$(cat "$QA_TMP/q7v2.serial")" && say "  serial switched to the renewal after $((SECONDS - t0))s" \
    || { ok=0; notes="$notes renewal-not-served"; }

  say "  importing an EXPIRED newer-dated identity and a NOT-YET-VALID one…"
  import_identity "$QA_TMP/q7old.crt" "$QA_TMP/q7old.key" "$QA_KC" "$cn"
  import_identity "$QA_TMP/q7fut.crt" "$QA_TMP/q7fut.key" "$QA_KC" "$cn"
  say "  waiting 9 s (three reload intervals) to see whether either bad candidate gets served…"
  sleep 9
  local s1; s1=$(served_serial)
  [ "$s1" = "$(cat "$QA_TMP/q7v2.serial")" ] || { ok=0; notes="$notes bad-candidate-served($s1)"; }
  say "  served serial is still the renewal ($s1); now a FULL handshake (the renewed key must really sign)…"
  tls_handshake_ok "$QA_PORT" tls1_2 && tls_handshake_ok "$QA_PORT" tls1_3 || { ok=0; notes="$notes handshake-failed"; }

  local auto=FAIL; [ "$ok" = 1 ] && auto=PASS
  verdict Q7 "$auto" "renewal served; expired and not-yet-valid candidates ignored; ${notes:-no problems}" \
    "PASS: serial changes to the renewal within TLS_CERT_RELOAD_INTERVAL+2 s, no failed handshake, no restart; the expired / future-dated identities are never served" \
    "FAIL: the renewal is not picked up, a bad candidate is served, or a handshake fails"
  qa_service_stop
}

run_Q8_throwaway() {
  rule "Q8 — binary upgrade / ACL survival (throwaway keychain, no sudo)"
  say "  The binary at the SAME path is replaced by a rebuilt one (same team, different bytes)."
  say "  Either documented outcome passes: (a) it signs straight away, (b) clear error naming"
  say "  'prldevops tls trust', and that command then makes it sign."
  pause "build v1, serve from the keychain, then replace the binary with a rebuilt v2" || { qa_record Q8 SKIP skipped; return; }
  ensure_ports_free || { qa_record Q8 SKIP "ports busy"; return; }
  local cn="q8.$CN_BASE"
  gen_cert q8 ec 2 0
  RUN_BIN="$QA_TMP/prldevops"; cp -f "$BIN" "$RUN_BIN"
  QA_KC_EMPTY_PW=1 qa_keychain_init && import_identity "$QA_TMP/q8.crt" "$QA_TMP/q8.key" "$QA_KC" "$cn" || { qa_record Q8 FAIL "keychain setup"; return; }
  QA_NO_COPY=1 qa_service_start TLS_CERTIFICATE_SOURCE=keychain TLS_KEYCHAIN="$QA_KC" TLS_KEYCHAIN_IDENTITY_LABEL="$cn" \
    || { qa_record Q8 FAIL "v1 did not start"; return; }
  tls_handshake_ok "$QA_PORT" || { qa_record Q8 FAIL "v1 does not sign (Q3 problem, not Q8)"; return; }
  say "  v1 signs. Building v2 (different bytes)…"
  qa_service_stop
  QA_SKIP_BUILD=0 QA_VER_SUFFIX=-v2 BIN="$QA_TMP/prldevops-v2" qa_build || { qa_record Q8 FAIL "v2 build/sign failed"; return; }
  cp -f "$QA_TMP/prldevops-v2" "$RUN_BIN"
  QA_NO_COPY=1 qa_service_start TLS_CERTIFICATE_SOURCE=keychain TLS_KEYCHAIN="$QA_KC" TLS_KEYCHAIN_IDENTITY_LABEL="$cn" \
    || { qa_record Q8 FAIL "v2 did not start"; return; }

  local outcome="" ev
  if tls_handshake_ok "$QA_PORT"; then outcome="(a) signs straight away"; ev="v2 signs without trust"
  else
    say "  v2 is DENIED. Error text:"; grep -iE 'trust|25308|denied' "$QA_TMP/service.log" | tail -2 | cut -c1-220 | sed 's/^/    | /' >&2
    say "  Running: prldevops tls trust --label=$cn --keychain=<throwaway>"
    say "  (the throwaway keychain has an EMPTY password, like the System keychain, so the partition-list route can work)"
    "$RUN_BIN" tls trust --label="$cn" --keychain="$QA_KC" </dev/tty
    local i ok=0; for i in $(seq 1 10); do tls_handshake_ok "$QA_PORT" && { ok=1; break; }; sleep 1; done
    if [ "$ok" = 1 ]; then outcome="(b) denied, then 'tls trust' made it sign"; ev="denied -> trust -> signs"
    else outcome="FAIL: still denied after 'tls trust'"; ev="trust did not fix it"; fi
  fi
  say "  outcome: $outcome"
  local auto=PASS; case "$outcome" in FAIL*) auto=FAIL ;; esac
  say "  In a logged-in session macOS may show a consent dialog for the untrusted key (as in Q5); the"
  say "  dialog-free guarantee is the LaunchDaemon case — run Q8 in its daemon variant for that."
  local dlg=no; yn "  Did a macOS dialog appear? (recorded; a >20 s hang fails Q8)" n && dlg=yes
  ev="$ev; macOS dialog=$dlg"
  verdict Q8 "$auto" "$ev" "PASS (a): signs straight away" "PASS (b): clear error naming 'prldevops tls trust', and the command fixes it" \
    "FAIL: hang, GUI prompt, or the fix command not working"
  qa_service_stop
}

run_Q8() {
  rule "Q8 — binary upgrade / ACL survival"
  say "  The binary at the SAME path is replaced by a rebuilt one (same team, different bytes), then the"
  say "  service is restarted. Either documented outcome passes: (a) it signs straight away, (b) clear error"
  say "  naming 'prldevops tls trust', and that command then makes it sign. FAIL: hang, GUI prompt, or the"
  say "  fix command not working."
  say "    [d] LaunchDaemon + System keychain (production shape, needs sudo)   <- the faithful one"
  say "    [t] throwaway keychain in your login session (no sudo; macOS may show a consent dialog)"
  ask "  Which? [d/t] (Enter = d):"
  case "$ANS" in t|T) run_Q8_throwaway ;; *) run_Q8_daemon ;; esac
}

run_Q8_daemon() {
  announce_sudo "import throwaway identity $FIX_CN into $SYSKC and install LaunchDaemon $FIX_LABEL (as Q4)" \
                "replace $FIX_DIR/prldevops with a rebuilt v2 and restart the daemon" \
                "run '$FIX_DIR/prldevops tls trust' as root if v2 is refused, then remove the identity + daemon (unless kept)" \
    || { qa_record Q8 SKIP "sudo declined"; return; }
  pause "set up v1 on the daemon, rebuild v2, swap it in at the same path and probe" || { qa_record Q8 SKIP skipped; return; }
  ensure_ports_free || { qa_record Q8 SKIP "ports busy"; return; }
  [ -f "$FIX_PLIST" ] && { say "  removing a previous daemon/identity first"; fixture_down; SUDO_OK=1; }
  fixture_up || { qa_record Q8 FAIL "v1 fixture setup failed"; return; }
  probe_timed; [ "$PROBE_RES" = ALLOWED ] || { qa_record Q8 FAIL "v1 does not sign on the daemon (Q4 problem, not Q8)"; fixture_down; return; }
  say "  v1 signs. Building v2 (different bytes)…"
  QA_SKIP_BUILD=0 QA_VER_SUFFIX=-v2 BIN="$QA_TMP/prldevops-v2" qa_build || { qa_record Q8 FAIL "v2 build/sign failed"; fixture_down; return; }
  daemon_run "$QA_TMP/prldevops-v2" || { qa_record Q8 FAIL "could not start v2"; fixture_down; return; }
  probe_timed
  local outcome ev auto=PASS
  if [ "$PROBE_RES" = ALLOWED ]; then outcome="(a) signs straight away"; ev="v2 signs after the upgrade (${PROBE_SECS}s)"
  else
    say "  v2 is DENIED (${PROBE_SECS}s). The daemon's signing error:"
    S grep -E 'failed to sign|keychain signing' "$FIX_DIR/service.log" 2>/dev/null | tail -1 | fold -s -w 110 | sed 's/^/    | /' >&2
    local names=no
    S grep -E 'failed to sign|keychain signing' "$FIX_DIR/service.log" 2>/dev/null | tail -1 | grep -q "prldevops tls trust" && names=yes
    say "  Running as root: $FIX_DIR/prldevops tls trust --label=$FIX_CN --keychain=$SYSKC"
    S "$FIX_DIR/prldevops" tls trust --label="$FIX_CN" --keychain="$SYSKC" </dev/null 2>&1 | cut -c1-200 | sed 's/^/    /' >&2
    local i ok=0 how=""
    for i in 1 2 3; do sleep 2; probe_timed; [ "$PROBE_RES" = ALLOWED ] && { ok=1; how="signs on the next probe"; break; }; done
    if [ "$ok" = 0 ]; then
      say "  still denied without a restart; restarting the daemon (a restart is the documented fallback)…"
      daemon_run "$QA_TMP/prldevops-v2"; probe_timed; [ "$PROBE_RES" = ALLOWED ] && { ok=1; how="signs only after a restart"; }
    fi
    if [ "$ok" = 1 ] && [ "$names" = yes ]; then outcome="(b) denied with a clear error, then 'tls trust' fixed it ($how)"; ev="denied -> error names trust=$names -> trust -> $how"
    elif [ "$ok" = 1 ]; then outcome="FAIL: trust works but the denial error did not name it"; ev="error names trust=$names; $how"; auto=FAIL
    else outcome="FAIL: still denied after 'tls trust' and a restart"; ev="trust did not fix it"; auto=FAIL; fi
  fi
  say "  outcome: $outcome"
  local dlg=no; yn "  Did ANY macOS dialog appear on screen? (the daemon must never show one)" n && { dlg=YES; auto=FAIL; }
  verdict Q8 "$auto" "$ev; dialog=$dlg" "PASS (a): signs straight away" "PASS (b): clear error naming 'prldevops tls trust', and the command fixes it" \
    "FAIL: hang, GUI prompt, or the fix command not working"
  if yn "  Keep the daemon + identity for Q11?" n; then daemon_run "$BIN"; KEEP_FIXTURE=1; else fixture_down; fi
}

run_Q10() {
  rule "Q10 (human leg) — drain on an orchestrator-registered host"
  say "  run.sh Q10 already covers probe / 503 / job survival / undrain. This is the part needing a real"
  say "  orchestrator and (optionally) a launchd restart. Do it in another terminal; this script only"
  say "  starts a local service and collects your verdict."
  pause "start a local service you can drain" || { qa_record Q10h SKIP skipped; return; }
  ensure_ports_free || { qa_record Q10h SKIP "ports busy"; return; }
  qa_service_start TLS_CERTIFICATE_SOURCE=file TLS_CERTIFICATE_FILE="$QA_TMP/a.crt" TLS_PRIVATE_KEY_FILE="$QA_TMP/a.key" \
    || { qa_record Q10h FAIL "service did not start"; return; }
  say ""
  say "  If this host is NOT registered to an orchestrator, answer s at the verdict. Otherwise, on THIS host:"
  say "    api() { curl -sS -X \"\$1\" \"$QA_API\$2\" -H \"Authorization: Bearer \$TOK\" -H 'Content-Type: application/json' \${3:+-d \"\$3\"}; }"
  say "    (mint TOK yourself from the service you registered — this local qa service has its own database)"
  say "  Steps and expected results:"
  say "    1. start a long job (clone/pull)                  POST /v1/jobs/debug {\"profile\":\"pull_remote\"}"
  say "    2. drain                                          POST /v1/config/tools/drain {\"timeout_seconds\":300} → 202 draining"
  say "    3. probe                                          GET  /health/probe → {\"status\":\"DRAINING\"}"
  say "    4. new job                                        → 503 + Retry-After"
  say "    5. ON THE ORCHESTRATOR: host state                → draining, NOT unhealthy; selection skips it; last VM state kept"
  say "    6. prlctl list -a > before; restart the daemon; prlctl list -a > after; diff → EMPTY"
  say "    7. after boot: probe OK, orchestrator re-admits, interrupted job reads 'Interrupted by drain' (not 'crashed')"
  pause "do the steps above, then come back here" || { qa_record Q10h SKIP skipped; qa_service_stop; return; }
  ask "  Did the orchestrator state go healthy → draining → healthy (never unhealthy)? [y/n]"; local o1=$ANS
  ask "  Was the prlctl before/after diff empty? [y/n]"; local o2=$ANS
  ask "  Did the interrupted job say 'Interrupted by drain'? [y/n]"; local o3=$ANS
  local auto=FAIL; [ "$o1$o2$o3" = "yyy" ] && auto=PASS
  verdict Q10h "$auto" "orchestrator-state=$o1 prlctl-diff-empty=$o2 interrupted-by-drain=$o3" \
    "PASS: all three y" "FAIL: host went unhealthy, VMs changed, or the job says crashed" "SKIP: no orchestrator available"
  qa_service_stop
}

run_Q11() {
  rule "Q11 — sleep/wake and reboot with the daemon installed"
  say "  With the Q4 daemon serving: sleep 10 min, wake, probe; then reboot and probe with NO login."
  announce_sudo "install the Q4 daemon + identity if missing, and (if you choose) sleep the Mac with pmset" \
    || { qa_record Q11 SKIP "sudo declined"; return; }
  if [ ! -f "$FIX_PLIST" ]; then
    pause "set up the daemon fixture (same as Q4)" || { qa_record Q11 SKIP skipped; return; }
    fixture_up || { qa_record Q11 FAIL "fixture setup failed"; return; }
  else
    say "  daemon already installed; (re)starting it with the signed binary"
    daemon_run "$BIN" || { qa_record Q11 FAIL "could not start the daemon"; return; }
  fi
  KEEP_FIXTURE=1
  probe_timed; [ "$PROBE_RES" = ALLOWED ] || { qa_record Q11 FAIL "daemon does not sign before sleep (fix Q4 first)"; return; }
  say "  Put the Mac to sleep for ~10 minutes (lid/Apple menu), then wake it. Or let this script do it:"
  if yn "  Run 'pmset sleepnow' now? (the script resumes when the Mac wakes; wake it after ~10 min)" n; then S pmset sleepnow; sleep 5; fi
  pause "wake the Mac, then continue" || { qa_record Q11 SKIP skipped; return; }
  sleep 3; probe_timed; local wake=$PROBE_RES
  say ""; say "  Reboot half: the script cannot survive a reboot. The daemon and identity stay installed."
  say "  After the reboot, WITHOUT logging in to the desktop if you can (ssh in), run:"
  say "      $HERE/manual.sh Q11r"
  verdict Q11 "$([ "$wake" = ALLOWED ] && echo PASS || echo FAIL)" "after-wake=$wake (reboot result: record with Q11r)" \
    "PASS: signs after wake with no interaction" "FAIL: BLOCKED/hang after wake — record exactly what breaks (a finding, not a script bug)"
}

run_Q11r() {
  rule "Q11 (after reboot)"
  [ -f "$FIX_PLIST" ] || { qa_record Q11r SKIP "no daemon installed (run Q4/Q11 first)"; return; }
  say "  Probing the daemon that started at boot, with no interaction from you."
  wait_api || say "  (API not answering yet)"
  probe_timed
  verdict Q11r "$([ "$PROBE_RES" = ALLOWED ] && echo PASS || echo FAIL)" "after-reboot=$PROBE_RES (${PROBE_SECS}s)" \
    "PASS: signs after reboot with no login and no interaction" "FAIL: BLOCKED — note what the daemon log says"
  if yn "  Remove the daemon and test identity now?" y; then announce_sudo "remove $FIX_PLIST, $FIX_DIR and identity $FIX_CN" && fixture_down; KEEP_FIXTURE=0; fi
}

run_Q12() {
  rule "Q12 — customer canary pack (rehearsal; the real run is on ONE Jamf/SCEP-enrolled host)"
  say "  The customer runs (per .ai-agents/features/tls-keychain-and-live-reload/canary-handoff-pack.md):"
  say "      prldevops tls inspect"
  say "      prldevops tls trust --label=<CN>"
  say "      codesign -dv \"\$(command -v prldevops)\" 2>&1 | grep TeamIdentifier"
  say "  They send back exactly: (1) the tls inspect listing, (2) the ACL result of a test sign (or the exact"
  say "  error), (3) the identity's notAfter, (4) the codesign output of the INSTALLED binary, plus the service"
  say "  log lines around certificate swaps — never key material or tokens."
  if yn "  Rehearse 'tls inspect' here against the System keychain (read-only)?" n; then
    "$BIN" tls inspect </dev/tty 2>&1 | cut -c1-200 | sed 's/^/    /' >&2
  fi
  say ""; say "  Mark what the customer's reply contained:"
  local n=0 item
  for item in "tls inspect listing" "test-sign ACL result or exact error" "identity notAfter" "codesign output of the installed binary" "Jamf payload ACL settings"; do
    ask "    received: $item? [y/n]"; [ "$ANS" = y ] && n=$((n + 1))
  done
  local auto=SKIP; [ "$n" = 5 ] && auto=PASS
  verdict Q12 "$auto" "$n/5 canary items received" "PASS: all five items received and the test sign result is understood" \
    "SKIP: customer run not done yet (this is expected until the canary host reports)" "FAIL: the test sign failed on the real identity — attach the exact error"
}

# ---------------------------------------------------------------------------
# runner
# ---------------------------------------------------------------------------

manual_cleanup() {
  local cn
  if [ -f "$QA_TMP/sys-identities.txt" ]; then
    while IFS= read -r cn; do
      [ -n "$cn" ] || continue
      /usr/bin/security find-certificate -c "$cn" "$SYSKC" >/dev/null 2>&1 || continue
      say "  leftover System-keychain identity $cn"
      yn "  remove it with sudo?" y && { SUDO_OK=1; delete_system_identity "$cn"; }
    done < "$QA_TMP/sys-identities.txt"
  fi
  if [ "$KEEP_FIXTURE" = 1 ]; then
    say "  Daemon + identity left installed for Q11. Remove them with: $HERE/manual.sh --cleanup"
  elif [ -f "$FIX_PLIST" ] && [ "${QA_CLEANUP_FIXTURE:-1}" = 1 ]; then
    yn "  The Q4 daemon is still installed. Remove it (sudo)?" y && fixture_down
  fi
  qa_teardown
}

main() {
  local selected="" a
  for a in "$@"; do
    case "$a" in
      --list) echo "guided: $MANUAL_CASES   (plus Q11r after the reboot, --cleanup)"; exit 0 ;;
      --cleanup) QA_CLEANUP_FIXTURE=0; SUDO_OK=1; fixture_down; rm -rf "$QA_TMP"; exit 0 ;;
      *) selected="$selected $a" ;;
    esac
  done
  [ "$(uname)" = Darwin ] || { log "macOS only"; exit 2; }
  for a in curl "$O" /usr/bin/security codesign sudo; do command -v "$a" >/dev/null || { log "missing $a"; exit 2; }; done
  trap manual_cleanup EXIT
  [ -t 0 ] || [ -r /dev/tty ] || { log "needs a terminal"; exit 2; }

  case " $selected " in
    *" Q11r "*) : ;;   # after-reboot probe needs no build
    *) qa_build || { log "build/sign failed"; exit 2; }
       codesign -dv "$BIN" 2>&1 | grep -q "TeamIdentifier=$TEAM" \
         || log "WARNING: $BIN is not signed with team $TEAM — Q4/Q5/Q8 ACL results will not reflect production"
       qa_setup || { log "qa_setup failed"; exit 2; } ;;
  esac

  local c
  for c in ${selected:-$MANUAL_CASES}; do
    case "$c" in
      Q4) run_Q4 ;; Q5) run_Q5 ;; Q7) run_Q7 ;; Q8) run_Q8 ;; Q10) run_Q10 ;;
      Q11) run_Q11 ;; Q11r) run_Q11r ;; Q12) run_Q12 ;;
      *) log "unknown case $c (see --list)" ;;
    esac
    qa_service_stop      # a scenario that returned early must not leave its service holding the ports
  done

  printf '\n'; qa_results_md
  [ -n "${QA_RESULTS_FILE:-}" ] && { qa_results_md > "$QA_RESULTS_FILE"; log "results saved: $QA_RESULTS_FILE"; }
  echo "$QA_RESULTS" | grep -q '| FAIL |' && exit 1
  exit 0
}

main "$@"
