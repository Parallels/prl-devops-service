#!/bin/bash
# Throwaway spike (task 01, S1d). Run:  sudo bash spike/keychain-https/run-as-root-system.sh
#
# Tests the REAL /Library/Keychains/System.keychain, as a launchd SYSTEM daemon, with NO unlock.
# This is the production scenario. It TEMPORARILY imports ONE test identity (CN below) into the
# System keychain and removes it at the end. It never locks, unlocks, or edits anything else.
# Optional: SYSKC_PW="<System keychain password>" sudo -E bash ...  (only if you know it; never printed)
#
# Task 04a extension: phase E (upgrade survival + ACL refresh, human-run on macOS) needs two
# same-team-ID Developer ID signed builds of the spike binary at DIFFERENT byte sizes:
#   BIN_A=/path/signed-build-1 BIN_B=/path/signed-build-2 sudo -E bash run-as-root-system.sh
# Optionally PRLDEVOPS=/path/prldevops (built from this repo, any arch) so step (b) exercises the
# real `prldevops tls trust` command; without it the step falls back to raw /usr/bin/security.
set -u
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }

HERE="$(cd "$(dirname "$0")" && pwd)"
SRC="$HERE/keychain-https-cgo"
SYSKC=/Library/Keychains/System.keychain
CN=prl-spike-s1d-delete-me
TEAM=4C6364ACXT
LABEL=com.parallels.spike-tls
PLIST=/Library/LaunchDaemons/$LABEL.plist
PORT=5443
W="$(mktemp -d /tmp/prl-spike-sys.XXXXXX)"; chmod 700 "$W"
BIN="$W/keychain-https"; BAD="$W/adhoc-copy"
O=/usr/bin/openssl
IMPORTED=0

wd() { perl -e 'alarm shift; exec @ARGV' "$@"; }
UPG=/usr/local/bin/prl-spike-upgrade
RESULTS="$W/results.txt"
probe() {
  local s e r; s=$(date +%s)
  r=$(wd 25 openssl s_client -connect localhost:$PORT -tls1_3 </dev/null 2>&1 | grep -c "Peer signature type")
  e=$(date +%s)
  if [ "$r" -gt 0 ]; then echo "  $1: ALLOWED ($((e-s))s)"; echo "$1: ALLOWED ($((e-s))s)" >>"$RESULTS"; else echo "  $1: BLOCKED ($((e-s))s)"; echo "$1: BLOCKED ($((e-s))s)" >>"$RESULTS"; fi
}
cleanup() {
  launchctl bootout system "$PLIST" >/dev/null 2>&1
  rm -f "$PLIST" "$UPG"
  pkill -f "$W/" >/dev/null 2>&1
  if [ "$IMPORTED" = 1 ]; then
    security delete-identity -c "$CN" "$SYSKC" >/dev/null 2>&1
    security delete-certificate -c "$CN" "$SYSKC" >/dev/null 2>&1
    if security find-certificate -c "$CN" "$SYSKC" >/dev/null 2>&1; then
      echo "!! test identity still present in System keychain. Remove manually:"
      echo "   sudo security delete-identity -c $CN $SYSKC"
      echo "   sudo security delete-certificate -c $CN $SYSKC"
    else
      echo "test identity removed from System keychain"
    fi
  fi
  rm -rf "${W:?}"
  echo "cleanup done"
}
trap cleanup EXIT

[ -x "$SRC" ] || { echo "missing $SRC"; exit 1; }
if security find-certificate -c "$CN" "$SYSKC" >/dev/null 2>&1; then
  echo "refusing: a certificate named $CN already exists in $SYSKC (leftover?). Remove it first."; exit 1
fi
cp "$SRC" "$BIN"; cp "$SRC" "$BAD"; codesign --force --sign - "$BAD" >/dev/null 2>&1
echo "binary signature:"; codesign -dv "$BIN" 2>&1 | grep -E "TeamIdentifier|Authority=Dev"
echo
echo "--- System keychain state (as root, read only)"
security show-keychain-info "$SYSKC" 2>&1 | sed 's/^/  /'
security list-keychains -d system 2>&1 | sed 's/^/  search list: /'

cd "$W"
$O ecparam -name prime256v1 -genkey -noout -out ec.key
$O req -x509 -new -key ec.key -out ec.crt -subj "/CN=$CN" -days 2 2>/dev/null
P12="$(openssl rand -hex 16)"
$O pkcs12 -export -inkey ec.key -in ec.crt -out ec.p12 -passout "pass:$P12"
echo
echo "--- importing ONE test identity into the System keychain (-x non-extractable, -T trusted binary)"
if security import ec.p12 -k "$SYSKC" -P "$P12" -x -T "$BIN" >"$W/imp.log" 2>&1; then IMPORTED=1; echo "  imported"; else echo "  IMPORT FAILED:"; cat "$W/imp.log"; IMPORTED=1; exit 1; fi
rm -f ec.key ec.p12; unset P12

echo "--- partition list teamid:$TEAM (needs the keychain password)"
PW_USED="empty password"
if [ -n "${SYSKC_PW:-}" ]; then
  PW_USED="SYSKC_PW"
  security set-key-partition-list -S "teamid:$TEAM" -s -k "$SYSKC_PW" "$SYSKC" >"$W/pl.log" 2>&1; PL=$?
