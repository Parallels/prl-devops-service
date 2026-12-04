#!/bin/bash
# Throwaway spike (task 01, S1d). Run:  sudo bash spike/keychain-https/run-as-root-system.sh
#
# Tests the REAL /Library/Keychains/System.keychain, as a launchd SYSTEM daemon, with NO unlock.
# This is the production scenario. It TEMPORARILY imports ONE test identity (CN below) into the
# System keychain and removes it at the end. It never locks, unlocks, or edits anything else.
# Optional: SYSKC_PW="<System keychain password>" sudo -E bash ...  (only if you know it; never printed)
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
cleanup() {
  launchctl bootout system "$PLIST" >/dev/null 2>&1
  rm -f "$PLIST"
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

probe() {
  local s e r; s=$(date +%s)
  r=$(wd 25 openssl s_client -connect localhost:$PORT -tls1_3 </dev/null 2>&1 | grep -c "Peer signature type")
  e=$(date +%s)
  if [ "$r" -gt 0 ]; then echo "  $1: ALLOWED ($((e-s))s)"; else echo "  $1: BLOCKED ($((e-s))s)"; fi
}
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
echo "=== finished (D1 ALLOWED = System keychain is usable by the daemon without unlocking)"
