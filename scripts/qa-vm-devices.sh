#!/usr/bin/env bash
#
# qa-vm-devices.sh — manual QA runner for the v2 devices API (feature card 09).
#
# Runs every row of .ai-agents/features/vm-devices-api-v2/tasks/09-qa-runbook.md
# against a real Parallels Desktop host and prints PASS/FAIL per row plus the
# response body, so results can be recorded in the card. Rows that need human
# eyes (guest visibility, filesystem) print CHECK lines instead.
#
# Setup (see the card for details):
#   - host module running with Parallels Desktop; throwaway VMs qa-1 and qa-2;
#   - one ISO file; qa-1 stopped when starting the script.
#
# Usage:
#   export TOKEN=<api token>                     # or TOKEN from auth/token
#   export ISO=/path/to/guest-tools.iso
#   scripts/qa-vm-devices.sh                     # host rows
#   ORCH_URL=http://127.0.0.1:5081/api HOST_ID=<host name> scripts/qa-vm-devices.sh --orchestrator
#
# Env overrides: BASE_URL (default http://127.0.0.1:5090/api), ORCH_URL,
# HOST_ID, VM (qa-1), VM2 (qa-2), ISO.

set -u

MODE="${1:-host}"
BASE_URL="${BASE_URL:-http://127.0.0.1:5090/api}"
ORCH_URL="${ORCH_URL:-http://127.0.0.1:5081/api}"
HOST_ID="${HOST_ID:-}"
VM="${VM:-qa-1}"
VM2="${VM2:-qa-2}"
TOKEN="${TOKEN:?set TOKEN to an api token (LIST_VM/UPDATE_VM claims)}"
ISO="${ISO:?set ISO to an existing .iso path on the host}"

BODY=$(mktemp)
CODE=""
PASS=0; FAIL=0; SKIP=0

jget() { # jget <field> — dotted path from the last response body
	node -e '
		const fs = require("fs");
		let d; try { d = JSON.parse(fs.readFileSync(process.argv[1], "utf8")); } catch (e) { process.exit(2); }
		const p = process.argv[2].split(".");
		for (const k of p) { if (d === null || d === undefined) break; d = d[k]; }
		if (d === null || d === undefined) process.exit(3);
		if (typeof d === "object") process.stdout.write(JSON.stringify(d)); else process.stdout.write(String(d));
	' "$BODY" "$1"
}

api() { # api <METHOD> <PATH> [JSON_BODY] [BASE]
	local method="$1" path="$2" json="${3:-}" base="${4:-$BASE_URL}"
	rm -f "$BODY"
	if [ -n "$json" ]; then
		CODE=$(curl -s -o "$BODY" -w "%{http_code}" -X "$method" "${base}${path}" \
			-H "Authorization: Bearer ${TOKEN}" -H "Content-Type: application/json" -d "$json")
	else
		CODE=$(curl -s -o "$BODY" -w "%{http_code}" -X "$method" "${base}${path}" \
			-H "Authorization: Bearer ${TOKEN}")
	fi
}

show() {
	head -c 400 "$BODY" 2>/dev/null; echo
}

# row <id> <expect-code> <expect-slug-or-empty> <label> — after an api call
row() {
	local id="$1" want="$2" slug="$3" label="$4" ok=1 why=""
	if [ "$CODE" != "$want" ]; then ok=0; why="status $CODE, want $want"; fi
	if [ "$ok" = 1 ] && [ -n "$slug" ]; then
		local got; got=$(jget "stack.0.error") || got=""
		if [ "$got" != "$slug" ]; then ok=0; why="slug ${got:-<none>}, want ${slug}"; fi
	fi
	if [ "$ok" = 1 ]; then
		PASS=$((PASS+1)); printf 'PASS  %-4s %s\n' "$id" "$label"
	else
		FAIL=$((FAIL+1)); printf 'FAIL  %-4s %s — %s\n' "$id" "$label" "$why"; show
	fi
}

