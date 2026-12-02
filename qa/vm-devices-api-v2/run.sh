#!/usr/bin/env bash
# Runs qa-runbook.md (card 09 rows) against a real Parallels Desktop host.
#
#   ./run.sh                 all cases (S20 destructive pair excluded, R37 record-only)
#   ./run.sh S8 S9           only these cases
#   ./run.sh --list          list case ids
#   SKIP="S17" ./run.sh      leave cases out
#   RUN_S20=1 ./run.sh       also run S20 (detaches and re-attaches qa-1's boot disk)
#   QA_KEEP=1 ./run.sh       keep created devices/snapshots for inspection (default: clean up)
#
# Prerequisites (qa_setup verifies): running on the Parallels Desktop mac; host module on
# $HOST_API; throwaway clones $VM/$VM2; export ISO=<absolute .iso path>; TOK or ROOT_PASSWORD
# in developer/config/host.yaml; ORCH_HOST_ID + orchestrator for the O-cases.
# Exit code: 0 all pass, 1 any FAIL, 2 setup failed.

QA_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
source "$QA_DIR/lib.sh"

ALL="A0 S1 S2 S3 S4 S5 S6 S7 S8 S9 S10 S11 S12 S13 S14 S15 S16 S17 S18 S19 S20 S21 S22 R30 R31 R32 R33 R34 R35 R36 R37 O1 O3 O5 O8 O30 O32 D1 D2"

HDD128='{"type":"hdd","hdd":{"size_mb":128}}'

# ---------------------------------------------------------------- gate

case_A0() {
  case_begin A0 "the plumbing works: a plain read round-trips through API and prlctl"
  local code; code=$(d_list)
  ck "GET devices answers 200 (got $code)" '[ "$code" = 200 ]'
  ck "payload has the list shape" 'jq_has ".devices and .vm_state"'
  prl_hardware_dump "$VM" >"$QA_TMP/prlctl-$VM-hardware.json" 2>/dev/null
  ck "prlctl list -i --json also works" '[ -s "$QA_TMP/prlctl-$VM-hardware.json" ]'
  case_end
}

# ---------------------------------------------------------------- stopped VM (rows 1-22)

case_S1() {
  case_begin S1 "add hdd: 201, name assigned, boot_order appended, no restart notice"
  reset_devices; ensure_stopped "$VM" || return
  local code n boot; code=$(d_add "$HDD128")
  ck "201 (got $code)" '[ "$code" = 201 ]'
  n=$(jq_get '.device.name'); track "$n"
  ck "name assigned as hddN" 'echo "$n" | grep -qE "^hdd[0-9]+$"'
  boot=$(jq_get '.boot_order'); ck "boot_order exists and lists $n" 'echo "$boot" | grep -qw "$n"'
  ck "requires_restart is false on a stopped VM" '[ "$(jq_get .requires_restart)" = "false" ]'
  ck "vm_state stopped" '[ "$(jq_get .vm_state)" = "stopped" ]'
  ck "device carries image and size" 'jq_get .device.image | grep -q ".hdd" && [ "$(jq_get .device.size_mb)" = "128" ]'
  case_end
}

case_S2() {
  case_begin S2 "names are recycled (F2): freed slot reused by the next add"
  reset_devices; ensure_stopped "$VM" || return
  local n1 n2 n3
  d_add "$HDD128" >/dev/null; n1=$(jq_get .device.name)
  d_add "$HDD128" >/dev/null; n2=$(jq_get .device.name); track "$n1"; track "$n2"
  d_del "$n1" >/dev/null
  d_add "$HDD128" >/dev/null; n3=$(jq_get .device.name); track "$n3"
  ck "third add reused $n1 (got $n3)" '[ "$n3" = "$n1" ]'
  ck "response carries image (identity)" 'jq_get .device.image | grep -q ".hdd"'
  case_end
}

case_S3() {
  case_begin S3 "detach keeps the bundle and drops boot_order (F3)"
  reset_devices; ensure_stopped "$VM" || return
  local code n img
  d_add "$HDD128" >/dev/null; n=$(jq_get .device.name)
  code=$(d_del "$n")
  ck "200 (got $code)" '[ "$code" = 200 ]'
  ck "removed.image set" 'jq_get .removed.image | grep -q ".hdd"'
  ck "image_deleted is false" '[ "$(jq_get .removed.image_deleted)" = "false" ]'
  ck "boot_order no longer names $n" '! (jq_get .boot_order | grep -qw "$n")'
  img=$(jq_get .removed.image)
  ck "bundle still on disk: $img" '[ -e "$img" ]'
  note "path recorded: $img"
  case_end
}

