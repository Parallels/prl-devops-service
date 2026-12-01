# Implementation Plan — VM device management API (v2)

Companion to [brief.md](brief.md), [prlctl-matrix.md](prlctl-matrix.md) and [experiments.md](experiments.md)
(the evidence behind every rule here; `E<n>` below refers to it). Task cards are in [tasks/](tasks/).

| Field | Value |
|---|---|
| Design status | **Consolidated 2026-12-01** from experiments E1–E13 on `prlctl 27.1.0 (58756)`. Open items are in §7 and need a yes/no, not more research |
| Build / test | `cd src && go build -buildvcs=false ./...` · `go test -count=1 ./models/... ./serviceprovider/... ./controllers/... ./orchestrator/...` |
| Not yet an issue | draft text will come from this plan once reviewed |

---

## 1. What we are building

A resource-style device API, `v2`, next to the untouched v1 `PUT /v1/machines/{id}/set` passthrough:
**list, add, modify, remove, connect, disconnect** devices of a VM, with typed bodies, server-side
validation, explicit image handling on remove, and a response that tells the caller what really happened
(assigned name, boot order, whether a restart is needed).

Why not just add `remove` to v1: see brief §3 (D1–D9). v1's `{group, operation, value, flags[], options[]}`
cannot carry per-type validation, a safe delete default, or a result.

## 2. Facts that shaped the design (all measured, see experiments.md)

| # | Fact | Consequence |
|---|---|---|
| F1 | `--device-add` takes the **type**; prlctl assigns the name (`hdd1`) and **rejects explicit names** (E1) | `POST` has no `name`; response returns it |
| F2 | Names/ports are **reused** (lowest free) and not renumbered after a delete (E3, E7) | name is not a stable identity → return `image` (hdd/cdrom) or `mac` (net) too |
| F3 | Detach keeps the `.hdd` **bundle (a directory)** on disk and it accumulates (E3) | detach response must return the image path |
| F4 | `--destroy-image` deletes the bundle; **refused (255, atomic) when a snapshot references the disk**; `--destroy-image-force` deletes anyway and leaves the snapshot listed (E5) | 409 with snapshot names; force needs `confirm` |
| F5 | **Plain detach is also refused when a snapshot references the disk** (E5e, E7) | **customer scenario**: safe detach impossible with snapshots → 409 + docs + PD question (O12) |
| F6 | prlctl **does not stop the same image attaching to two VMs** (E4) | API guard (G5) |
| F7 | **Shrink is accepted silently** (E11) | API guard (G6) |
| F8 | hdd/cdrom adds append to **boot order**; deletes drop; re-attached OS disk goes **last**; usb re-add isn't restored (E1, E7, E13) | every mutation returns `boot_order` |
| F9 | `sound` and `usb` are **singletons**; `cdrom` add needs `--image`/`--device`; `net` add needs `--type`; `fdd`/`parallel` are unsupported (E8, E13) | per-type request rules; drop fdd/parallel |
| F10 | Running VM is **per type**: hdd/cdrom add accepted but **not live** + restart notice; net add **refused**; resize **refused**; delete accepted; connect on a pending device fails with the restart notice (E6, E12) | `requires_restart`; map by text, no big static table |
| F11 | Request ≠ read-back spellings: `host-only`→`host`, `--adapter-type`→`card`, `--type expand`→`expanded` | one tested enum mapper |
| F12 | **All error text is on stderr**; stdout has progress + success + restart notice; exit **1** for `does not exist`, **255** for everything else; progress lines print even on failure (E9) | classify by stderr text + exit code; success only on exit 0 |
| F13 | Add/resize are **instant** (4 GB plain in 0.41 s, E10) | synchronous API |
| F14 | `--enable` / `--disable` exist (undocumented in help) and work (E13) | `PATCH {"enabled":…}` |

## 3. API

Base: `/v2/machines/{id}/devices` (host). `{id}` is a VM id or name, as in v1. `{name}` is the prlctl device key
(`hdd1`, `net0`, `usb`, …).

