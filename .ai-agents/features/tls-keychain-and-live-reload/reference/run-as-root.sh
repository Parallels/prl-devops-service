#!/bin/bash
# Throwaway spike (task 01, S1c). Run:  sudo bash spike/keychain-https/run-as-root.sh
# Tests the Keychain signer as ROOT, including as a real launchd system daemon (no GUI session).
# Uses a throwaway keychain FILE, never the System keychain. Cleans up after itself.
# Passwords are random, kept in shell variables only, never printed or written to disk.
set -u
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }

HERE="$(cd "$(dirname "$0")" && pwd)"
SRC="$HERE/keychain-https-cgo"          # Parallels-signed spike binary
TEAM=4C6364ACXT
LABEL=com.parallels.spike-tls
PLIST=/Library/LaunchDaemons/$LABEL.plist
W="$(mktemp -d /tmp/prl-spike-root.XXXXXX)"; chmod 700 "$W"
KC="$W/root.keychain-db"
BIN="$W/keychain-https"                 # copy keeps the signature; the ACL trusts THIS path
BAD="$W/adhoc-copy"
O=/usr/bin/openssl
PORT=5443

wd() { perl -e 'alarm shift; exec @ARGV' "$@"; }
cleanup() {
  launchctl bootout system "$PLIST" >/dev/null 2>&1
  rm -f "$PLIST"
  pkill -f "$W/" >/dev/null 2>&1
  security delete-keychain "$KC" >/dev/null 2>&1
  rm -rf "${W:?}"
  echo "cleanup done"
}
trap cleanup EXIT

[ -x "$SRC" ] || { echo "missing $SRC"; exit 1; }
cp "$SRC" "$BIN"
echo "binary signature:"; codesign -dv "$BIN" 2>&1 | grep -E "TeamIdentifier|Authority=Dev"
cp "$SRC" "$BAD"; codesign --force --sign - "$BAD" >/dev/null 2>&1

# --- throwaway identity + keychain, created AS ROOT, trusting BIN + team partition list
cd "$W"
$O ecparam -name prime256v1 -genkey -noout -out ec.key
$O req -x509 -new -key ec.key -out ec.crt -subj "/CN=prl-spike-ec" -days 30 2>/dev/null
KPW="$(openssl rand -hex 8)"; P12="$(openssl rand -hex 16)"
$O pkcs12 -export -inkey ec.key -in ec.crt -out ec.p12 -passout "pass:$P12"
security create-keychain -p "$KPW" "$KC"
security set-keychain-settings "$KC"
security unlock-keychain -p "$KPW" "$KC"
security import ec.p12 -k "$KC" -P "$P12" -x -T "$BIN" >/dev/null 2>&1 && echo "identity imported (non-extractable, -T trusted)"
security set-key-partition-list -S "teamid:$TEAM" -s -k "$KPW" "$KC" >/dev/null 2>&1 && echo "partition list set teamid:$TEAM"
umask 077; printf %s "$KPW" > "$W/pw"; chmod 600 "$W/pw"
rm -f ec.key ec.p12; unset KPW P12

probe() { # description  -> prints ALLOWED/BLOCKED and seconds taken
  local s e r
  s=$(date +%s)
  r=$(wd 25 openssl s_client -connect localhost:$PORT -tls1_3 </dev/null 2>&1 | grep -c "Peer signature type")
  e=$(date +%s)
  if [ "$r" -gt 0 ]; then echo "  $1: ALLOWED ($((e-s))s)"; else echo "  $1: BLOCKED ($((e-s))s)"; fi
}

echo
echo "=== A: root process started from this terminal (a GUI session is still reachable, a dialog may show: click Deny)"
for who in "$BIN" "$BAD"; do
  "$who" -keychain "$KC" -label prl-spike-ec -addr ":$PORT" >"$W/a.log" 2>&1 & pid=$!; sleep 2
  probe "$(basename "$who") as root"
  kill $pid 2>/dev/null; wait $pid 2>/dev/null
done

echo
echo "=== B: launchd SYSTEM daemon (no GUI session, like production). Negative case shows fail-fast vs hang."
run_daemon() { # binary note [extra program args]
  launchctl bootout system "$PLIST" >/dev/null 2>&1
  cat >"$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>$LABEL</string>
<key>ProgramArguments</key><array><string>$1</string><string>-keychain</string><string>$KC</string><string>-label</string><string>prl-spike-ec</string><string>-addr</string><string>:$PORT</string>${3:+<string>-pwfile</string><string>$W/pw</string>}</array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><false/>
<key>StandardOutPath</key><string>$W/d.log</string><key>StandardErrorPath</key><string>$W/d.log</string>
</dict></plist>
EOF
  chown root:wheel "$PLIST"; chmod 644 "$PLIST"
  launchctl bootstrap system "$PLIST" || { echo "  bootstrap failed"; return; }
  sleep 3
  probe "$2"
  grep -E 'unlock|failed|FATAL' "$W/d.log" | cut -c1-210 | sed 's/^/    log: /' | head -3 ; : > "$W/d.log"
  launchctl bootout system "$PLIST" >/dev/null 2>&1; sleep 1
}
run_daemon "$BIN" "B1 signed binary under launchd, keychain locked in daemon session"
run_daemon "$BIN" "B2 signed binary under launchd, daemon unlocks keychain itself" unlock
run_daemon "$BAD" "B3 ad-hoc copy under launchd, daemon unlocks keychain (negative control)" unlock

echo
echo "=== C: what does a rebuild do under launchd? (re-sign step is manual: see notes)"
echo "  skipped here; row 18 in experiments.md covered rebuild+re-sign as a user."
echo "=== finished"