else
  security set-key-partition-list -S "teamid:$TEAM" -s -k "" "$SYSKC" >"$W/pl.log" 2>&1; PL=$?
fi
if [ $PL = 0 ]; then echo "  partition list SET (using $PW_USED)"; else echo "  partition list NOT set (using $PW_USED): $(tr '\n' ' ' <"$W/pl.log" | cut -c1-200)"; fi
unset SYSKC_PW

run_daemon() { # binary description
  launchctl bootout system "$PLIST" >/dev/null 2>&1
  cat >"$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>$LABEL</string>
<key>ProgramArguments</key><array><string>$1</string><string>-keychain</string><string>$SYSKC</string><string>-label</string><string>$CN</string><string>-addr</string><string>:$PORT</string></array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><false/>
<key>StandardOutPath</key><string>$W/d.log</string><key>StandardErrorPath</key><string>$W/d.log</string>
</dict></plist>
EOF
  chown root:wheel "$PLIST"; chmod 644 "$PLIST"
  launchctl bootstrap system "$PLIST" || { echo "  bootstrap failed"; return; }
  sleep 3
  probe "$2"
  grep -E 'loaded|failed|FATAL' "$W/d.log" | cut -c1-210 | sed 's/^/    log: /' | head -3
  if [ "${IDLE_TEST:-0}" = 1 ] && [ "$1" = "$BIN" ]; then
    echo "    (idle test: waiting 330 s, past the 300 s lock timeout; do not sleep the Mac)"
    sleep 330
    probe "$2 AFTER 330 s IDLE"
    grep -E 'failed|FATAL' "$W/d.log" | cut -c1-210 | sed 's/^/    log: /' | head -2
  fi
  : > "$W/d.log"
  launchctl bootout system "$PLIST" >/dev/null 2>&1; sleep 1
}

echo
echo "=== D: launchd SYSTEM daemon (uid 0, no GUI session) using the REAL System keychain, NO unlock call"
run_daemon "$BIN" "D1 Parallels-signed binary"
run_daemon "$BAD" "D2 ad-hoc copy (negative control)"

echo
echo "=== E (task 04a): upgrade survival on the REAL System keychain"
echo "    Question: after an upgrade replaces the binary (same team ID, new bytes), does the daemon still sign without prompts?"
if [ -n "${BIN_A:-}" ] && [ -n "${BIN_B:-}" ] && [ -f "$BIN_A" ] && [ -f "$BIN_B" ]; then
  echo "    binaries: A=$BIN_A B=$BIN_B"
  codesign -dvv "$BIN_A" 2>&1 | grep -E "TeamIdentifier|Authority=Developer ID" | sed 's/^/      A: /'
  codesign -dvv "$BIN_B" 2>&1 | grep -E "TeamIdentifier|Authority=Developer ID" | sed 's/^/      B: /'
  mkdir -p /usr/local/bin
  cp "$BIN_A" "$UPG"; chmod 755 "$UPG"
  run_daemon "$UPG" "E1 baseline signed A at stable path"
  cp "$BIN_B" "$UPG"; chmod 755 "$UPG"
  run_daemon "$UPG" "E2a plain replace same path same team ID new bytes (the upgrade)"
  if grep -q "E2a plain replace.*BLOCKED" "$RESULTS" 2>/dev/null; then
    echo "    E2a BLOCKED -> (b) re-run trust for the new binary"
    if [ -n "${PRLDEVOPS:-}" ] && [ -x "$PRLDEVOPS" ]; then
      echo "      using prldevops tls trust"; "$PRLDEVOPS" tls trust --keychain "$SYSKC" --team-id "$TEAM" 2>&1 | sed 's/^/      /'
    else
      echo "      PRLDEVOPS not given; falling back to raw security set-key-partition-list (empty password)"
      security set-key-partition-list -S "apple-tool:,apple:,codesign:,teamid:$TEAM" -s -k "" "$SYSKC" 2>&1 | cut -c1-200 | sed 's/^/      /'
    fi
    run_daemon "$UPG" "E2b after re-running trust"
  else
    echo "    E2a ALLOWED -> (b) not needed; team-ID partition list already survives the rebuild"
  fi
  MOVED="$W/prl-spike-upgrade-moved"
  cp "$UPG" "$MOVED"; chmod 755 "$MOVED"
  run_daemon "$MOVED" "E3 same bytes different path"
  echo
  echo "=== E results (paste this table into .ai-agents/features/tls-keychain-and-live-reload/experiments.md under S4)"
  grep -E "^E[0-9]" "$RESULTS" 2>/dev/null | sed 's/^/  /'
else
  echo "  SKIP: set BIN_A and BIN_B to two Developer ID (team $TEAM) signed builds of the spike to run phase E."
  echo "  See .ai-agents/features/tls-keychain-and-live-reload/experiments.md S4 for the exact procedure."
fi

echo
echo "=== finished (D1 ALLOWED = System keychain is usable by the daemon without unlocking)"