| Method + path | Purpose | prlctl | Success |
|---|---|---|---|
| `GET /devices` | all devices, normalised from `Hardware` | `list -i --json` | 200 |
| `GET /devices/{name}` | one device | same | 200 / 404 |
| `POST /devices` | add | `--device-add <type> …` | **201** |
| `PATCH /devices/{name}` | modify and/or enable/disable | `--device-set <name> …` | 200 |
| `DELETE /devices/{name}` | remove (`?image=`, `?confirm=`) | `--device-del <name> …` | 200 (body, not 204) |
| `POST /devices/{name}/connect` · `/disconnect` | connect/disconnect | `--device-connect/-disconnect` | 200 |

Orchestrator mirrors, forwarding to the host's v2 route (same two families `set` has: `controllers/orchestrator.go:181,301`):
`/v2/orchestrator/machines/{id}/devices…` and `/v2/orchestrator/hosts/{id}/machines/{vmId}/devices…`.

### 3.1 `POST` body — `type` discriminator, **no `name`**

| type | fields | rules |
|---|---|---|
| `hdd` | `size_mb`, `disk_type` (`expand`\|`plain`), `split`, `iface` (`ide`\|`scsi`\|`sata`\|`nvme`), `position`, `subtype`, `online_compact`, `alloc_policy` (`prealloc`\|`sparse`), **or** `image` | exactly one of `size_mb` / `image`. With `image` (attach existing): size, type, split, alloc_policy are **forbidden** (recovered from the image, E4) |
| `cdrom` | `image` (**required**), `iface`, `position`, `subtype` | host-device passthrough deferred (O8). Image: `.iso .cue .ccd .dmg` |
| `net` | `net_type` (`shared`\|`bridged`\|`host_only`) **required**, `iface`, `mac` (`auto`\|addr), `adapter_type` (`virtio`\|`e1000`\|`rtl`) | IP/DHCP/gateway options deferred (guest configuration needs tools) |
| `serial` | exactly one of `output` (host file) / `socket` (+ `socket_mode` `server`\|`client`) | host `--device` port deferred (O8) |
| `sound` | optional `output`, `input` | **singleton** |
| `usb` | none | **singleton**; identity is the literal `usb` |

### 3.2 `PATCH` body

`{"enabled": true|false}` for any type (→ `--enable`/`--disable`), plus per-type partial fields:

| type | fields in v2.0 | notes |
|---|---|---|
| `hdd` | `size_mb`, `no_fs_resize`, `online_compact` | **grow only** (G6). Needs a stopped VM (G7). image/iface/position swaps deferred: use remove+add |
| `net` | `net_type`, `iface`, `mac`, `adapter_type` | MAC preserved unless given |
| `serial` | `output`, or `socket`+`socket_mode` | |
| `sound` | `output`, `input` | |
| `cdrom` | `enabled` only | **ISO swap pending experiment E15** (cheap: `--device-set cdrom1 --image …`); add when verified |
| `usb` | `enabled` only if E-check passes; else 400 `unsupported` | `--device-set` rejects USB (matrix) |

### 3.3 `DELETE`

`?image=detach` (default) | `destroy` | `destroy_force`; `destroy_force` requires `&confirm=<name>`. `image` is **hdd-only**: any
non-default value for another type → 400. Examples:

```
DELETE /v2/machines/{id}/devices/hdd1                         detach, image kept
DELETE /v2/machines/{id}/devices/hdd1?image=destroy           image deleted (409 if a snapshot references it)
DELETE /v2/machines/{id}/devices/hdd1?image=destroy_force&confirm=hdd1
```

### 3.4 Mutation response (all of POST / PATCH / DELETE / connect / disconnect)