check() { printf 'CHECK %-4s %s\n' "$1" "$2"; }
skip()  { SKIP=$((SKIP+1)); printf 'SKIP  %-4s %s (%s)\n' "$1" "$2" "$3"; }

if [ "$MODE" = "--orchestrator" ]; then
	[ -n "$HOST_ID" ] || { echo "HOST_ID is required with --orchestrator"; exit 2; }
	echo "== Orchestrator rows (both families; run AFTER the host phase so ${VM} is running) =="
	for fam in "/orchestrator/machines" "/orchestrator/hosts/${HOST_ID}/machines"; do
		echo "-- family ${fam} --"
		# Row 1 via orchestrator: add an hdd
		api POST "/v2${fam}/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":128}}' "$ORCH_URL"
		row "1${fam}" 201 "" "add hdd via orchestrator"
		NA=$(jget "device.name"); [ -n "$NA" ] || { echo "      cannot continue this family"; continue; }
		# Row 3 via orchestrator: detach it (image kept)
		api DELETE "/v2${fam}/${VM}/devices/${NA}" "" "$ORCH_URL"
		row "3${fam}" 200 "" "detach ${NA} via orchestrator"
		IMG=$(jget "removed.image"); DEL=$(jget "removed.image_deleted")
		echo "      removed.image=${IMG} image_deleted=${DEL}"
		# Row 5 via orchestrator: attach the image once, then attempt the duplicate
		api POST "/v2${fam}/${VM}/devices" "{\"type\":\"hdd\",\"hdd\":{\"image\":\"${IMG}\"}}" "$ORCH_URL"
		api POST "/v2${fam}/${VM}/devices" "{\"type\":\"hdd\",\"hdd\":{\"image\":\"${IMG}\"}}" "$ORCH_URL"
		row "5${fam}" 409 image_in_use "duplicate attach via orchestrator"
		# Row 8 via orchestrator: snapshot, then refuse to detach the referenced disk
		api POST "/v1/machines/${VM}/snapshots" '{"snapshot_name":"qa-snap-orch"}' "$ORCH_URL"
		echo "      snapshot precondition answered ${CODE}"
		api DELETE "/v2${fam}/${VM}/devices/${NA}" "" "$ORCH_URL"
		row "8${fam}" 409 snapshot_in_use "detach snapshot-referenced disk via orchestrator"
		DESC=$(jget "stack.0.description"); echo "      stack[0].description=${DESC:-<none>} — snapshot names must survive forwarding"
		# Clean up: force-remove the disk; snapshot deletion is manual (v1 API)
		api DELETE "/v2${fam}/${VM}/devices/${NA}?image=destroy_force&confirm=${NA}" "" "$ORCH_URL"
		check "clean${fam}" "delete snapshot qa-snap-orch: GET /v1/machines/${VM}/snapshots then DELETE by id"
		# Rows 30/32 via orchestrator: running-VM behaviour forwarded
		api POST "/v2${fam}/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":64}}' "$ORCH_URL"
		row "30${fam}" 201 "" "add hdd to running VM via orchestrator"
		RR=$(jget "requires_restart"); [ "$RR" = "true" ] && { PASS=$((PASS+1)); echo "PASS  30b${fam} requires_restart=true survives forwarding"; } || { FAIL=$((FAIL+1)); echo "FAIL  30b${fam} requires_restart=${RR}"; }
		RN=$(jget "device.name"); [ -n "$RN" ] && api DELETE "/v2${fam}/${VM}/devices/${RN}" "" "$ORCH_URL"
		api POST "/v2${fam}/${VM}/devices" '{"type":"net","net":{"net_type":"shared"}}' "$ORCH_URL"
		row "32${fam}" 409 vm_running "add net to running VM via orchestrator"
	done
	echo "PASS=$PASS FAIL=$FAIL SKIP=$SKIP"
	exit $([ "$FAIL" = 0 ] && echo 0 || echo 1)
fi

echo "== Stopped VM rows (${BASE_URL}, VM=${VM}) =="