case_S4() {
  case_begin S4 "re-attach an existing image: size recovered, appended to boot_order"
  reset_devices; ensure_stopped "$VM" || return
  local n img code
  d_add "$HDD128" >/dev/null; n=$(jq_get .device.name)
  d_del "$n" >/dev/null; img=$(jq_get .removed.image)
  code=$(d_add "$(jq -nc --arg i "$img" '{type:"hdd",hdd:{image:$i}}')")
  ck "201 (got $code)" '[ "$code" = 201 ]'
  track "$(jq_get .device.name)"
  ck "size recovered from the image" '[ "$(jq_get .device.size_mb)" = "128" ]'
  ck "appended to boot_order" 'jq_get .boot_order | grep -qw "$(jq_get .device.name)"'
  case_end
}

case_S5() {
  case_begin S5 "attaching the same image twice to $VM is refused (G5)"
  reset_devices; ensure_stopped "$VM" || return
  local n img code
  d_add "$HDD128" >/dev/null; n=$(jq_get .device.name); track "$n"
  img=$(jq_get .device.image)
  code=$(d_add "$(jq -nc --arg i "$img" '{type:"hdd",hdd:{image:$i}}')")
  ck "409 (got $code)" '[ "$code" = 409 ]'
  ck "slug image_in_use" 'slug_is image_in_use'
  case_end
}

case_S6() {
  case_begin S6 "cross-VM image guard: $VM2 cannot take an image $VM owns (the guard prlctl lacks, F6)"
  reset_devices; ensure_stopped "$VM" || return
  local img code
  d_add "$HDD128" >/dev/null; track "$(jq_get .device.name)"; img=$(jq_get .device.image)
  code=$(dv POST "/v2/machines/$VM2/devices" "$(jq -nc --arg i "$img" '{type:"hdd",hdd:{image:$i}}')" "$HOST_API" "$TOK_HOST")
  ck "409 (got $code)" '[ "$code" = 409 ]'
  ck "slug image_in_use" 'slug_is image_in_use'
  case_end
}

case_S7() {
  case_begin S7 "destroy removes the bundle (un-snapshotted)"
  reset_devices; ensure_stopped "$VM" || return
  local n img code
  d_add "$HDD128" >/dev/null; n=$(jq_get .device.name)
  img=$(jq_get .device.image)
  code=$(d_del "$n?image=destroy")
  ck "200 (got $code)" '[ "$code" = 200 ]'
  ck "image_deleted is true" '[ "$(jq_get .removed.image_deleted)" = "true" ]'
  ck "bundle gone from disk: $img" '[ ! -e "$img" ]'
  case_end
}


case_S8() {
  case_begin S8 "plain detach of a snapshot-referenced disk: 409 snapshot_in_use naming the snapshot (F5)"
  reset_devices; ensure_stopped "$VM" || return
  local code
  d_add "$HDD128" >/dev/null; local dev=$(jq_get .device.name)
  snap_take qa-snap-s8 >/dev/null
  code=$(d_del "$dev")
  ck "409 (got $code)" '[ "$code" = 409 ]'
  ck "slug snapshot_in_use" 'slug_is snapshot_in_use'
  ck "snapshot named in stack[0].description" 'jq_get .stack[0].description | grep -q qa-snap-s8'
  d_list >/dev/null
  ck "VM config unchanged — disk still attached" 'jq -r ".devices[]?.name" "$QA_LAST" | grep -qx "$dev"'
  snap_delete "$(snap_ids_by_name qa-snap-s8 | head -1)" >/dev/null
  d_del "$dev?image=destroy" >/dev/null
  case_end
}

case_S9() {
  case_begin S9 "destroy of a snapshot-referenced disk is refused too (E5)"
  reset_devices; ensure_stopped "$VM" || return
  local code d
  d_add "$HDD128" >/dev/null; d=$(jq_get .device.name)
  snap_take qa-snap-s9 >/dev/null
  code=$(d_del "$d?image=destroy")
  ck "409 (got $code)" '[ "$code" = 409 ]'
  ck "slug snapshot_in_use" 'slug_is snapshot_in_use'
  snap_delete "$(snap_ids_by_name qa-snap-s9 | head -1)" >/dev/null
  d_del "$d?image=destroy" >/dev/null
  case_end
}