```jsonc
{
  "operation": "add",            // add | set | remove | connect | disconnect
  "vm_id": "…", "vm_state": "running",
  "device": { "name": "hdd1", "type": "hdd", "enabled": true, "port": "sata:2",
              "image": "/…/harddisk4.hdd", "disk_type": "expand", "size_mb": 128 },   // null on remove
  "removed": { "name": "hdd1", "type": "hdd", "image": "/…/harddisk4.hdd", "image_deleted": false },  // remove only
  "boot_order": "cdrom0 hdd1 hdd3 hdd2 hdd0",   // actual value AFTER the op (F8)
  "requires_restart": true,      // only from prlctl's notice or state=disconnected on an add — never inferred from silence (F10)
  "warnings": [ "The changes will take effect after you restart the virtual machine." ]
}
```

`GET /devices` returns `{ "devices": [ …device… ], "boot_order": "…", "vm_state": "…" }`.
`device` uses **request spellings** (`host_only`, `adapter_type`, `expand`), mapped from read-back (F11).

### 3.5 Errors (final mapping — classify on stderr text + exit code, never on exit code alone)

| prlctl signal | HTTP | slug (`stack[0].error`) |
|---|---|---|
| (own validation: type/enum/required/exclusive fields, bad path, shrink, destroy_force without confirm) | 400 | `invalid_request` |
| VM not found / `The <x> device does not exist.` (exit 1) | 404 | `not_found` |
| `The <x> device already exists.` / `The USB device already exists.` | 409 | `already_exists` |
| `The specified source is already used by …` / API guard G5 | 409 | `image_in_use` |
| `This disk is in use by the following snapshots: <names>` | 409 | `snapshot_in_use` (+ names, + "VM config unchanged") |
| `cannot be added or removed while the virtual machine is running` / `virtual machine is busy` / own G7 | 409 | `vm_running` |
| connect/disconnect failing with the restart notice | 409 | `restart_required` |
| `An incorrect parameter for --device-add is specified` / `The --type parameter is not specified` / `The device type is not specified` | 400 | `invalid_request` (means our validation drifted from prlctl: log at error) |
| anything else, exit ≠ 0 | 500 | `prlctl_failed` (stderr verbatim in `detail`) |

`models.ApiErrorResponse` has only an int `Code` (the HTTP status), `Message` and `Stack[]`; it has **no string code field** and this feature does not add one to a shared DTO: the slug goes in `Stack[0].Error`, the human text in `Message`, extra data (snapshot names, image path) in `Stack[0].Description`.

Never parse disk **numbers** from messages (`Hard Disk 2` ≠ `hdd1`, E5a/E7). Progress lines on stdout are not success: success = exit 0.

## 4. Server-side guards (run before prlctl; all in the service layer)

| # | Guard | Source |
|---|---|---|
| G1 | enum + required/exclusive field validation per type (models) | F9 |
| G2 | `{name}` matches `^(hdd\|cdrom\|net\|serial\|sound)[0-9]+$` or `usb`, and exists in live `Hardware` → else 404 | F2 |
| G3 | singleton (`sound`, `usb`) already present → 409 before calling prlctl | F9 |
| G4 | path inputs (`image`, serial `output`, hdd image): absolute, `filepath.Clean`, symlinks resolved, extension allow-list, hdd/cdrom image must exist; roots allow-list per O11 | E4 |
| G5 | **hdd** image already attached to any VM on the host → 409 `image_in_use` (ISOs may be shared) | F6 |
| G6 | `size_mb` < current → 400 (no override in v2.0) | F7 |
| G7 | hdd resize on a non-stopped VM → 409 `vm_running` (cheap; prlctl refuses anyway) | F10 |
| G8 | `destroy_force` without `confirm == name` → 400 | F4 |
| G9 | per-VM mutex around every mutation (no lock exists today: `grep` found none in `parallelsdesktop`) | O9 |

Warnings (not blocks): removing the boot disk `hdd0` (O13); `destroy_force` damages snapshots; re-attached OS disk lands last in boot order (F8).

## 5. Code map (host is `serviceprovider/parallelsdesktop`; `main.go` is already 3063 lines → new files only)

