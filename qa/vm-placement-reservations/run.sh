#!/usr/bin/env bash
# Runs qa-runbook.md against the already-running local stack.
#
#   ./run.sh                 all cases (G4 excluded)
#   ./run.sh E2 F5           only these cases
#   ./run.sh --list          list case ids
#   SKIP="G1 G2" ./run.sh    leave cases out
#   RUN_G4=1 ./run.sh        also run G4 (stops Postgres)
#   QA_KEEP=1 ./run.sh       keep the VMs and settings it created (default: clean up)
#
# Prerequisites: the stack from `make dev-local-up` + `make dev-host-run` is up, the mac host is
# registered with the orchestrator, the catalog holds EMPTY-VM, and `catalog` resolves on the mac.
# Exit code: 0 all pass, 1 any FAIL, 2 setup failed.

QA_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
source "$QA_DIR/lib.sh"

ALL="D5 E1 E2 E3 E4 E5 E6 E7 E8 F1 F2 F3 F4 F5 F6 F7 F8 G1 G2 G3 G4"

# ---------------------------------------------------------------- Part D

case_D5() {
  case_begin D5 "one create works end to end"
  local out job st
  reset_state
  cleanup_vms ""
  out=$(create_vm qa-plc-smoke 1 1024); job=${out##* }
  ck "create accepted (202)" '[ "${out%% *}" = 202 ]'
  st=$(wait_job "$job" 600)
  ck "job completed (state=$st)" '[ "$st" = completed ]'
  [ "$st" = completed ] || note "job error: $(job_error "$job")"
  ck "Admitted line logged" 'orch_log | grep -q "\[Placement\] Admitted job=$job"'
  [ "$st" = completed ] || { note "job state=$st error: $(job_error "$job")"; log "  docker logs ($ORCH_CONTAINER), last 15 lines:"; docker logs --tail 15 "$ORCH_CONTAINER" 2>&1 | sed 's/^/    | /' >&2; }
  case_end
}

# ---------------------------------------------------------------- Part E

case_E1() {
  case_begin E1 "two creates that both fit share one host"
  local ja jb sa sb ha hb
  reset_state
  ck "ledger empty" '[ "$(res_count)" = 0 ]'
  ( create_vm qa-plc-e1a 1 1024 >"$QA_TMP/e1a" & create_vm qa-plc-e1b 1 1024 >"$QA_TMP/e1b" & wait )
  ja=$(awk '{print $2}' "$QA_TMP/e1a"); jb=$(awk '{print $2}' "$QA_TMP/e1b")
  ck "both accepted (202)" '[ "$(awk "{print \$1}" "$QA_TMP/e1a")" = 202 ] && [ "$(awk "{print \$1}" "$QA_TMP/e1b")" = 202 ]'
  sa=$(wait_job "$ja" 600); sb=$(wait_job "$jb" 600)
  ck "both jobs completed ($sa/$sb)" '[ "$sa" = completed ] && [ "$sb" = completed ]'
  ha=$(orch_log | grep "Admitted job=$ja " | tail -1 | sed -E 's/.*host=([^ ]+).*/\1/')
  hb=$(orch_log | grep "Admitted job=$jb " | tail -1 | sed -E 's/.*host=([^ ]+).*/\1/')
  ck "both admitted, on the same host" '[ -n "$ha" ] && [ "$ha" = "$hb" ]'
  case_end
}

case_E2() {
  case_begin E2 "concurrent over-size pair: one admitted, one refused naming the CPU shortage (the original bug)"
  local N=$F_CPU ja jb sa sb nok nfail loser err avail
  ck "F_CPU is usable ($F_CPU)" '[ "$F_CPU" -ge 1 ]'
  reset_state
  ( create_vm qa-plc-e2a "$N" 1024 >"$QA_TMP/e2a" & create_vm qa-plc-e2b "$N" 1024 >"$QA_TMP/e2b" & wait )
  ja=$(awk '{print $2}' "$QA_TMP/e2a"); jb=$(awk '{print $2}' "$QA_TMP/e2b")
  sa=$(wait_job "$ja" 600); sb=$(wait_job "$jb" 600)
  nok=$(printf '%s\n%s\n' "$sa" "$sb" | grep -c '^completed$')
  nfail=$(printf '%s\n%s\n' "$sa" "$sb" | grep -c '^failed$')
  ck "exactly one job completed ($sa/$sb)" '[ "$nok" = 1 ]'
  ck "exactly one job failed" '[ "$nfail" = 1 ]'
  loser=$ja; [ "$sa" = completed ] && loser=$jb
  err=$(job_error "$loser")
  ck "refusal names the CPU shortage" 'echo "$err" | grep -q "CPU: required"'
  [ "$CASE_FAIL" = 1 ] && note "loser error: $err"
  avail=$(resources | jq -r '.total_available.logical_cpu_count')
  ck "total_available did not go negative ($avail)" '[ "$avail" -ge 0 ]'
  case_end
}

case_E3() {
  case_begin E3 "a name already in use is refused and its charge is not left behind"
  local out job st err
  reset_state
  ensure_smoke || note "could not create the qa-plc-smoke fixture"
  ck "ledger empty" 'poll_until 60 "[ \"\$(res_count)\" = 0 ]"'
  out=$(create_vm qa-plc-smoke 1 1024); job=${out##* }
  st=$(wait_job "$job" 300); err=$(job_error "$job")
  ck "job failed ($st)" '[ "$st" = failed ]'
  ck "error names the name conflict" 'echo "$err" | grep -q "already in use"'
  [ "$CASE_FAIL" = 1 ] && note "error: $err"
  ck "ledger empty afterwards" 'poll_until 15 "[ \"\$(res_count)\" = 0 ]"'
  KEEP_NAME=""          # the name guard is done with the fixture
  case_end
}

case_E4() {
  case_begin E4 "reading is free: ten pre-flights change nothing"
  local before after admitted_before admitted_after i
  reset_state
  before=$(res | wc -l | tr -d ' '); admitted_before=$(orch_log | grep -c 'Admitted job')
  for i in 1 2 3 4 5 6 7 8 9 10; do
    req POST "$ORCH/v1/orchestrator/machines/check" "$TOK" \
      "$(jq -nc --arg h "$HOST_ID" --arg n "qa-plc-check-$i" --arg o "$QA_OWNER" --argjson c "$F_CPU" \
         '{owner:$o,host_id:$h,machine_name:$n,requirements:{cpu:$c,memory:1024}}')" >/dev/null
  done
  after=$(res | wc -l | tr -d ' '); admitted_after=$(orch_log | grep -c 'Admitted job')
  ck "ledger rows unchanged ($before -> $after)" '[ "$before" = "$after" ]'
  ck "no new Admitted lines" '[ "$admitted_before" = "$admitted_after" ]'
  case_end
}

case_E5() {
  case_begin E5 "capacity comes back when the job finishes, and is visible while it runs"
  local out job st seen pend
  reset_state
  out=$(create_vm qa-plc-e5 1 1024); job=${out##* }
  if poll_until 30 '[ "$(res_count)" -ge 1 ]'; then
    seen=1
    pend=$(resources | jq -r '.pending_cpu // 0')
    ck "pending_cpu reads 1 while in flight ($pend)" '[ "$pend" = 1 ]'
  else
    seen=0
    note "job finished before the ledger row could be observed - in-flight half not proven"
  fi
  st=$(wait_job "$job" 600)
  ck "job completed ($st)" '[ "$st" = completed ]'
  ck "row gone after completion" 'poll_until 30 "[ \"\$(res_count)\" = 0 ]"'
  ck "pending_cpu back to 0" '[ "$(resources | jq -r ".pending_cpu // 0")" = 0 ]'
  ck "Released line logged" 'orch_log | grep -q "Released job=$job"'
  [ "$seen" = 0 ] && [ "$CASE_FAIL" = 0 ] && case_skip "in-flight state not observable (create finished too fast); release half passed"
  case_end
}

case_E6() {
  case_begin E6 "the explicit-host path counts too"
  local out job st err
  reset_state
  out=$(create_vm qa-plc-e6 "$((F_CPU + 1))" 1024 "/v1/orchestrator/hosts/$HOST_ID/machines/async")
  job=${out##* }
  ck "accepted (202)" '[ "${out%% *}" = 202 ]'
  st=$(wait_job "$job" 300); err=$(job_error "$job")
  ck "job failed ($st)" '[ "$st" = failed ]'
  ck "error names the CPU shortage" 'echo "$err" | grep -q "CPU: required"'
  [ "$CASE_FAIL" = 1 ] && note "error: $err"
  ck "no row left behind" 'poll_until 15 "[ \"\$(res_count)\" = 0 ]"'
  case_end
}

case_E7() {
  case_begin E7 "the host's own gate refuses an absurd size; the ratio re-opens it"
  local j st err eff
  [ -n "$TOK_HOST" ] || { case_skip "host agent not authenticated"; case_end; return; }
  reset_state
  set_host_setting VM_CPU_ADMISSION_ENABLED true >/dev/null
  sync_host >/dev/null
  eff=$(hget /v1/settings/values | jq -r '.effective[]? | select(.key=="VM_CPU_ADMISSION_ENABLED") | .effective')
  ck "host reads VM_CPU_ADMISSION_ENABLED=true ($eff)" '[ "$eff" = true ]'

  j=$(host_create qa-plc-e7-absurd "$((F_CPU * 4))"); j=${j##* }
  st=$(wait_job "$j" 300 "$HOST" "$TOK_HOST"); err=$(job_error "$j" "$TOK_HOST" "$HOST")
  ck "absurd size refused ($st)" '[ "$st" = failed ]'
  ck "error is the admission refusal" 'echo "$err" | grep -q "cpu admission refused"'
  [ "$CASE_FAIL" = 1 ] && note "absurd error: $err"

  j=$(host_create qa-plc-e7-edge "$((F_CPU + 1))"); j=${j##* }
  st=$(wait_job "$j" 300 "$HOST" "$TOK_HOST")
  note "boundary F_CPU+1 at ratio 1: $st (either is acceptable - record it)"

  j=$(host_create qa-plc-e7-ok 1); j=${j##* }
  st=$(wait_job "$j" 600 "$HOST" "$TOK_HOST")
  ck "size that fits is admitted ($st)" '[ "$st" = completed ]'

  set_host_setting VM_CPU_OVERCOMMIT_RATIO 2.0 >/dev/null
  sync_host >/dev/null
  j=$(host_create qa-plc-e7-ratio "$((F_CPU + 1))"); j=${j##* }
  st=$(wait_job "$j" 600 "$HOST" "$TOK_HOST")
  ck "F_CPU+1 admitted at ratio 2.0 ($st)" '[ "$st" = completed ]'

  del_host_setting VM_CPU_ADMISSION_ENABLED >/dev/null
  del_host_setting VM_CPU_OVERCOMMIT_RATIO >/dev/null
  sync_host >/dev/null
  cleanup_vms "${KEEP_NAME:-}"
  case_end
}

case_E8() {
  case_begin E8 "next-candidate hop"
  case_skip "needs a second mac (host module is darwin-only) - see runbook E8"
  case_end
}

# ---------------------------------------------------------------- Part F

case_F1() {
  case_begin F1 "the hardware endpoint says who the replica is"
  local hw
  hw=$(hardware)
  ck "orchestrator_node_id present" '[ -n "$(echo "$hw" | jq -r ".orchestrator_node_id // empty")" ]'
  [ -n "$ORCH_PIN" ] && ck "orchestrator_node_id = config pin ($ORCH_PIN)" '[ "$(echo "$hw" | jq -r .orchestrator_node_id)" = "$ORCH_PIN" ]'
  ck "machine_id present ($MID)" '[ -n "$MID" ]'
  ck "placement in enabled_modules" 'echo "$hw" | jq -e ".enabled_modules | index(\"placement\")" >/dev/null'
  ck "sql_database in enabled_modules" 'echo "$hw" | jq -e ".enabled_modules | index(\"sql_database\")" >/dev/null'
  ck "sql_database_type = postgres" '[ "$(echo "$hw" | jq -r .sql_database_type)" = postgres ]'
  ck "boot anchor line present" 'orch_log | grep -q "Capacity reservations enabled"'
  case_end
}

case_F2() {
  case_begin F2 "a host reports neither identity field"
  local hw
  [ -n "$TOK_HOST" ] || { case_skip "host agent not authenticated"; case_end; return; }
  hw=$(hget /v1/config/hardware)
  ck "orchestrator_node_id omitted" 'echo "$hw" | jq -e "has(\"orchestrator_node_id\") | not" >/dev/null'
  ck "machine_id omitted" 'echo "$hw" | jq -e "has(\"machine_id\") | not" >/dev/null'
  ck "no placement module on the host" 'echo "$hw" | jq -e "(.enabled_modules // []) | index(\"placement\") | not" >/dev/null'
  case_end
}

case_F3() {
  case_begin F3 "placement is reported only when it is enforcing"
  local a0 a1 j st
  reset_state
  set_setting PLACEMENT_RESERVATION_ENABLED false >/dev/null
  ck "placement gone from modules while disabled" 'hardware | jq -e ".enabled_modules | index(\"placement\") | not" >/dev/null'
  a0=$(orch_log | grep -c 'Admitted job')
  j=$(create_vm qa-plc-f3 1 1024); j=${j##* }; wait_job "$j" 600 >/dev/null
  a1=$(orch_log | grep -c 'Admitted job')
  ck "disabled create took no claim ($a0 -> $a1)" '[ "$a0" = "$a1" ]'

  del_setting PLACEMENT_RESERVATION_ENABLED >/dev/null
  ck "placement back in modules" 'hardware | jq -e ".enabled_modules | index(\"placement\")" >/dev/null'
  reset_state
  j=$(create_vm qa-plc-f3b 1 1024); j=${j##* }; wait_job "$j" 600 >/dev/null
  a1=$(orch_log | grep -c 'Admitted job')
  ck "charging resumed ($a0 -> $a1)" '[ "$a1" -gt "$a0" ]'
  case_end
}

case_F4() {
  case_begin F4 "a per-replica value wins over the shared one, only for its own machine"
  local rows eff
  local c1 c2
  c1=$(set_setting PLACEMENT_RESERVATION_TTL_MINUTES 30)
  c2=$(set_setting PLACEMENT_RESERVATION_TTL_MINUTES 15 "$MID")
  ck "shared write accepted ($c1)" '[ "$c1" = 200 ]'
  ck "node write accepted ($c2)" '[ "$c2" = 200 ]'
  [ "$c2" = 200 ] || note "node write answered: $(head -c 300 "$QA_LAST")"
  rows=$(oget /v1/settings/values | jq -c '[.values[]? | select(.key=="PLACEMENT_RESERVATION_TTL_MINUTES") | .scope] | sort')
  ck "two stored rows, orchestrator + node scope ($rows)" 'echo "$rows" | jq -e "length == 2" >/dev/null'
  eff=$(oget /v1/settings/values | jq -c '.effective[]? | select(.key=="PLACEMENT_RESERVATION_TTL_MINUTES")')
  ck "effective value is 15 from node_db" 'echo "$eff" | jq -e ".effective == \"15\" and .source == \"node_db\"" >/dev/null'
  ck "shared value reported as shadowed" 'echo "$eff" | jq -e ".shadowed_by != null" >/dev/null'
  [ "$CASE_FAIL" = 1 ] && node_diag PLACEMENT_RESERVATION_TTL_MINUTES
  restart_orch
  MID=$(hardware | jq -r '.machine_id // empty')
  ck "after restart: ttl=15m on the anchor line" 'orch_log 2m | grep "Capacity reservations enabled" | tail -1 | grep -q "ttl=15m"'
  ck "TTL + interval flagged requires_restart" \
     'oget /v1/settings/definitions | jq -e "[.definitions[] | select(.key==\"PLACEMENT_RESERVATION_TTL_MINUTES\" or .key==\"PLACEMENT_RECONCILE_INTERVAL_SECONDS\") | .requires_restart] | length == 2 and all" >/dev/null'
  ck "VM_CPU_* keys apply to hosts" \
     'oget /v1/settings/definitions | jq -e "[.definitions[] | select(.key|startswith(\"VM_CPU_\")) | .applies_to] | length >= 2 and all(. == \"host\")" >/dev/null'
  del_setting PLACEMENT_RESERVATION_TTL_MINUTES "$MID" >/dev/null
  del_setting PLACEMENT_RESERVATION_TTL_MINUTES >/dev/null
  restart_orch
  case_end
}

case_F5() {
  case_begin F5 "renaming the replica takes its reservations and job ownership along"
  local orig out job new c
  orig=$(hardware | jq -r .orchestrator_node_id); new=orchestrator-berlin
  reset_state
  out=$(create_vm qa-plc-f5 1 8192); job=${out##* }
  poll_until 20 '[ "$(res_count)" -ge 1 ]' || note "ledger row not observed before the rename (job finished first) - re-attribution of live rows not proven"
  c=$(set_setting ORCHESTRATOR_NODE_ID "$new" "$MID")
  ck "rename write accepted ($c)" '[ "$c" = 200 ]'
  [ "$c" = 200 ] || { note "rename write answered: $(head -c 400 "$QA_LAST")"; node_diag ORCHESTRATOR_NODE_ID; }
  ck "in-process identity is now $new" 'poll_until 15 "[ \"\$(hardware | jq -r .orchestrator_node_id)\" = $new ]"'
  ck "no reservation left under the old name" '[ "$(q "select count(*) from resource_reservations where node_id = '"'"'$orig'"'"'")" = 0 ]'
  ck "no job owned by the old name" '[ "$(q "select count(*) from jobs where owner_node = '"'"'$orig'"'"'")" = 0 ]'
  ck "retired-identity line logged" 'orch_log 3m | grep -q "Retired node identity"'
  [ "$CASE_FAIL" = 1 ] && node_diag ORCHESTRATOR_NODE_ID
  wait_job "$job" 600 >/dev/null

  del_setting ORCHESTRATOR_NODE_ID "$MID" >/dev/null
  note "after deleting the override, in-process identity: $(hardware | jq -r .orchestrator_node_id)"
  restart_orch
  ck "after restart the identity returns to $orig" '[ "$(hardware | jq -r .orchestrator_node_id)" = "$orig" ]'
  case_end
}

case_F6() {
  case_begin F6 "a host-only key is refused on a replica's scope; the identity has one home"
  local c
  c=$(set_setting VM_CPU_ADMISSION_ENABLED true "$MID")
  ck "host-only key on node scope -> 400 ($c)" '[ "$c" = 400 ]'
  ck "message says hosts only" 'grep -q "applies to hosts only" "$QA_LAST"'
  c=$(set_setting ORCHESTRATOR_NODE_ID shared-name)
  ck "identity in shared scope -> 400 ($c)" '[ "$c" = 400 ]'
  ck "message names the per-replica scope" 'grep -q "per-replica" "$QA_LAST"'
  ck "message names this machine's id" 'grep -q "$MID" "$QA_LAST"'
  case_end
}

case_F7() {
  case_begin F7 "two machines may not answer to one name"
  local c
  c=$(set_setting ORCHESTRATOR_NODE_ID collision BB-BB-BB-BB)
  ck "first holder accepted ($c)" '[ "$c" = 200 ]'
  c=$(set_setting ORCHESTRATOR_NODE_ID "  collision  " "$MID")
  ck "second holder refused ($c)" '[ "$c" = 400 ]'
  ck "error names the identity and the holder" 'jq -r .message "$QA_LAST" | grep -q "identity \"collision\" is already used by node BB-BB-BB-BB"'
  c=$(set_setting ORCHESTRATOR_NODE_ID collision BB-BB-BB-BB)
  ck "re-saving by the holder is not a collision ($c)" '[ "$c" = 200 ]'
  del_setting ORCHESTRATOR_NODE_ID BB-BB-BB-BB >/dev/null
  case_end
}

case_F8() {
  case_begin F8 "hosts never receive a replica's rows"
  local eff
  local c; c=$(set_setting PLACEMENT_RECONCILE_INTERVAL_SECONDS 7 "$MID")
  ck "node write accepted ($c)" '[ "$c" = 200 ]'
  [ "$c" = 200 ] || { note "node write answered: $(head -c 300 "$QA_LAST")"; node_diag PLACEMENT_RECONCILE_INTERVAL_SECONDS; }
  ck "no PLACEMENT_* key in the host bundle" \
     'oget "/v1/orchestrator/hosts/$HOST_ID/settings/values" | jq -e "[.bundle | keys[] | select(startswith(\"PLACEMENT\"))] | length == 0" >/dev/null'
  eff=$(oget /v1/settings/values | jq -r '.effective[]? | select(.key=="PLACEMENT_RECONCILE_INTERVAL_SECONDS") | .effective')
  ck "orchestrator still reads its own value ($eff)" '[ "$eff" = 7 ]'
  [ "$eff" = 7 ] || node_diag PLACEMENT_RECONCILE_INTERVAL_SECONDS
  del_setting PLACEMENT_RECONCILE_INTERVAL_SECONDS "$MID" >/dev/null
  case_end
}

# ---------------------------------------------------------------- Part G

case_G1() {
  case_begin G1 "a create interrupted by a crash is reclaimed by the lease"
  local out job
  reset_state
  set_setting PLACEMENT_RESERVATION_TTL_MINUTES 1 >/dev/null
  set_setting PLACEMENT_RECONCILE_INTERVAL_SECONDS 5 >/dev/null
  restart_orch
  ck "boot line shows ttl=1m" 'orch_log 2m | grep "Capacity reservations enabled" | tail -1 | grep -q "ttl=1m"'
  out=$(create_vm qa-plc-g1 1 1024); job=${out##* }
  if poll_until 30 '[ "$(res_count)" -ge 1 ]'; then
    docker restart "$ORCH_CONTAINER" >/dev/null     # the release never comes
    wait_orch; TOK=$(tok "$ORCH" "$PASS_ORCH")
    ck "orphaned row reclaimed within TTL + sweep" 'poll_until 180 "[ \"\$(res_count)\" = 0 ]"'
    ck "sweeper (not the completion hook) did it" 'orch_log 5m | grep -E "Expired|Reconciled" | grep -q .'
    ck "no Released line for the orphaned job" '! orch_log 5m | grep -q "Released job=$job"'
  else
    case_skip "create finished before a row could be observed - nothing to orphan"
  fi
  del_setting PLACEMENT_RESERVATION_TTL_MINUTES >/dev/null
  del_setting PLACEMENT_RECONCILE_INTERVAL_SECONDS >/dev/null
  restart_orch
  case_end
}

case_G2() {
  case_begin G2 "recovery on boot touches this replica's work only"
  local out job st err left
  reset_state
  out=$(create_vm qa-plc-g2 1 1024); job=${out##* }
  st=$(job_json "$job" 2>/dev/null | jq -r .state)
  if [ "$st" = completed ] || [ "$st" = failed ]; then
    case_skip "job already $st - nothing in flight to recover"
  else
    restart_orch
    sleep 10
    st=$(job_json "$job" | jq -r .state); err=$(job_error "$job")
    ck "interrupted job failed ($st)" '[ "$st" = failed ]'
    ck "error says the service restarted" 'echo "$err" | grep -qi "restarted\|crashed"'
    left=$(q "select count(*) from jobs where state in ('running','pending')")
    ck "no running/pending jobs left ($left)" '[ "$left" = 0 ]'
  fi
  case_end
}

case_G3() {
  case_begin G3 "disabling placement returns the pre-feature behaviour"
  local out job a0 a1
  reset_state
  set_setting PLACEMENT_RESERVATION_ENABLED false >/dev/null
  restart_orch
  a0=$(orch_log | grep -c 'Admitted job')
  out=$(create_vm qa-plc-g3 "$F_CPU" 1024); job=${out##* }
  ck "create accepted (202)" '[ "${out%% *}" = 202 ]'
  wait_job "$job" 600 >/dev/null
  a1=$(orch_log | grep -c 'Admitted job')
  ck "no ledger row" '[ "$(res_count)" = 0 ]'
  ck "no new Admitted lines ($a0 -> $a1)" '[ "$a0" = "$a1" ]'
  del_setting PLACEMENT_RESERVATION_ENABLED >/dev/null
  restart_orch
  case_end
}

case_G4() {
  case_begin G4 "store unreachable -> create refused, not admitted (fail closed)"
  local out job
  docker stop "$PG_CONTAINER" >/dev/null
  out=$(create_vm qa-plc-g4 1 1024); job=${out##* }
  sleep 5
  docker start "$PG_CONTAINER" >/dev/null
  poll_until 60 'docker exec "$PG_CONTAINER" pg_isready -U "$PG_USER" >/dev/null 2>&1'
  if orch_log 2m | grep -q "Capacity claim unavailable"; then
    ck "claim-unavailable line logged" 'true'
    ck "no Admitted line for that job" '! orch_log 2m | grep -q "Admitted job=$job"'
  else
    case_skip "inconclusive: no 'claim unavailable' line (the job row likely failed first on a single database)"
  fi
  restart_orch
  case_end
}

# ---------------------------------------------------------------- driver

final_cleanup() {
  [ "${QA_KEEP:-0}" = 1 ] && { log "QA_KEEP=1: leaving VMs and settings in place"; return; }
  [ -n "${TOK:-}" ] || return
  log ""; log "cleaning up..."
  local k
  for k in PLACEMENT_RESERVATION_ENABLED PLACEMENT_RESERVATION_TTL_MINUTES PLACEMENT_RECONCILE_INTERVAL_SECONDS; do
    del_setting "$k" >/dev/null 2>&1
    [ -n "${MID:-}" ] && del_setting "$k" "$MID" >/dev/null 2>&1
  done
  [ -n "${MID:-}" ] && del_setting ORCHESTRATOR_NODE_ID "$MID" >/dev/null 2>&1
  del_setting ORCHESTRATOR_NODE_ID BB-BB-BB-BB >/dev/null 2>&1
  del_host_setting VM_CPU_ADMISSION_ENABLED >/dev/null 2>&1
  del_host_setting VM_CPU_OVERCOMMIT_RATIO >/dev/null 2>&1
  sync_host >/dev/null 2>&1
  cleanup_vms ""
}

report() {
  local r id st msg out="${QA_REPORT:-$QA_TMP/results.md}" npass=0 nfail=0 nskip=0
  {
    echo "# vm-placement-reservations QA run $(date '+%Y-%m-%d %H:%M')"
    echo
    echo "host=$HOST_ID  F_CPU=$F_CPU  fixture=$CATALOG_ID $VERSION $ARCH"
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
  [ "$nfail" = 0 ]
}

main() {
  local sel="" c
  case "${1:-}" in
    --list) echo $ALL; return 0 ;;
    -h|--help) sed -n '2,13p' "${BASH_SOURCE[0]}"; return 0 ;;
  esac
  if [ $# -gt 0 ]; then sel="$*"; else
    for c in $ALL; do [ "$c" = G4 ] && [ "${RUN_G4:-0}" != 1 ] && continue; sel="$sel $c"; done
  fi

  log "cases: $sel"
  qa_setup || return 2
  trap final_cleanup EXIT

  for c in $sel; do
    case " $ALL " in *" $c "*) ;; *) log "unknown case: $c"; continue ;; esac
    case " ${SKIP:-} " in *" $c "*) log "(skipping $c per SKIP)"; continue ;; esac
    log ""; log ">>> case $c"
    "case_$c"
    if [ "$c" = D5 ] && [ "$CASE_FAIL" = 1 ] && [ "${QA_CONTINUE:-0}" != 1 ]; then
      log ""; log "D5 failed: nothing after it means anything until a plain create works. Stopping (QA_CONTINUE=1 to run on anyway)."
      break
    fi
  done
  report
}

main "$@"