case_S10() {
  case_begin S10 "destroy_force needs confirm, then deletes anyway and leaves the snapshot listed (F4)"
  reset_devices; ensure_stopped "$VM" || return
  local code d img
  d_add "$HDD128" >/dev/null; d=$(jq_get .device.name); img=$(jq_get .device.image)
  snap_take qa-snap-s10 >/dev/null
  code=$(d_del "$d?image=destroy_force")
  ck "without confirm: 400 (got $code)" '[ "$code" = 400 ]'
  ck "slug invalid_request" 'slug_is invalid_request'
  code=$(d_del "$d?image=destroy_force&confirm=$d")
  ck "with confirm: 200 (got $code)" '[ "$code" = 200 ]'
  ck "bundle deleted: $img" '[ ! -e "$img" ]'
  dv GET "/v1/machines/$VM/snapshots" >/dev/null
  ck "snapshot still listed after destroy_force" "snap_ids_by_name qa-snap-s10 | grep -q ."
  note "restorability of that snapshot is an Extra (plan §11) — try a revert manually"
  snap_delete "$(snap_ids_by_name qa-snap-s10 | head -1)" >/dev/null
  case_end
}

case_S11() {
  case_begin S11 "grow is accepted, shrink is refused (G6/F7)"
  reset_devices; ensure_stopped "$VM" || return
  local d code
  d_add "$HDD128" >/dev/null; d=$(jq_get .device.name); track "$d"
  code=$(d_patch "$d" '{"hdd":{"size_mb":256}}')
  ck "grow 200 (got $code)" '[ "$code" = 200 ]'
  ck "device reports 256" '[ "$(jq_get .device.size_mb)" = "256" ]'
  code=$(d_patch "$d" '{"hdd":{"size_mb":64}}')
  ck "shrink 400 (got $code)" '[ "$code" = 400 ]'
  ck "slug invalid_request" 'slug_is invalid_request'
  ck "message says shrinking" 'jq_get .message | grep -qi shrink'
  case_end
}

case_S12() {
  case_begin S12 "enable/disable round-trips through GET"
  reset_devices; ensure_stopped "$VM" || return
  local d code
  d_add "$HDD128" >/dev/null; d=$(jq_get .device.name); track "$d"
  code=$(d_patch "$d" '{"enabled":false}')
  ck "disable 200 (got $code)" '[ "$code" = 200 ]'
  d_get "$d" >/dev/null
  ck "GET shows enabled=false" '[ "$(jq_get .enabled)" = "false" ]'
  code=$(d_patch "$d" '{"enabled":true}')
  ck "enable 200 (got $code)" '[ "$code" = 200 ]'
  d_get "$d" >/dev/null
  ck "GET shows enabled=true" '[ "$(jq_get .enabled)" = "true" ]'
  case_end
}

case_S13() {
  case_begin S13 "net add, patch net_type/adapter_type, read-back mapping (F11), MAC preserved"
  reset_devices; ensure_stopped "$VM" || return
  local net mac code
  code=$(d_add '{"type":"net","net":{"net_type":"shared"}}')
  ck "add 201 (got $code)" '[ "$code" = 201 ]'
  net=$(jq_get .device.name); mac=$(jq_get .device.mac)
  code=$(d_patch "$net" '{"net":{"net_type":"host_only"}}')
  ck "patch net_type 200 (got $code)" '[ "$code" = 200 ]'
  code=$(d_patch "$net" '{"net":{"adapter_type":"e1000"}}')
  ck "patch adapter_type 200 (got $code)" '[ "$code" = 200 ]'
  d_get "$net" >/dev/null
  ck "read-back says host_only (prlctl 'host' mapped)" '[ "$(jq_get .net_type)" = "host_only" ]'
  ck "read-back says e1000" '[ "$(jq_get .adapter_type)" = "e1000" ]'
  ck "MAC unchanged" '[ "$(jq_get .mac)" = "$mac" ]'
  d_del "$net" >/dev/null
  case_end
}