```
models/vm_device.go                  DTOs, enums, Validate(), request↔read mapper          (pure)
models/virtual_machines.go           add a typed Serial map to Hardware + codec + tests   (edit)
mappers/virtual_machine_hardware.go  keep the API↔data Hardware mapper in step (it copies Extras at :51 and :100)  (edit)
serviceprovider/parallelsdesktop/
  vm_devices_args.go                 pure argv builders: add / set / del / connect         (pure)
  vm_devices_parse.go                pure output parsers: Created / Configured / Remove /
                                     restart notice; error classifier (stderr+exit → code) (pure)
  vm_devices.go                      List/Add/Set/Remove/Connect/Disconnect, guards, lock,
                                     before/after diff; uses helpers.ExecuteWithOutput     (service)
controllers/machines_devices_v2.go   host handlers + swagger
controllers/orchestrator_devices_v2.go  both mirrored families
controllers/main.go                  RegisterV2Handlers (host + orchestrator gates)
startup/api.go:19                    listener.WithVersion("Version 2", "v2", false)
orchestrator/devices_v2.go           forward to host (needs apiclient Patch, see task 07)
serviceprovider/apiclient/main.go    add Patch verb (Post/Put/Delete exist; Patch does not)
docs/docs/devops/vm-devices/*.md (7 guide pages) + docs/_data/docs_devops_menu.yml (menu)
                                     generated: src/docs/*, docs/docs/devops/restapi/reference/**, Postman collection
CHANGELOG.md
```

Conventions kept: `basecontext.ApiContext` everywhere; `models.ApiErrorResponse` at the boundary; swagger annotations + claims on every route;
no business logic in controllers; no orchestrator import in lower layers.

## 6. Versioning mechanics (first `/v2`)

Only v1 exists (`startup/api.go:19`; `RegisterV1Handlers` in `controllers/main.go:9`). `listener.WithVersion("Version 2","v2",false)` keeps v1 the
default prefix (`GetFullPathPrefix`). **Task 01 is a spike** to confirm: v2 routes register, swagger emits both, auth/claims middleware applies,
no regression to v1. Fallback if costly: `/v1/machines/{id}/devices` with the same design.

### Spike 01 findings (2026-12-01, swag v1.16.4, verified by `controllers/machines_devices_v2_test.go`)

**Works — no fallback needed.** The spike shipped as the real skeleton: `WithVersion("Version 2","v2",false)` in `InitApi`,
`RegisterV2Handlers` in `controllers/main.go` (host-gated, orchestrator gate lands with card 07), spike route
`GET /v2/machines/{id}/devices-spike` with `LIST_VM_CLAIM` in `controllers/machines_devices_v2.go` (card 06 replaces it).

| Question | Answer |
|---|---|
| `/api/v2/...` routes, v1 unchanged? | Yes. httptest through the real router: `/api/v2/machines/qa-1/devices-spike` → 401 unauthenticated (routed + guarded), unknown v2 path → 404, v1 `/api/v1/machines/{id}/set` still 401. |
| Default prefix still v1? | Yes — `GetFullPathPrefix` ends `v1`. Only callers are commented-out code in `restapi/not_found.go`; swagger/health do not use it. |
| Auth/claims on v2? | Identical chain: `Controller.Serve` routes v2 through the same `AddAuthorizedHandlerWithRolesAndClaims` adapters (auth-context → token → apikey → x-claims → end). No token → 401. Middleware is version-blind. |
| Bare `/api/...` alias | `Controller.Serve` additionally registers versionless `<ApiPrefix>/<path>` for any versioned controller, **router-level only** (no second entry in `listener.Controllers`). v2 paths are collision-free (v1 never registers `/machines/{id}/devices…`), and registration order (v1 first) settles any future clash in v1's favour. **Card 06 keeps paths v1-free.** |
| Swagger | `swag init -g main.go` emits `/v2/...` paths when annotated `@Router /v2/... [get]`; v1 paths unchanged. |
| Orchestrator forwarding | `host.GetHost()` = schema://host:port + `PathPrefix` (self-registered hosts: `cfg.ApiPrefix()`, e.g. `/api` — `startup/main.go:318`). v1 forwards versionless paths and lands on the bare alias (`configure_host_virtual_machine.go:85`). Card 07: pass an explicit `/v2/...` segment after `GetHost()`, and normalise any version segment the operator baked into `PathPrefix` (`mappers/orchestrator.go:94` takes it from the registration URL path). |
| Single-version assumptions in tests? | None — `restapi/controllers_test.go` builds its own version lists; whole `restapi` and `startup` suites green with the second version registered. |

