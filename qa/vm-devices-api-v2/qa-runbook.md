# QA runbook — VM devices API v2

**Feature under test:** `.ai-agents/features/vm-devices-api-v2/` — the `/v2` device API on
the host module (`/v2/machines/{id}/devices…`) and its two orchestrator mirror families
(`/v2/orchestrator/machines…`, `/v2/orchestrator/hosts/{id}/machines…`).

This is card **09** (`tasks/09-qa-runbook.md`) made runnable: `run.sh` curls every row,
asserts status + error slug + response shape, checks the `.pvm` filesystem and cross-checks
`prlctl` where the row asks. Record the printed results (and the `note` lines) back into
card 09's tables.

**Run it automatically:** `./run.sh` (below). **Drive it by hand:** `bash`, then
`source qa/vm-devices-api-v2/lib.sh && qa_setup`, and paste the `d_add`/`d_del`/`d_patch`
blocks — the helpers exist exactly so.

---

## Preconditions (assumed, not performed)

| Needed | How to confirm |
|---|---|
| Run **on the Parallels Desktop mac** — the script checks `.pvm` paths and asks `prlctl` directly | `command -v prlctl` |
| Host module up on `$HOST_API` (default `http://127.0.0.1:5090/api`, `developer/config/host.yaml`) with the v2 routes from this branch | `curl -s -o /dev/null -w '%{http_code}' $HOST_API/v2/machines/qa-1/devices -H "Authorization: Bearer $TOK"` = 200 |
| Two **throwaway clones** `$VM` (qa-1) and `$VM2` (qa-2) — never a real VM; `qa-1` gets its boot disk detached in S20 | `prlctl list qa-1 qa-2` |
| A token for the host API (needs `LIST_VM`+`UPDATE_VM` claims) | `export TOK=…` from `POST $HOST_API/v1/auth/token`, or `ROOT_PASSWORD` in `developer/config/host.yaml` (script mints one) |
| An ISO readable by the host, absolute path | `export ISO=/absolute/path.iso; test -f "$ISO"` |
| `curl`, `jq`, `prlctl` on the PATH | `command -v curl jq prlctl` |
| **Orchestrator rows only:** `make dev-local-up`, this mac registered as a host, then `export ORCH_HOST_ID=<the host id or name>` (orchestrator on `http://127.0.0.1:5081/api`) | `curl -s -H "Authorization: Bearer <orch token>" $ORCH_API/v1/orchestrator/hosts` lists it |

Without `ORCH_HOST_ID` (or a reachable orchestrator) the `O*` cases mark themselves **SKIP** —
everything else still runs. `qa_setup` stops the VM before the stopped-VM cases; the `R*`
cases start it themselves.

## Running the script

```bash
cd /Users/carlos.lapao/code/GitHub/devops-workspace/devops-service
qa/vm-devices-api-v2/run.sh                  # everything except S20 and live R37
qa/vm-devices-api-v2/run.sh S8 S9 O8         # chosen cases
qa/vm-devices-api-v2/run.sh --list
SKIP="S17 S22" qa/vm-devices-api-v2/run.sh
RUN_S20=1 qa/vm-devices-api-v2/run.sh         # + boot-disk round trip (S20)
QA_LIVE_CONNECT=1 qa/vm-devices-api-v2/run.sh # + live connect/disconnect (restarts qa-1)
QA_KEEP=1 qa/vm-devices-api-v2/run.sh         # leave added devices/snapshots for inspection
```

Exit code `0` = no FAIL, `1` = at least one FAIL, `2` = setup failed. A markdown results
table lands in `$TMPDIR/qa-devices.*/results.md` (`QA_REPORT` overrides). `A0` is the gate:
if a plain read does not round-trip, the run stops there (`QA_CONTINUE=1` to plough on).

**Side effects to know about:** everything happens inside `qa-1`/`qa-2`. The script adds and
destroys disks under the VM's `.pvm` folder, creates and deletes snapshots named `qa-snap-*`,
starts/stops/restarts the VMs, and by default cleans up what it added (`QA_KEEP=1` keeps it).
`RUN_S20=1` additionally detaches and re-attaches **qa-1's boot disk** — throwaway clone only.
It never touches other VMs, host config, or the stack's data.

**Cases the script reports as SKIP rather than PASS:** `O*` without an orchestrator, `S20`
without `RUN_S20=1`, `R37` without `QA_LIVE_CONNECT=1`, `D2` without a Ruby/Jekyll toolchain.
SKIP is not a pass.

## What each case asserts

`A0` gate — GET devices 200 + list shape + `prlctl list -i --json` agrees the VM exists.

Stopped VM (card rows 1–22):