case_S14() {
  case_begin S14 "net without net_type: 400 from OUR validation"
  reset_devices; ensure_stopped "$VM" || return
  local code; code=$(d_add '{"type":"net","net":{"adapter_type":"virtio"}}')
  ck "400 (got $code)" '[ "$code" = 400 ]'
  ck "slug invalid_request" 'slug_is invalid_request'
  ck "message is ours (names net_type)" 'jq_get .message | grep -q net_type'
  case_end
}

case_S15() {
  case_begin S15 "cdrom needs image; with ISO it lands appended to boot_order"
  reset_devices; ensure_stopped "$VM" || return
  local code c
  code=$(d_add '{"type":"cdrom","cdrom":{}}')
  ck "without image: 400 (got $code)" '[ "$code" = 400 ]'
  code=$(d_add "$(jq -nc --arg i "$ISO" '{type:"cdrom",cdrom:{image:$i}}')")
  ck "with ISO: 201 (got $code)" '[ "$code" = 201 ]'
  c=$(jq_get .device.name)
  ck "name is cdromN" 'echo "$c" | grep -qE "^cdrom[0-9]+$"'
  ck "appended to boot_order" 'jq_get .boot_order | grep -qw "$c"'
  d_del "$c" >/dev/null
  case_end
}

case_S16() {
  case_begin S16 "serial add/patch/remove; serial visible in GET (card 03 Hardware)"
  reset_devices; ensure_stopped "$VM" || return
  local s code
  code=$(d_add '{"type":"serial","serial":{"output":"/tmp/qa-serial.log"}}')
  ck "add 201 (got $code)" '[ "$code" = 201 ]'
  s=$(jq_get .device.name)
  ck "name is serialN" 'echo "$s" | grep -qE "^serial[0-9]+$"'
  d_list >/dev/null
  ck "serial appears in GET devices" 'jq -r ".devices[]?.name" "$QA_LAST" | grep -qx "$s"'
  code=$(d_patch "$s" '{"serial":{"output":"/tmp/qa-serial2.log"}}')
  ck "patch output 200 (got $code)" '[ "$code" = 200 ]'
  code=$(d_del "$s")
  ck "remove 200 (got $code)" '[ "$code" = 200 ]'
  case_end
}

case_S17() {
  case_begin S17 "sound and usb are singletons (409), removable and re-addable (F9)"
  reset_devices; ensure_stopped "$VM" || return
  local code
  d_add '{"type":"sound","sound":{}}' >/dev/null
  code=$(d_add '{"type":"sound","sound":{}}')
  ck "second sound: 409 already_exists (got $code)" '[ "$code" = 409 ] && slug_is already_exists'
  d_add '{"type":"usb"}' >/dev/null
  code=$(d_add '{"type":"usb"}')
  ck "second usb: 409 already_exists (got $code)" '[ "$code" = 409 ] && slug_is already_exists'
  d_del "sound0" >/dev/null
  code=$(d_add '{"type":"sound","sound":{}}')
  ck "re-add sound after remove: 201 (got $code)" '[ "$code" = 201 ]'
  case_end
}

case_S18() {
  case_begin S18 "unknown device is 404 not_found (G2)"
  reset_devices; ensure_stopped "$VM" || return
  local code; code=$(d_del "nosuch")
  ck "404 (got $code)" '[ "$code" = 404 ]'
  ck "slug not_found" 'slug_is not_found'
  case_end
}

case_S19() {
  case_begin S19 "fdd and parallel are not offered (F9)"
  reset_devices; ensure_stopped "$VM" || return
  local code
  code=$(d_add '{"type":"fdd"}')
  ck "fdd: 400 (got $code)" '[ "$code" = 400 ]'
  code=$(d_add '{"type":"parallel"}')
  ck "parallel: 400 (got $code)" '[ "$code" = 400 ]'
  case_end
}