Gotchas for card 08 (generated docs): the committed `src/docs` had drifted from the annotations (the two `/v1/catalog/local/...` routes
were missing) — regenerating includes that drift. `make generate-swagger` also runs `swag fmt`, which (v1.16.4) reformats annotations
in `controllers/catalog_local_http.go`/`settings.go` and **then** breaks swag's `catalog_models` alias resolution; run `swag init` alone
for this feature, or re-check the fmt step before the next release.

Service-level `curl` checks (`make dev-local-up`) were not run in the dev sandbox (no docker); the httptest harness drives the real
listener router and full middleware chain, and card 09 re-checks both prefixes end to end.

## 7. Decisions

| # | Decision | Status |
|---|---|---|
| O1 | Ship a minimal **v1 hotfix** (`remove` case + `connect` validation) ahead of v2 | **Recommended yes; needs your call** — conflicts with "keep v1 as it is" only if that meant untouched. Card 02 |
| O2 | `/v2` prefix (fallback `/v1/.../devices`) | **Decided `/v2`**, verified by spike 01 |
| O3 | Claims: reuse existing. Host routes mirror v1 `/set` → `UPDATE_VM_CLAIM` (writes) / `LIST_VM_CLAIM` (reads); orchestrator routes mirror v1 → `UPDATE_CLAIM` / `LIST_CLAIM` (as `controllers/orchestrator.go:181` does today) | **Decided** (verify per route in 06/07) |
| O4 | `destroy_force` needs `confirm=<name>` | **Decided yes** |
| O5 | Sync | **Decided** (F13) |
| O6 | Running VM: pass through + map by text; `requires_restart` from the notice | **Decided** (F10) |
| O7 | No batch endpoint in v2.0 (avoids partial-apply, D7) | **Decided** |
| O8 | Deferred: physical passthrough (`--device`, `--passthr`), serial host port, IP/DHCP/gateway options on net | **Decided deferred** |
| O9 | Per-VM mutex for mutations | **Decided yes** |
| O10 | Refuse a hdd image already attached elsewhere; no override | **Decided** |
| O11 | Path inputs: canonicalise always; **allow-list of roots** (VM home `.pvm`, owner's `~/Parallels`, configured dirs, the PD Tools ISO dir) | **ANSWERED (owner, 2026-12-01): default accepted** — no root restriction; absolute + `filepath.Clean` + `EvalSymlinks` + extension allow-list, documented in the guide. Re-openable by config later without API change |
| O12 | Snapshot-blocked detach (customer scenario, F5): v2.0 returns 409 naming snapshots; **ask the PD team whether a supported detach-with-snapshots exists** | **OPEN, external** — owner needs to route to PD |
| O13 | Removing the boot disk: warn only | **Decided** |
| O14 | Refuse disk shrink; no override | **Decided** |
| O15 | cdrom ISO swap via `PATCH {cdrom:{image}}` | **OPEN** — one experiment (E15). v2.0 ships without it if not verified |

## 8. Tasks

| # | Card | Depends | Size | Notes |
|---|---|---|---|---|
| 01 | [v2 version spike](tasks/01-v2-spike.md) | – | S | gate for 06/07 |
| 02 | [v1 hotfix: `remove` + `connect`](tasks/02-v1-hotfix.md) | – | S | **conditional on O1**; can ship first |
| 03 | [Models, enums, mapper, Hardware serial](tasks/03-models.md) | – | M | pure |
| 04 | [Argv builders, parsers, error classifier](tasks/04-args-parsers.md) | 03 | M | pure; fixtures from experiments.md |
| 05 | [Service: guards, lock, mutations](tasks/05-service.md) | 03, 04 | L | the core; blocks on O11 answer for G4 roots |
| 06 | [Host controllers + claims + swagger](tasks/06-host-controllers.md) | 05, 01 | M | |
| 07 | [Orchestrator routes + forwarding + apiclient Patch](tasks/07-orchestrator.md) | 06 | M | two route families |
| 08 | [Docs: guide section (what works / what doesn't), menu, generated reference, CHANGELOG](tasks/08-docs.md) | 06, 07 | M | 7 hand-written pages under `docs/docs/devops/vm-devices/` |
| 09 | [Manual QA runbook on a real PD host + documentation verification](tasks/09-qa-runbook.md) | 07, 08 | S | cannot run in CI; also checks generated `/v2` reference, page rendering and that the docs matrix equals measured behaviour |

Parallelisable: 01 ‖ 02 ‖ 03; then 04; 05 after 03+04; 06 after 05+01.
Rough overall: **medium-large**. No dates — none were requested and none can be honest before O11/O12 are answered.

## 9. Test strategy

- **Pure unit (table-driven):** model validation and enum mapper (both directions); every argv-builder branch; every output parser against the **verbatim stdout/stderr captured in experiments.md** (fixtures); the error classifier for each row of §3.5.
- **Service:** guards G1–G10 with a fake VM list/Hardware. Pattern to follow: `serviceprovider/parallelsdesktop/execute_command_test.go` (pure builder, table tests). `ParallelsService` already carries injectable hook fields for tests (`findSystemVms`, `ipProbeAttempt`, … in `main.go:86-98`); card 05 adds one for running prlctl so failures can be simulated, in the same style.
- **Controllers:** decode/validate/claims/status-code paths with the service faked.
- **Real prlctl (manual, macOS + PD):** card 09 re-runs the measured matrix through the API on a stopped and a running throwaway VM. Not CI.

## 10. Risks

| Risk | Mitigation |
|---|---|
| prlctl wording changes across PD versions (we classify on text) | fixtures pinned to 27.1; unknown text → 500 with stderr verbatim, never swallowed; version noted in docs |
| Data loss via destroy / shrink | default detach; `confirm` for force; shrink refused (G6); docs warning |
| Two VMs on one disk | G5 |
| Arbitrary host path as disk / serial output file (host file write as the VM owner) | G4, O11; commands already run `AsUser(vm.User)` |
| First `/v2` surprises tooling | spike 01 |
| Name/port recycling; concurrent adds | G9, return affected device + image/mac on every mutation |
| Customer's real need (snapshot-blocked detach) is not solvable by the API alone | O12 raised with PD; 409 explains exactly why |
| Scope creep to all `/set` groups | non-goal (brief §6) |

## 11. Still unverified (ship with documented behaviour, or run E-checks first)

The docs (card 08) must label these ⚠️ "not exercised", never ✅.

| Item | Where it bites |
|---|---|
| connect/disconnect on a **live** cdrom | card 06 routes exist but live behaviour is unconfirmed |
| E15: `--device-set cdrom1 --image …` (ISO swap); `--enable/--disable` on non-hdd; `usb --device-set` | O15, PATCH table |
| serial `--socket`; serial/sound/usb on a running VM | docs "not verified" notes |
| `--alloc-policy prealloc` timing; resize with a snapshot present | sync assumption (F13) |
| restorability of a snapshot after `destroy_force`; guest-visible effect of a running-VM delete / NIC change | docs warning wording |
| `PATCH` fields the help lists but we never ran: net `iface`/`mac`, sound `output`/`input`, hdd `online_compact`, serial `socket`; `--enable/--disable` on non-hdd | PATCH table, docs matrix |
| `--type expand` read-back as `expanded` (taken from help + output, not run with the flag) | mapper test + QA |