# Row 1 — add hdd
api POST "/v2/machines/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":128}}'
row 1 201 "" "add hdd size_mb=128"
N1=$(jget "device.name"); BOOT=$(jget "boot_order") || BOOT=""
[ "$CODE" = 201 ] && echo "      name=${N1} boot_order=${BOOT}"
[ -n "$(jget requires_restart)" ] && [ "$(jget requires_restart)" = "true" ] && { FAIL=$((FAIL+1)); echo "FAIL  1    requires_restart must be false on a stopped VM"; }

# Row 2 — names are recycled
api POST "/v2/machines/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":128}}'
N2=$(jget "device.name")
api DELETE "/v2/machines/${VM}/devices/${N1}" ""
IMG1=$(jget "removed.image")
api POST "/v2/machines/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":128}}'
N3=$(jget "device.name")
if [ "$N3" = "$N1" ]; then PASS=$((PASS+1)); echo "PASS  2    freed slot reused (${N1}); image carried: ${IMG1:-<none>}"; else FAIL=$((FAIL+1)); echo "FAIL  2    recycled name ${N3}, want ${N1}"; fi
check 2   "removed.image of the first delete: ${IMG1:-<none>} — must be a path inside the .pvm"

# Row 3 — detach keeps the file
api DELETE "/v2/machines/${VM}/devices/${N3}" ""
row 3 200 "" "detach ${N3}"
IMG2=$(jget "removed.image"); DEL=$(jget "removed.image_deleted")
echo "      removed.image=${IMG2} image_deleted=${DEL}"
check 3   "ls -l \"${IMG2:-<none>}\" — the bundle must STILL EXIST"
if [ "$DEL" = "false" ] && [ "$CODE" = 200 ]; then PASS=$((PASS+1)); echo "PASS  3b   image_deleted=false"; else FAIL=$((FAIL+1)); echo "FAIL  3b   image_deleted=${DEL}, want false"; fi

# Row 4 — re-attach by image
api POST "/v2/machines/${VM}/devices" "{\"type\":\"hdd\",\"hdd\":{\"image\":\"${IMG2}\"}}"
row 4 201 "" "attach existing image"
SZ=$(jget "device.size_mb"); echo "      size recovered: ${SZ:-<none>} Mb"

# Row 5 — same image, same VM
api POST "/v2/machines/${VM}/devices" "{\"type\":\"hdd\",\"hdd\":{\"image\":\"${IMG2}\"}}"
row 5 409 image_in_use "attach same image again to ${VM}"

# Row 6 — same image, other VM
api POST "/v2/machines/${VM2}/devices" "{\"type\":\"hdd\",\"hdd\":{\"image\":\"${IMG2}\"}}"
row 6 409 image_in_use "attach image owned by ${VM} to ${VM2}"

# Row 7 — destroy an un-snapshotted disk (add a fresh one first)
api POST "/v2/machines/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":64}}'
N4=$(jget "device.name")
api DELETE "/v2/machines/${VM}/devices/${N4}?image=destroy" ""
row 7 200 "" "destroy fresh disk ${N4}"
IMG4=$(jget "removed.image"); DEL=$(jget "removed.image_deleted")
if [ "$DEL" = "true" ]; then PASS=$((PASS+1)); echo "PASS  7b   image_deleted=true"; else FAIL=$((FAIL+1)); echo "FAIL  7b   image_deleted=${DEL}, want true"; fi
check 7   "ls \"${IMG4:-<none>}\" — bundle must be GONE"