case_S20() {
  case_begin S20 "boot disk round trip: detach warns, re-attach lands LAST in boot order (F8)"
  if [ "${RUN_S20:-0}" != 1 ]; then case_skip "destructive (detaches $VM's hdd0) — run with RUN_S20=1"; case_end; return; fi
  reset_devices; ensure_stopped "$VM" || return
  local code img
  code=$(d_del "hdd0")
  ck "detach hdd0: 200 (got $code)" '[ "$code" = 200 ]'
  ck "a warning is present" 'jq -e ".warnings | length > 0" "$QA_LAST" >/dev/null 2>&1'
  img=$(jq_get .removed.image)
  ck "image recorded: $img" '[ -n "$img" ]'
  code=$(d_add "$(jq -nc --arg i "$img" '{type:"hdd",hdd:{image:$i}}')")
  ck "re-attach 201 (got $code)" '[ "$code" = 201 ]'
  local newn; newn=$(jq_get .device.name)
  ck "$newn is LAST in boot_order" 'echo "$(jq_get .boot_order)" | grep -qE "(^| )$newn$"'
  note "the OS disk is now a re-attached one at the end of boot order — check the VM boots"
  case_end
}

case_S21() {
  case_begin S21 "disk_type expand reads back as expand (mapper, plan §11)"
  reset_devices; ensure_stopped "$VM" || return
  d_add '{"type":"hdd","hdd":{"size_mb":128,"disk_type":"expand"}}' >/dev/null
  local n; n=$(jq_get .device.name); track "$n"
  ck "add answered 201 with $n" '[ -n "$n" ]'
  ck "device.disk_type is expand" '[ "$(jq_get .device.disk_type)" = "expand" ]'
  d_get "$n" >/dev/null
  ck "GET also says expand (not 'expanded')" '[ "$(jq_get .disk_type)" = "expand" ]'
  case_end
}

case_S22() {
  case_begin S22 "bridged read-back — RECORD the real value (plan §11)"
  reset_devices; ensure_stopped "$VM" || return
  local net code
  code=$(d_add '{"type":"net","net":{"net_type":"bridged"}}')
  ck "add 201 (got $code)" '[ "$code" = 201 ]'
  net=$(jq_get .device.name)
  d_get "$net" >/dev/null
  note "bridged read-back verbatim: net_type=$(jq_get .net_type)"
  ck "GET says bridged" '[ "$(jq_get .net_type)" = "bridged" ]'
  d_del "$net" >/dev/null
  case_end
}

# ---------------------------------------------------------------- running VM (rows 30-37)

case_R30() {
  case_begin R30 "add hdd on a running VM: 201, requires_restart, disconnected (F10)"
  ensure_running "$VM" || return
  reset_devices
  local code n
  code=$(d_add "$HDD128")
  ck "201 (got $code)" '[ "$code" = 201 ]'
  ck "requires_restart true" '[ "$(jq_get .requires_restart)" = "true" ]'
  ck "prlctl notice in warnings" 'jq -e ".warnings | length > 0" "$QA_LAST" >/dev/null 2>&1'
  ck "vm_state running" '[ "$(jq_get .vm_state)" = "running" ]'
  n=$(jq_get .device.name); track "$n"
  d_get "$n" >/dev/null
  ck "the new device reads as disconnected" '[ "$(jq_get .state)" = "disconnected" ]'
  case_end
}

case_R31() {
  case_begin R31 "add cdrom on a running VM: same restart story"
  ensure_running "$VM" || return
  local code c
  code=$(d_add "$(jq -nc --arg i "$ISO" '{type:"cdrom",cdrom:{image:$i}}')")
  ck "201 (got $code)" '[ "$code" = 201 ]'
  ck "requires_restart true" '[ "$(jq_get .requires_restart)" = "true" ]'
  c=$(jq_get .device.name); track "$c"
  d_get "$c" >/dev/null
  ck "new cdrom disconnected" '[ "$(jq_get .state)" = "disconnected" ]'
  R_CDROM=$c; export R_CDROM
  case_end
}

case_R32() {
  case_begin R32 "add net on a running VM: 409 vm_running"
  ensure_running "$VM" || return
  local code; code=$(d_add '{"type":"net","net":{"net_type":"shared"}}')
  ck "409 (got $code)" '[ "$code" = 409 ]'
  ck "slug vm_running" 'slug_is vm_running'
  case_end
}

case_R33() {
  case_begin R33 "resize on a running VM: 409 vm_running before prlctl (G7)"
  ensure_running "$VM" || return
  local d code
  d_add "$HDD128" >/dev/null; d=$(jq_get .device.name)   # added while running is fine; the resize must be refused
  code=$(d_patch "$d" '{"hdd":{"size_mb":256}}')
  ck "409 (got $code)" '[ "$code" = 409 ]'
  ck "slug vm_running" 'slug_is vm_running'
  ck "message names the stopped requirement" 'jq_get .message | grep -qi stop'
  d_del "$d?image=destroy" >/dev/null
  case_end
}

