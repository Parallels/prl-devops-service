<!--
DRAFT — for human review before posting. NOT posted.
Shaped to .github/ISSUE_TEMPLATE/product-backlog-item.yml (labels: triage, pbi).
Written to be safe for a public repo: no customer name, no internal contacts, no internal timelines.
Before posting: confirm the open decisions (bottom), and that linking the design folder is intended.
-->

**Title:** `[PBI] VM device management API (v2): add, modify, remove, connect`

## Description

`PUT /v1/machines/{id}/set` can add, set and disconnect VM devices through a generic `{group, operation, value, flags[], options[]}` passthrough, but it **cannot remove a device**: `device/remove` passes request validation and then fails with `invalid operation remove`, because `SetVmDeviceOperation` has no `remove` case (`src/models/virtual_machine_config.go:137-146` vs `src/serviceprovider/parallelsdesktop/main.go:2254-2308`). A user reported this as a blocker for detaching a disk.

Fixing only that case would leave the underlying problem: the passthrough shape cannot carry per-device-type validation, a safe delete default, or a result (the caller is never told the name of the device that was created). Other defects in the same path: `connect` is handled but rejected by validation; `network` is accepted but only logged (returns `Success` having done nothing); a failed operation hides the per-operation status and earlier operations in the batch have already been applied; any prlctl flag can be passed through, including `--destroy-image-force`.

This item adds a **new, resource-style `v2` device API** next to the unchanged v1 endpoint: list, add, modify, remove, connect and disconnect, with typed bodies, server-side validation, explicit image handling on remove, and a response that reports what actually happened (assigned device name, boot order, whether a restart is needed). It is mirrored on the orchestrator and forwarded to the host.

The design is based on measured behaviour of `prlctl 27.1.0 (58756)`, not on its help text (which is wrong in places). The evidence is in the design folder (see Additional Notes).

## User Story

As an **operator or automation using the REST API**, I want to **add, change and remove a VM's disks, network adapters, CD/DVD drives, serial ports, sound and USB devices through a typed API that tells me exactly what happened**, so that **I can manage VM hardware (for example detach a disk) without knowing prlctl's flags or side effects**.

## Acceptance Criteria

**API**
- [ ] **Routes**: `GET/POST /v2/machines/{id}/devices`, `GET/PATCH/DELETE /v2/machines/{id}/devices/{name}`, `POST …/{name}/connect` and `…/disconnect`; the same under `/v2/orchestrator/machines/{id}/devices…` and `/v2/orchestrator/hosts/{id}/machines/{vmId}/devices…`. v1 behaviour is unchanged.
- [ ] **Typed requests**: `POST` takes a `type` (`hdd`, `cdrom`, `net`, `serial`, `sound`, `usb`) and a matching typed object; **no device name** (prlctl assigns it and rejects explicit names). Invalid or conflicting fields return 400 from our validation, before prlctl runs. Free strings that start with `-` are rejected.
- [ ] **Result**: every mutation returns the device (name, type, `image` or `mac`), `boot_order` after the operation, `vm_state`, `requires_restart`, and `warnings[]`.
- [ ] **Remove**: `?image=detach` (default, image kept), `destroy`, `destroy_force` (requires `&confirm=<name>`). The response includes the detached image path.
- [ ] **Errors** map to 400 / 404 / 409 / 500 with a stable slug (`invalid_request`, `not_found`, `already_exists`, `image_in_use`, `snapshot_in_use`, `vm_running`, `restart_required`, `prlctl_failed`), classified from prlctl's stderr text **and** exit code; `prlctl_failed` carries stderr verbatim.

**Guards the API enforces itself (prlctl does not)**
- [ ] A disk image already attached to another VM on the host is refused (409): prlctl allows one image on two VMs.
- [ ] Shrinking a disk is refused: prlctl accepts it silently.
- [ ] Resizing a disk on a non-stopped VM is refused (409).
- [ ] `sound` and `usb` are singletons: a second add returns 409.
- [ ] Path inputs (`image`, serial `output`) are absolute, cleaned, symlink-resolved and extension-checked.
- [ ] Mutations on one VM are serialised.

**Behaviour that must be documented as is (measured, not designed)**
- [ ] A disk referenced by a snapshot **cannot be detached or destroyed** (prlctl refuses, VM unchanged → 409 `snapshot_in_use` naming the snapshots). The only ways through are deleting the snapshot or `destroy_force`, which deletes the disk files.
- [ ] On a running VM: adding an hdd or cdrom is accepted but **not live** (`requires_restart: true`); adding a network adapter and resizing a disk are refused; connect/disconnect on a device added while running fails until restart.
- [ ] Detach keeps the disk image in the VM bundle and images accumulate; device names and ports are **recycled** (identify by `image`/`mac`); re-attaching the OS disk puts it **last** in the boot order.
- [ ] `fdd` and `parallel` are not supported by Parallels 27.1 (v1 accepts them and they always fail); they are not in the v2 type enum.

