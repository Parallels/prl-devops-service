# Task 09 — Manual QA runbook (real Parallels Desktop host)

**Depends on: 07 · size: S · cannot run in CI** (needs macOS + PD + a throwaway VM)

Re-run the measured matrix **through the API** and confirm it agrees with `experiments.md` (prlctl 27.1.0 (58756)). Use a clone, never a real VM.
Setup: host module enabled, a throwaway VM `qa-1` (clone of a small VM), a second `qa-2`, and one snapshot-able state.

Record results in this file (command, status, body, what `prlctl list -i --json` showed). Every row is pass/fail.

## How to run (prepared 2026-12-01)

The rows below are automated by the QA suite at **`qa/vm-devices-api-v2/`** (same layout as
`qa/vm-placement-reservations/`): `qa-runbook.md` is the human-facing runbook, `run.sh` runs
every row (status + slug + shape assertions, `.pvm` filesystem checks, prlctl cross-checks),
`lib.sh` provides the helpers so any row can also be driven by hand. Its preconditions table,
case meanings, side effects and SKIP semantics live in
[`qa/vm-devices-api-v2/qa-runbook.md`](../../qa/vm-devices-api-v2/qa-runbook.md) — read that;
this card stays the place to **record** results.

```bash
export ISO=/absolute/path/to.tools.iso                     # required
export TOK=<token with LIST_VM+UPDATE_VM>                   # or ROOT_PASSWORD in developer/config/host.yaml
qa/vm-devices-api-v2/run.sh                                 # A0 gate + S* + R* + O*(needs ORCH_HOST_ID) + D1/D2
export ORCH_HOST_ID=<registered host name>                   # enables the O* orchestrator rows
RUN_S20=1 qa/vm-devices-api-v2/run.sh S20                    # boot-disk round trip (opt-in, destructive)
QA_LIVE_CONNECT=1 qa/vm-devices-api-v2/run.sh R37            # live connect/disconnect (restarts qa-1)
```

Rows needing eyes print `note` lines (S22 bridged read-back, R35/R36 guest visibility, R37's
two codes, S10 leftover-snapshot revert, S20 boot) — record those by hand, then sign off D3/D4.