case_R34() {
  case_begin R34 "connect of the cdrom added while running: 409 restart_required (E12)"
  ensure_running "$VM" || return
  local c code
  c=${R_CDROM:-}
  if [ -z "$c" ]; then
    d_add "$(jq -nc --arg i "$ISO" '{type:"cdrom",cdrom:{image:$i}}')" >/dev/null; c=$(jq_get .device.name); track "$c"
  fi
  code=$(dv POST "/v2/machines/$VM/devices/$c/connect")
  ck "409 (got $code)" '[ "$code" = 409 ]'
  ck "slug restart_required" 'slug_is restart_required'
  d_del "$c" >/dev/null
  case_end
}

case_R35() {
  case_begin R35 "delete hdd/cdrom on a running VM: accepted without restart notice (E6)"
  ensure_running "$VM" || return
  local d code
  d_add "$HDD128" >/dev/null; d=$(jq_get .device.name)
  code=$(d_del "$d")
  ck "hdd delete 200 (got $code)" '[ "$code" = 200 ]'
  ck "no requires_restart" '[ "$(jq_get .requires_restart)" != "true" ]'
  note "guest visibility until restart is NOT verifiable from here — record by eye if the guest is open"
  case_end
}

case_R36() {
  case_begin R36 "patch net adapter on a running VM: accepted, no restart notice"
  # a NIC cannot be added on a running VM (R32) and reset_devices removes net0,
  # so add one while stopped, then start the VM
  ensure_stopped "$VM" || return
  local net code
  d_add '{"type":"net","net":{"net_type":"shared"}}' >/dev/null; net=$(jq_get .device.name); track "$net"
  ensure_running "$VM" || return
  code=$(d_patch "$net" '{"net":{"adapter_type":"e1000"}}')
  ck "200 (got $code)" '[ "$code" = 200 ]'
  # prlctl prints its restart notice for ANY set while the VM has pending restart-only
  # changes, so "no notice" is only expected on a clean VM. The contract (F10) is that
  # requires_restart mirrors the notice exactly: never synthesised, never dropped.
  ck "requires_restart mirrors prlctl's notice" 'jq_has "(.requires_restart // false) == ((.warnings // []) | any(contains(\"take effect after you restart\")))"'
  jq_has '.requires_restart == true' && note "prlctl printed a restart notice (VM has pending restart-only changes) — expected only after R30/R31"
  note "live NIC change inside the guest is NOT verified — record if observed"
  d_del "$net" >/dev/null
  case_end
}

case_R37() {
  case_begin R37 "connect/disconnect on a LIVE device (plan §11 gap)"
  if [ "${QA_LIVE_CONNECT:-0}" != 1 ]; then
    case_skip "needs a restarted VM and a pre-existing cdrom — set QA_LIVE_CONNECT=1 to run (restarts $VM)"
    case_end; return
  fi
  prlctl restart "$VM" >/dev/null 2>&1; wait_state "$VM" running 90 || return
  local c code1 code2
  d_add "$(jq -nc --arg i "$ISO" '{type:"cdrom",cdrom:{image:$i}}')" >/dev/null
  prlctl restart "$VM" >/dev/null 2>&1; wait_state "$VM" running 90 || return
  d_list >/dev/null   # the LIVE cdrom of the restarted VM — not the add response
  c=$(jq -r '.devices[]|select(.type=="cdrom")|.name' "$QA_LAST" | tail -1)
  code1=$(dv POST "/v2/machines/$VM/devices/$c/disconnect")
  code2=$(dv POST "/v2/machines/$VM/devices/$c/connect")
  note "live disconnect->$code1 reconnect->$code2 — RECORD these two numbers in the card (this closes the §11 gap)"
  case_end
}

# ---------------------------------------------------------------- orchestrator (both families)

# orch_families emits the two family prefixes.
orch_families() {
  echo "/v2/orchestrator/machines/$VM"
  echo "/v2/orchestrator/hosts/$ORCH_HOST_ID/machines/$VM"
}