# Row 8/9 — snapshot restriction (precondition: disk exists BEFORE the snapshot)
api POST "/v2/machines/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":128}}'
SNAPDISK=$(jget "device.name")
check 8   "create a snapshot of ${VM} NOW (POST /v1/machines/${VM}/snapshots {\"snapshot_name\":\"qa-snap\"}), then press Enter"
read -r _
check 8   "re-run with --continue past this prompt if you took the snapshot out of band"
api DELETE "/v2/machines/${VM}/devices/${SNAPDISK}" ""
row 8 409 snapshot_in_use "plain detach of snapshot-referenced disk"
DESC=$(jget "stack.0.description"); echo "      stack[0].description=${DESC:-<none>} — must name qa-snap"
api DELETE "/v2/machines/${VM}/devices/${SNAPDISK}?image=destroy" ""
row 9 409 snapshot_in_use "destroy of snapshot-referenced disk"

# Row 10 — destroy_force
api DELETE "/v2/machines/${VM}/devices/${SNAPDISK}?image=destroy_force" ""
row 10a 400 "" "destroy_force without confirm"
api DELETE "/v2/machines/${VM}/devices/${SNAPDISK}?image=destroy_force&confirm=${SNAPDISK}" ""
row 10b 200 "" "destroy_force with confirm"
check 10  "snapshot qa-snap must still be LISTED (GET /v1/machines/${VM}/snapshots) and the bundle gone"

# Row 11 — grow then shrink
api POST "/v2/machines/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":128}}'
HD=$(jget "device.name")
api PATCH "/v2/machines/${VM}/devices/${HD}" '{"hdd":{"size_mb":256}}'
row 11a 200 "" "grow ${HD} to 256"
api PATCH "/v2/machines/${VM}/devices/${HD}" '{"hdd":{"size_mb":64}}'
row 11b 400 invalid_request "shrink ${HD} refused"

# Row 12 — enable/disable
api PATCH "/v2/machines/${VM}/devices/${HD}" '{"enabled":false}'
row 12a 200 "" "disable ${HD}"
api GET "/v2/machines/${VM}/devices/${HD}"
EN=$(jget "enabled")
if [ "$EN" = "False" ] || [ "$EN" = "false" ]; then PASS=$((PASS+1)); echo "PASS  12b  GET shows enabled=false"; else FAIL=$((FAIL+1)); echo "FAIL  12b  GET enabled=${EN}"; fi
api PATCH "/v2/machines/${VM}/devices/${HD}" '{"enabled":true}'
row 12c 200 "" "enable ${HD}"

# Row 13 — net add + patches
api POST "/v2/machines/${VM}/devices" '{"type":"net","net":{"net_type":"shared"}}'
row 13a 201 "" "add net shared"
NET=$(jget "device.name"); MAC=$(jget "device.mac")
api PATCH "/v2/machines/${VM}/devices/${NET}" '{"net":{"net_type":"host_only"}}'
row 13b 200 "" "patch net_type host_only"
api PATCH "/v2/machines/${VM}/devices/${NET}" '{"net":{"adapter_type":"e1000"}}'
row 13c 200 "" "patch adapter_type e1000"
api GET "/v2/machines/${VM}/devices/${NET}"
NT=$(jget "net_type"); AT=$(jget "adapter_type"); MAC2=$(jget "mac")
[ "$NT" = "host_only" ] && { PASS=$((PASS+1)); echo "PASS  13d  read-back host_only (prlctl 'host' mapped)"; } || { FAIL=$((FAIL+1)); echo "FAIL  13d  net_type=${NT}, want host_only"; }
[ "$MAC" = "$MAC2" ] && { PASS=$((PASS+1)); echo "PASS  13e  MAC unchanged"; } || { FAIL=$((FAIL+1)); echo "FAIL  13e  MAC ${MAC} -> ${MAC2}"; }

# Row 14 — net without net_type
api POST "/v2/machines/${VM}/devices" '{"type":"net","net":{"adapter_type":"virtio"}}'
row 14 400 invalid_request "add net without net_type"
MSG=$(jget "message") && echo "      message: ${MSG}"

# Row 15 — cdrom needs image
api POST "/v2/machines/${VM}/devices" '{"type":"cdrom","cdrom":{}}'
row 15a 400 "" "add cdrom without image"
api POST "/v2/machines/${VM}/devices" "{\"type\":\"cdrom\",\"cdrom\":{\"image\":\"${ISO}\"}}"
row 15b 201 "" "add cdrom with ISO"