| Case | Proves |
|---|---|
| S1 | add hdd → 201, `hddN` assigned, appended to `boot_order`, `requires_restart:false`, image set |
| S2 | **names are recycled** — a freed name is handed out again; response carries `image` (identity, not name) |
| S3 | detach → `removed.image` set, `image_deleted:false`, **bundle still on disk**, boot order dropped |
| S4 | re-attach by `image` → 201, size recovered, appended |
| S5 | same image twice on one VM → 409 `image_in_use` |
| S6 | same image on the **other VM** → 409 `image_in_use` (the guard prlctl does not have) |
| S7 | `image=destroy` on an un-snapshotted disk → bundle gone, `image_deleted:true` |
| S8 | detach a snapshot-referenced disk → 409 `snapshot_in_use` **naming the snapshot**, config unchanged |
| S9 | destroy of the same → also 409 `snapshot_in_use` |
| S10 | `destroy_force` without `confirm` → 400 `invalid_request`; with it → deletes the bundle, snapshot still listed |
| S11 | grow OK; shrink → 400 `invalid_request` (our message names shrinking) |
| S12 | enable/disable round-trips through GET |
| S13 | net add → patch `net_type`/`adapter_type` → read-back says `host_only`/`e1000` (prlctl `host` mapping), MAC preserved |
| S14 | net without `net_type` → 400, **our** message names `net_type` |
| S15 | cdrom without `image` → 400; with ISO → 201, `cdromN`, boot-appended |
| S16 | serial add/patch/remove; visible in GET (card 03 Hardware) |
| S17 | sound and usb are singletons → 409 `already_exists`; re-add after remove → 201 |
| S18 | unknown device → 404 `not_found` |
| S19 | fdd / parallel → 400 `invalid_request` (not offered) |
| S20 | *(RUN_S20=1)* detach `hdd0` → 200 with warning; re-attach lands **last** in boot order — boot the VM after to be sure |
| S21 | `disk_type:"expand"` reads back as `expand` |
| S22 | bridged net → GET read-back **recorded** (note line) and asserted |

Running VM (rows 30–37; cases start the VM themselves):

| Case | Proves |
|---|---|
| R30 | add hdd on running VM → 201, `requires_restart:true`, prlctl notice in `warnings`, device `disconnected` |
| R31 | add cdrom on running VM → same restart story |
| R32 | add net on running VM → 409 `vm_running` |
| R33 | resize on running VM → 409 `vm_running` **before** prlctl is consulted |
| R34 | connect of a just-added cdrom → 409 `restart_required` (E12) |
| R35 | delete hdd on running VM → 200, no restart notice (guest visibility = recorded by eye) |
| R36 | patch net adapter on running VM → 200, no restart notice |
| R37 | *(QA_LIVE_CONNECT=1)* disconnect/connect a live cdrom after a restart → **record the two codes**, this closes plan §11's gap |

Orchestrator (rows 1–8/30/32 through **both** families in one case; needs `ORCH_HOST_ID`):

| Case | Proves |
|---|---|
| O1 | add hdd 201 + identical body (`operation:"add"`) through by-VM and by-host routes |
| O3 | detach → `removed.image`/`image_deleted` forwarded, bundle intact |
| O5 | 409 `image_in_use` keeps its **slug** through forwarding |
| O8 | 409 `snapshot_in_use` keeps slug **and the snapshot names** in `stack[0].description` |
| O30 | `requires_restart:true` survives the round trip on a running VM |
| O32 | 409 `vm_running` forwarded with its slug |

Docs (card 08 §B): `D1` greps the committed swagger / `restapi/reference` / Postman for the
v2 routes and asserts v1 `/set` is still listed. `D2` builds the Jekyll site where a Ruby
toolchain exists (`make build-docs` on the docs box otherwise).

## Not automated — do these by eye, then sign off in card 09

- **D3** — the guide's support matrix (`behavior-and-limits.md`) against what `run.sh` just
  printed: any ⚠️ row that came out differently → fix the page, not the expectation.
- **D4** — read the guide pages top to bottom on the built site (`make serve-docs`): menu
  entry, every internal link, the two tables, the snapshot callout.
- The `note` lines: S22 bridged read-back, R35/R36 guest-side visibility (only if the guest
  console is open), S10's leftover snapshot (try a revert — record whether it restores),
  S20's boot after the boot-disk round trip, R37's two codes.

## Cleanup

Default `qa_cleanup` destroys added devices (`image=destroy`), deletes `qa-snap-*` snapshots
and re-leaves the VM with only its boot disk. `QA_KEEP=1` leaves everything for inspection —
clean up by hand afterwards, or delete the clones entirely (they are throwaways).