require_orch() { [ -n "$TOK_ORCH" ] || { case_skip "no orchestrator (set ORCH_HOST_ID and have the host registered)"; case_end; return 1; }; return 0; }

case_O1() {
  case_begin O1 "add hdd through both orchestrator families: same 201 and body as the host"
  require_orch || return
  ensure_stopped "$VM" || return; reset_devices
  local fam code n
  for fam in $(orch_families); do
    code=$(dv POST "$fam/devices" "$HDD128" "$ORCH_API" "$TOK_ORCH")
    ck "$fam: 201 (got $code)" '[ "$code" = 201 ]'
    n=$(jq_get .device.name)
    ck "$fam: device.name assigned, operation=add" 'echo "$n" | grep -qE "^hdd[0-9]+$" && [ "$(jq_get .operation)" = "add" ]'
  done
  case_end
}

case_O3() {
  case_begin O3 "detach through both families: removed.image/image_deleted forwarded (row 3)"
  require_orch || return
  ensure_stopped "$VM" || return; reset_devices
  local fam code n img
  for fam in $(orch_families); do
    dv POST "$fam/devices" "$HDD128" "$ORCH_API" "$TOK_ORCH" >/dev/null; n=$(jq_get .device.name)
    code=$(dv DELETE "$fam/devices/$n" "" "$ORCH_API" "$TOK_ORCH")
    ck "$fam: 200 (got $code)" '[ "$code" = 200 ]'
    img=$(jq_get .removed.image)
    ck "$fam: removed.image set, image_deleted=false" '[ -n "$img" ] && [ "$(jq_get .removed.image_deleted)" = "false" ]'
    ck "$fam: bundle still on disk" '[ -e "$img" ]'
  done
  case_end
}

case_O5() {
  case_begin O5 "image_in_use through both families keeps slug and message (row 5)"
  require_orch || return
  ensure_stopped "$VM" || return; reset_devices
  local fam code img
  for fam in $(orch_families); do
    dv POST "$fam/devices" "$HDD128" "$ORCH_API" "$TOK_ORCH" >/dev/null; track "$(jq_get .device.name)"
    img=$(jq_get .device.image)
    code=$(dv POST "$fam/devices" "$(jq -nc --arg i "$img" '{type:"hdd",hdd:{image:$i}}')" "$ORCH_API" "$TOK_ORCH")
    ck "$fam: 409 (got $code)" '[ "$code" = 409 ]'
    ck "$fam: slug image_in_use" 'slug_is image_in_use'
  done
  case_end
}

case_O8() {
  case_begin O8 "snapshot_in_use through both families keeps slug AND names (row 8)"
  require_orch || return
  ensure_stopped "$VM" || return
  local fam code d
  for fam in $(orch_families); do
    reset_devices
    dv POST "$fam/devices" "$HDD128" "$ORCH_API" "$TOK_ORCH" >/dev/null; d=$(jq_get .device.name)
    snap_take qa-snap-o8 >/dev/null
    code=$(dv DELETE "$fam/devices/$d" "" "$ORCH_API" "$TOK_ORCH")
    ck "$fam: 409 (got $code)" '[ "$code" = 409 ]'
    ck "$fam: slug snapshot_in_use" 'slug_is snapshot_in_use'
    ck "$fam: snapshot name survived forwarding" 'jq_get .stack[0].description | grep -q qa-snap-o8'
    dv DELETE "$fam/devices/$d?image=destroy_force&confirm=$d" "" "$ORCH_API" "$TOK_ORCH" >/dev/null
    snap_delete "$(snap_ids_by_name qa-snap-o8 | head -1)" >/dev/null
  done
  case_end
}

case_O30() {
  case_begin O30 "requires_restart survives forwarding on a running VM (row 30)"
  require_orch || return
  ensure_running "$VM" || return; reset_devices
  local fam code
  for fam in $(orch_families); do
    code=$(dv POST "$fam/devices" "$HDD128" "$ORCH_API" "$TOK_ORCH")
    ck "$fam: 201 (got $code)" '[ "$code" = 201 ]'
    ck "$fam: requires_restart=true forwarded" '[ "$(jq_get .requires_restart)" = "true" ]'
    dv DELETE "$fam/devices/$(jq_get .device.name)" "" "$ORCH_API" "$TOK_ORCH" >/dev/null
  done
  case_end
}