**Documentation checks (D1–D4) — already-assisted state at handoff:** D1.2/D1.4 were verified at handoff against the committed generated files (`machines/index.md` + `orchestrator/index.md` list all `/v2` device routes; the Postman collection contains the 14 device requests; the reference pages were regenerated with `scripts/generate-postman.sh` + `go run src/api_documentation/api_generate.go`). The generator output additionally carries pre-existing un-generated swagger entries (the catalog HTTP routes from #626/#627 were never regenerated into `restapi/reference/` — the whole committed set is consistent with the current swagger now). **`make build-docs` / `make serve-docs` need the Ruby/Jekyll toolchain (`cd docs && bundle install`), which is not installed on this machine** — D2 runs wherever the docs site is built. D1.1 (`make generate-all-docs`) additionally runs `swag fmt` across all annotations; if it churns unrelated files, re-generate with `../out/tools/swag init -g main.go` alone from `src/` instead (that is how the committed swagger was produced).

## Stopped VM

| # | Request | Expect |
|---|---|---|
| 1 | `POST devices {type:hdd,hdd:{size_mb:128}}` | 201; `device.name` = next free `hddN`; `boot_order` has it appended; `requires_restart` false |
| 2 | same twice, then `DELETE` the first; `POST` again | name of the freed slot **reused** (F2); response carries `image` |
| 3 | `DELETE …/hdd1` (default) | 200; `removed.image` set, `image_deleted:false`; **file still in the `.pvm`** (`ls`); `boot_order` dropped it |
| 4 | `POST {type:hdd,hdd:{image:<that path>}}` | 201; size/type recovered; appended to `boot_order` |
| 5 | attach the **same image** to `qa-1` again | 409 `image_in_use` (G5/E4) |
| 6 | attach it to `qa-2` while attached to `qa-1` | 409 `image_in_use` (the guard prlctl lacks) |
| 7 | `DELETE …?image=destroy` on an un-snapshotted disk | 200; bundle **gone** |
| 8 | create a snapshot; `DELETE` (detach) a disk that existed before it | **409 `snapshot_in_use`** naming the snapshot; VM config unchanged (F5) |
| 9 | same with `?image=destroy` | 409 `snapshot_in_use` |
| 10 | same with `?image=destroy_force` **without** `confirm` | 400; with `confirm=<name>` → 200, bundle gone, snapshot still listed |
| 11 | `PATCH hdd1 {hdd:{size_mb:256}}` then `{size_mb:64}` | grow 200; shrink **400** (G6) |
| 12 | `PATCH hdd1 {enabled:false}` / `true` | 200 each; `GET` shows `enabled` |
| 13 | `POST net {net_type:shared}`; `PATCH {net_type:host_only}`; `PATCH {adapter_type:e1000}` | 201 / 200; `GET` shows `host_only` (read-back `host` mapped) and `e1000`; MAC unchanged |
| 14 | `POST net` without `net_type` | 400 `invalid_request` from **our** validation (not prlctl's text) |
| 15 | `POST cdrom` without `image` | 400; with the Tools ISO → 201 `cdrom1`, appended to `boot_order` |
| 16 | `POST serial {output:/tmp/x.log}` / `PATCH {output:…}` / `DELETE` | 201 / 200 / 200; serial appears in `GET` (card 03 Hardware) |
| 17 | `POST sound` and `POST usb` when present | 409 `already_exists`; `DELETE` then `POST` works |
| 18 | `DELETE …/nosuch` | 404 |
| 19 | `POST {type:fdd}` / `{type:parallel}` | 400 (not in enum) |
| 20 | `DELETE …/hdd0` (boot disk, no snapshot), then re-attach | 200 with a `warnings[]` entry; re-attached disk **last** in `boot_order` (F8) |
| 21 | `POST` hdd with `--type expand` equivalent (`disk_type:expand`) | 201; `GET` reads `disk_type:expand` (mapper check; plan §11) |
| 22 | `net_type:bridged` read-back | `GET` shows `bridged` (**record the real value**, plan §11) |

## Running VM (`prlctl start qa-1`)

| # | Request | Expect |
|---|---|---|
| 30 | `POST hdd` | 201 with **`requires_restart:true`**, the prlctl notice in `warnings[]`, `vm_state:running`; device `GET`s as present but `state` disconnected |
| 31 | `POST cdrom` (ISO) | same as 30 |
| 32 | `POST net` | **409 `vm_running`** |
| 33 | `PATCH hdd {size_mb}` | **409 `vm_running`** (G7, before prlctl) |
| 34 | `POST …/cdrom1/connect` on the device added in 31 | **409 `restart_required`** |
| 35 | `DELETE hdd` / `DELETE cdrom` | 200, **no** `requires_restart` (E6) — note whether the guest still sees it until restart |
| 36 | `PATCH net0 {adapter_type:e1000}` | 200, `requires_restart:false` (prlctl printed no notice) — record whether the guest NIC changed |
| 37 | connect/disconnect on a **live** device (restart first, then use an ISO swapped into `cdrom0`) | record the result — closes the plan §11 gap |

## Orchestrator

Repeat 1, 3, 5, 8, 30, 32 through **both** route families (`/v2/orchestrator/machines/{id}/devices…` and `/v2/orchestrator/hosts/{id}/machines/{vmId}/devices…`): same status codes and bodies as the host; host 409s keep their slug and names.

## Documentation verification (pairs with card 08)

QA is the last gate before the docs are published, so it also checks the docs against reality. Do this **after** the API rows above, with the card 08 pages built (`make build-docs` / `make serve-docs`).

### D1 — Generated reference includes `/v2` (first `/v2` in the repo)

| # | Check | Expect |
|---|---|---|
| D1.1 | `make generate-all-docs`, then `git diff --stat` | the diff touches only `src/docs/{docs.go,swagger.json,swagger.yaml}`, `docs/docs/devops/restapi/reference/machines/index.md` (+ `orchestrator/index.md`) and `docs/Parallels_Desktop_API.postman_collection.json`; **no unrelated churn** |
| D1.2 | search the regenerated `machines/index.md` and `orchestrator/index.md` for `/v2/machines/{id}/devices` and both `/v2/orchestrator/...` families | all six host routes and the orchestrator mirrors are listed with correct method, path, summary |
| D1.3 | open `swagger.json` / the swagger UI served by the host | v1 **and** v2 paths both present; the v1 `/set` entry unchanged |
| D1.4 | `grep -c '"v2"' docs/Parallels_Desktop_API.postman_collection.json` (Postman stores the path as segments, so `/v2/` never appears literally) | > 0, requests importable |
| D1.5 | if D1.2 fails | the generator in `src/api_documentation/` skips `/v2` → file a bug / fix the generator (**never hand-edit generated pages**), then re-run |

### D2 — Guide pages render and link correctly

| # | Check | Expect |
|---|---|---|
| D2.1 | `make build-docs` | succeeds, no Liquid errors (grep new pages for `{{` / `{%` → none) |
| D2.2 | `make serve-docs`, click through **VM Devices** in the sidebar | 7 pages appear after Snapshots, each opens, `toc` works on the index |
| D2.3 | follow every internal link on the 7 pages (they use the `/prl-devops-service/docs/devops/vm-devices/...` prefix) | no 404 |
| D2.4 | the two tables (support matrix, running-VM table) and the snapshot-restriction callout render legibly | yes |

### D3 — The documented matrix equals the measured behaviour

Walk card 08 §A.1 / §A.2 row by row against the results recorded above, and **update the docs, not the results**:

| Docs claim | QA row that proves it | If QA disagrees |
|---|---|---|
| hdd add (new) ✅ / attach by `image` ✅ | 1, 4 | fix the matrix |
| hdd detach / destroy / destroy_force ✅ | 3, 7, 10 | fix the matrix |
| **disk referenced by a snapshot cannot be detached or destroyed** (409 `snapshot_in_use`) | 8, 9 | this is the headline statement — escalate before publishing |
| shrink refused | 11 | fix the matrix |
| cdrom needs `image` ✅; net needs `net_type` ✅ | 14, 15 | fix the matrix |
| `sound` / `usb` singletons ✅ | 17 | fix the matrix |
| `fdd` / `parallel` ❌ | 19 | fix the matrix |
| running VM table (add hdd/cdrom not live; add net refused; resize refused; connect on pending device 409) | 30–34 | fix the table |
| ⚠️ "not exercised" cells (hdd `online_compact`, net `iface`/`mac`, sound `output`/`input`, serial `socket`, `--enable/--disable` on non-hdd, cdrom ISO swap, connect on a live device) | rows 37 + "Extras" below | **upgrade ⚠️ → ✅ (or ❌) with the measured result**, or leave ⚠️ if still not run — never promote without a recorded result |
| read-backs `host_only`↔`host`, `expand`↔`expanded`, `bridged` | 13, 21, 22 | fix the mapper (card 03) or the docs, whichever is wrong |
| boot-order statements (re-attached OS disk last; `usb`/`cdrom` removal drops the entry) | 20, 15, 17 | fix the docs |

### D4 — Docs sign-off

Record here: the date, `prlctl --version`, the commit tested, and the list of matrix cells whose evidence mark changed. The "Verified against prlctl 27.1.0 (58756)" line in `index.md` and `behavior-and-limits.md` must match the version in this record.

## Cleanup

Delete `qa-1`, `qa-2`; remove orphan `harddisk*.hdd` bundles (detach leaves them, E3).

## Extras to close open items (optional)

E15 `--device-set cdrom1 --image …` (ISO swap → decides O15); `--enable/--disable` on net/serial/cdrom/sound; `usb --device-set`; `--alloc-policy prealloc` timing; resize with a snapshot present; restore a snapshot after `destroy_force`. Report findings back into `experiments.md`.

## Done when

All rows have a recorded result; any deviation from `experiments.md` is filed as a bug or a plan update; **D1–D4 pass** (generated reference includes `/v2`, guide pages render and link, the documented matrix equals the measured behaviour, sign-off recorded).