**Docs and quality**
- [ ] A guide section `docs/docs/devops/vm-devices/` (7 pages, menu entry) with a support matrix where each cell is marked verified / not exercised / unsupported, and the snapshot restriction stated plainly.
- [ ] Swagger annotations on all routes; generated reference includes the `/v2` paths; CHANGELOG entry.
- [ ] Manual QA runbook executed on a real Parallels Desktop host (stopped and running VM, host and orchestrator), including the documentation verification section.

## Definition of Done

- [ ] Code implemented following best practices.
- [ ] Unit tests written and passing (pure argv builders, output parsers and error classifier tested against verbatim prlctl output fixtures; guards; handlers).
- [ ] Code reviewed and approved.
- [ ] Merged into the main branch.
- [ ] Documentation updated (guide section, generated reference, CHANGELOG).
- [ ] Deployed to staging/production environment.

## Assumptions and Constraints

- **Assumption**: behaviour was measured on `prlctl 27.1.0 (58756)` on a stopped and a running macOS VM. Other Parallels Desktop versions may word messages differently; we classify errors on text, so wording drift degrades to a 500 with stderr, never to a swallowed error.
- **Assumption**: the API runs prlctl as the VM owner (as v1 does); path inputs are therefore bounded by that user's file permissions as well as by our checks.
- **Constraint**: v1 `PUT /v1/machines/{id}/set` stays as is. This is the first second API version in the repo (`startup/api.go` registers only `v1`); a spike verifies routing, swagger and the generated reference before real handlers depend on it. Fallback: `/v1/machines/{id}/devices` with the same design.
- **Constraint**: for a VM with snapshots, a non-destructive detach of a snapshot-referenced disk is **not possible through prlctl**; the API can only explain why (409) and offer the destructive options. This item does not change that.
- **Constraint**: add and resize are instant (a 4 GB plain disk in 0.4 s on APFS), so the API is synchronous.

Out of scope: other `/set` groups (cpu, memory, boot, shared-folder, rosetta, time), batch changes in one request, physical host-disk passthrough, serial host-port mapping, IP/DHCP/gateway options on network adapters, changing a disk's interface or position, cdrom ISO swap (pending one experiment).

## Dependencies

- **Parallels Desktop `prlctl`** behaviour as recorded in the design folder; the PD-side question of a supported detach for snapshot-referenced disks is tracked separately and does not block this item.
- **Decision: path allow-list** for `image` / `output` inputs (see open decisions). Blocks merging the service layer's path guard.
- **Decision: v1 hotfix** (below). Independent of everything else.

## Additional Notes

**Design folder** (evidence and cards): `.ai-agents/features/vm-devices-api-v2/` — `brief.md`, `plan.md` (consolidated design), `prlctl-matrix.md`, `experiments.md` (every command and its output), `tasks/01…09`.

**Task breakdown** (each has a card):
- [ ] 01 `/v2` version spike (routing, swagger, generated reference)
- [ ] 02 v1 hotfix: implement `device/remove` and accept `connect` *(conditional, see below; can ship first)*
- [ ] 03 models, enum mapper (`host_only`↔`host`, `expand`↔`expanded`, `adapter_type`↔`card`), typed `serial` in `Hardware`
- [ ] 04 argv builders, output parsers, error classifier (pure, fixture-tested)
- [ ] 05 host service: guards, per-VM lock, mutations
- [ ] 06 host controllers, claims, swagger
- [ ] 07 orchestrator routes and forwarding (adds a `Patch` verb to the API client)
- [ ] 08 documentation (guide section, menu, generated reference, CHANGELOG)
- [ ] 09 manual QA runbook and documentation verification

**Interim workaround today** (stopped VM only, no code change): group `cmd`, operation `set`, flag `detach-only`, option `device-del=<name>` runs `prlctl set <id> --detach-only --device-del <name>`. It fails the same way when a snapshot references the disk.

**Open decisions** (need an answer before the affected card merges):
1. **v1 hotfix**: ship a minimal `device/remove` fix in v1 ahead of v2? Recommended yes; it only changes requests that fail today.
2. **Path allow-list** for `image` / serial `output`: which host roots may be attached? Needs a security review. Default if unanswered: any absolute path that passes canonicalisation and extension checks.
3. **cdrom ISO swap** via `PATCH`: ship only after one more experiment; otherwise deferred.

**Not yet verified** (documented as "not exercised", never as supported): connect/disconnect on a live device; `PATCH` of net `iface`/`mac`, sound `output`/`input`, hdd `online_compact`, serial `socket`; `--enable/--disable` on non-disk devices; `prealloc` allocation timing; resizing with a snapshot present; whether a snapshot is restorable after `destroy_force`; what the guest sees after a running-VM delete.

**Follow-ups to file separately** (found while tracing, out of scope here): v1 `network` group returns `Success` while doing nothing; v1 batch partial-apply and lost per-operation status on failure; v1 device operations discard prlctl's success output (assigned name, restart notice).