# Row 16 — serial
api POST "/v2/machines/${VM}/devices" '{"type":"serial","serial":{"output":"/tmp/qa-serial.log"}}'
row 16a 201 "" "add serial output"
SER=$(jget "device.name")
api PATCH "/v2/machines/${VM}/devices/${SER}" '{"serial":{"output":"/tmp/qa-serial2.log"}}'
row 16b 200 "" "patch serial output"
api DELETE "/v2/machines/${VM}/devices/${SER}" ""
row 16c 200 "" "remove serial"

# Row 17 — singletons
api POST "/v2/machines/${VM}/devices" '{"type":"sound","sound":{}}'   # ensure present (201 or 409)
api POST "/v2/machines/${VM}/devices" '{"type":"sound","sound":{}}'
row 17a 409 already_exists "second sound"
api POST "/v2/machines/${VM}/devices" '{"type":"usb"}'                 # ensure present
api POST "/v2/machines/${VM}/devices" '{"type":"usb"}'
row 17b 409 already_exists "second usb"
api DELETE "/v2/machines/${VM}/devices/sound0" ""
api POST "/v2/machines/${VM}/devices" '{"type":"sound","sound":{}}'
row 17c 201 "" "re-add sound after remove"

# Row 18 — unknown device
api DELETE "/v2/machines/${VM}/devices/nosuch" ""
row 18 404 not_found "delete unknown device"

# Row 19 — unsupported types
api POST "/v2/machines/${VM}/devices" '{"type":"fdd"}'
row 19a 400 invalid_request "type fdd"
api POST "/v2/machines/${VM}/devices" '{"type":"parallel"}'
row 19b 400 invalid_request "type parallel"

# Row 20 — boot disk round trip (destructive but throwaway VM)
check 20  "DELETE+re-attach of ${VM}'s hdd0 follows — VM must be a throwaway clone. Ctrl-C to abort, Enter to go"
read -r _
api DELETE "/v2/machines/${VM}/devices/hdd0" ""
row 20a 200 "" "detach hdd0"
WARN=$(jget "warnings") && echo "      warnings: ${WARN:-<none>} — boot-disk warning expected"
BOOT0=$(jget "boot_order"); echo "      boot_order now: ${BOOT0}"
IMG0=$(jget "removed.image")
api POST "/v2/machines/${VM}/devices" "{\"type\":\"hdd\",\"hdd\":{\"image\":\"${IMG0}\"}}"
row 20b 201 "" "re-attach OS disk"
NEW0=$(jget "device.name"); BOOT1=$(jget "boot_order"); echo "      boot_order after re-attach: ${BOOT1}"
case "$BOOT1" in *" $NEW0"|"$NEW0") echo "      NOTE: ${NEW0} is LAST in boot order (F8) — verify by eye"; check 20 "boot order: ${NEW0} last?";; *) echo "      UNEXPECTED: ${NEW0} not last — record it";; esac

# Row 21 — expand read-back
api POST "/v2/machines/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":128,"disk_type":"expand"}}'
EX=$(jget "device.disk_type")
if [ "$EX" = "expand" ]; then PASS=$((PASS+1)); echo "PASS  21   disk_type reads back 'expand'"; else FAIL=$((FAIL+1)); echo "FAIL  21   disk_type=${EX}, want expand"; fi

# Row 22 — bridged read-back
api POST "/v2/machines/${VM}/devices" '{"type":"net","net":{"net_type":"bridged"}}'
row 22a 201 "" "add net bridged"
NETB=$(jget "device.name")
api GET "/v2/machines/${VM}/devices/${NETB}"
NTB=$(jget "net_type"); echo "      bridged read-back: ${NTB} — RECORD the real value (plan §11)"
check 22  "does GET show net_type=bridged? record verbatim"