case_O32() {
  case_begin O32 "vm_running 409 forwarded with its slug (row 32)"
  require_orch || return
  ensure_running "$VM" || return
  local fam code
  for fam in $(orch_families); do
    code=$(dv POST "$fam/devices" '{"type":"net","net":{"net_type":"shared"}}' "$ORCH_API" "$TOK_ORCH")
    ck "$fam: 409 (got $code)" '[ "$code" = 409 ]'
    ck "$fam: slug vm_running" 'slug_is vm_running'
  done
  case_end
}

# ---------------------------------------------------------------- docs (D1/D2; D3/D4 are human sign-off)

case_D1() {
  case_begin D1 "generated reference includes the v2 routes (card 08 §B)"
  local src="$REPO_ROOT/src/docs" ref="$REPO_ROOT/docs/docs/devops/restapi/reference" pm="$REPO_ROOT/docs/Parallels_Desktop_API.postman_collection.json"
  ck "swagger.json lists host device paths" 'grep -q "\"/v2/machines/{id}/devices\"" "$src/swagger.json"'
  ck "swagger.json lists both orchestrator families" 'grep -q "\"/v2/orchestrator/machines/{id}/devices\"" "$src/swagger.json" && grep -q "\"/v2/orchestrator/hosts/{id}/machines/{vmId}/devices\"" "$src/swagger.json"'
  ck "v1 /set entry still present (v1 unchanged)" 'grep -q "\"/v1/machines/{id}/set\"" "$src/swagger.json"'
  ck "machines reference lists the v2 devices routes" 'grep -q "anchor: /v2/machines/{id}/devices" "$ref/machines/index.md"'
  ck "orchestrator reference lists the v2 mirrors" 'grep -q "anchor: /v2/orchestrator" "$ref/orchestrator/index.md"'
  ck "postman collection contains v2 requests" 'grep -q "\"devices\"" "$pm" && grep -q "\"v2\"" "$pm"'
  case_end
}

case_D2() {
  case_begin D2 "the guide pages build (Jekyll)"
  if ! command -v bundle >/dev/null 2>&1 || ! ( cd "$REPO_ROOT/docs" && bundle exec jekyll --version ) >/dev/null 2>&1; then
    case_skip "no Ruby/Jekyll toolchain here — run 'make build-docs' + 'make serve-docs' where the docs site builds (check menu, links, tables)"
    case_end; return
  fi
  local out rc; out=$( cd "$REPO_ROOT/docs" && bundle exec jekyll build 2>&1 ); rc=$?
  ck "jekyll build succeeds (rc=$rc)" '[ "$rc" = 0 ] && ! echo "$out" | grep -qi "liquid error"'
  ck "menu renders VM Devices" 'grep -rq "VM Devices" "$REPO_ROOT/docs/_site" 2>/dev/null'
  ck "all 7 guide pages built" '[ "$(ls "$REPO_ROOT/docs/_site/docs/devops/vm-devices" 2>/dev/null | wc -l | tr -d " ")" -ge 7 ]'
  case_end
}

# ---------------------------------------------------------------- runner

main() {
  local sel="" c
  case "${1:-}" in
    --list) echo $ALL; return 0 ;;
    -h|--help) sed -n '2,15p' "${BASH_SOURCE[0]}"; return 0 ;;
  esac
  if [ $# -gt 0 ]; then sel="$*"; else
    for c in $ALL; do [ "$c" = S20 ] && [ "${RUN_S20:-0}" != 1 ] && continue; sel="$sel $c"; done
  fi

  log "cases: $sel"
  qa_setup || return 2
  trap qa_cleanup EXIT

  for c in $sel; do
    case " $ALL " in *" $c "*) ;; *) log "unknown case: $c"; continue ;; esac
    case " ${SKIP:-} " in *" $c "*) log "(skipping $c per SKIP)"; continue ;; esac
    log ""; log ">>> case $c"
    "case_$c"
    if [ "$c" = A0 ] && [ "$CASE_FAIL" = 1 ] && [ "${QA_CONTINUE:-0}" != 1 ]; then
      log ""; log "A0 failed: nothing after it means anything until a plain read works. Stopping (QA_CONTINUE=1 to run on anyway)."
      break
    fi
  done
  report
}

main "$@"