echo
echo "== Running VM rows (starting ${VM}) =="
check 30  "about to START ${VM}. Ctrl-C to abort, Enter to go"
read -r _
api POST "/v1/machines/${VM}/start"
echo "      start answered ${CODE}"
sleep 5

api POST "/v2/machines/${VM}/devices" '{"type":"hdd","hdd":{"size_mb":128}}'
row 30 201 "" "add hdd to running VM"
RR=$(jget "requires_restart"); VS=$(jget "vm_state")
[ "$RR" = "true" ] && [ "$VS" = "running" ] && { PASS=$((PASS+1)); echo "PASS  30b  requires_restart=true, vm_state=running"; } || { FAIL=$((FAIL+1)); echo "FAIL  30b  requires_restart=${RR} vm_state=${VS}"; }
HN=$(jget "device.name")
api GET "/v2/machines/${VM}/devices/${HN}"
ST=$(jget "state"); [ "$ST" = "disconnected" ] && { PASS=$((PASS+1)); echo "PASS  30c  new hdd state=disconnected"; } || { FAIL=$((FAIL+1)); echo "FAIL  30c  state=${ST}, want disconnected"; }

api POST "/v2/machines/${VM}/devices" "{\"type\":\"cdrom\",\"cdrom\":{\"image\":\"${ISO}\"}}"
row 31 201 "" "add cdrom to running VM"
CN=$(jget "device.name")
RR=$(jget "requires_restart"); [ "$RR" = "true" ] && { PASS=$((PASS+1)); echo "PASS  31b  requires_restart=true"; } || { FAIL=$((FAIL+1)); echo "FAIL  31b  requires_restart=${RR}"; }

api POST "/v2/machines/${VM}/devices" '{"type":"net","net":{"net_type":"shared"}}'
row 32 409 vm_running "add net to running VM"

api PATCH "/v2/machines/${VM}/devices/${HD}" '{"hdd":{"size_mb":512}}'
row 33 409 vm_running "resize running VM"

api POST "/v2/machines/${VM}/devices/${CN}/connect" ""
row 34 409 restart_required "connect cdrom added while running"

api DELETE "/v2/machines/${VM}/devices/${HN}" ""
row 35a 200 "" "delete hdd on running VM"
RR=$(jget "requires_restart"); [ "$RR" != "true" ] && { PASS=$((PASS+1)); echo "PASS  35b  no requires_restart on delete (E6)"; } || { FAIL=$((FAIL+1)); echo "FAIL  35b  requires_restart=${RR}, want absent/false"; }
check 35  "does the GUEST still see the disk until restart? — record"

api PATCH "/v2/machines/${VM}/devices/${NET}" '{"net":{"adapter_type":"rtl"}}'
row 36 200 "" "patch net adapter_type on running VM"
RR=$(jget "requires_restart"); [ "$RR" != "true" ] && { PASS=$((PASS+1)); echo "PASS  36b  no restart notice (prlctl silent)"; } || { FAIL=$((FAIL+1)); echo "FAIL  36b  requires_restart=${RR} — RECORD"; }
check 36  "did the guest NIC change live? — record"

echo
echo "== Extras (optional, close plan §11 gaps) =="
check 37  "restart ${VM}, then connect/disconnect a PRE-EXISTING cdrom with an ISO — record result (closes plan §11)"
check Ex1 "PATCH cdrom {'image': swap} is not supported yet (O15/E15) — try prlctl directly and report to experiments.md"
check Ex2 "enable/disable on net/cdrom/sound devices; usb --device-set; alloc-policy prealloc timing; resize with snapshot; restore snapshot after destroy_force"

echo
echo "================ RESULT: PASS=$PASS FAIL=$FAIL SKIP=$SKIP ================"
echo "Record every PASS/FAIL/CHECK line in .ai-agents/features/vm-devices-api-v2/tasks/09-qa-runbook.md,"
echo "plus: prlctl --version, the commit tested, and prlctl list -i --json before/after where noted."
exit $([ "$FAIL" = 0 ] && echo 0 || echo 1)
