---
layout: page
title: Behaviour and Limits
subtitle: What the v2 device API supports, refuses, and does not yet do
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

# Behaviour and Limits

The reference for "what works and what does not" on the v2 device API. Every claim below was measured against Parallels Desktop `prlctl` **27.1.0 (58756)** unless marked otherwise. Evidence levels:

- ✅ **verified** — exercised against a real Parallels Desktop during development.
- ⚠️ **not exercised** — accepted by Parallels according to its own help/output, but not exercised in our testing. Treat as *should work*.
- ❌ **refused / unsupported** — does not work, by Parallels or by this API.

## Support matrix

One row per option, grouped by device type. **Add** options go in `POST`, **Modify** options in `PATCH`.

### hdd (hard disk)

| Operation | Option | Status | Notes |
|---|---|---|---|
| Add | new disk, `size_mb` | ✅ | |
| Add | attach existing, `image` | ✅ | size and type are read back from the image |
| Add | `disk_type: expand` | ✅ | read back as `expand` |
| Add | `iface: nvme`, `alloc_policy: prealloc` | ⚠️ | not exercised |
| Modify | grow, `size_mb` | ✅ | stopped VM only |
| Modify | shrink | ❌ | refused with `400 invalid_request`; Parallels would accept it silently |
| Modify | enable / disable | ✅ | |
| Modify | `online_compact`, `no_fs_resize` | ⚠️ | not exercised |
| Remove | detach (default) | ✅ | the `.hdd` bundle stays in the `.pvm` |
| Remove | `image=destroy` | ✅ | deletes the bundle |
| Remove | `image=destroy_force` | ✅ | needs `confirm=<name>`; see [Disks and snapshots](#disks-and-snapshots) |
| Connect / disconnect | live disk | ⚠️ | not exercised |

### cdrom (CD/DVD drive)

| Operation | Option | Status | Notes |
|---|---|---|---|
| Add | `image` | ✅ | **required**: an empty drive cannot be added |
| Modify | enable / disable | ⚠️ | not exercised |
| Modify | ISO swap | ❌ | not supported yet |
| Remove | detach | ✅ | |
| Connect / disconnect | drive added while the VM was running | ❌ | `409 restart_required` |
| Connect / disconnect | live drive | ⚠️ | not exercised |

### net (network adapter)

| Operation | Option | Status | Notes |
|---|---|---|---|
| Add | `net_type` | ✅ | **required**. `shared`, `host_only` and `bridged` read back as given |
| Modify | `net_type`, `adapter_type` | ✅ | the MAC address is unchanged |
| Modify | `iface`, `mac` | ⚠️ | not exercised |
| Remove | | ✅ | |
| Connect / disconnect | | n/a | |

### serial, sound and usb

| Device | Operation | Option | Status | Notes |
|---|---|---|---|---|
| serial | Add | `output` file | ✅ | |
| serial | Add | `socket`, `socket_mode` | ⚠️ | not exercised |
| serial | Modify | `output` | ✅ | |
| serial | Modify | `socket` | ⚠️ | not exercised |
| serial | Remove | | ✅ | |
| sound | Add | | ✅ | **one per VM**: a second add is `409 already_exists` |
| sound | Modify | `output`, `input` | ⚠️ | not exercised |
| sound | Remove | | ✅ | it can be added again afterwards |
| usb | Add | | ✅ | **one per VM**; the name is the literal `usb` |
| usb | Modify | | ❌ | Parallels does not support it; only `enabled` is accepted (⚠️) |
| usb | Remove | | ✅ | re-adding does **not** restore its boot-order entry |

### fdd and parallel

Not supported by Parallels 27.1. v2 rejects them with `400 invalid_request`. The v1 endpoint accepts them, and they always fail.

## Running VMs

How each request behaves while the VM is **running**. A stopped VM does all of this without the caveats.

| Request | Result | `requires_restart` | Notes |
|---|---|---|---|
| add hdd / cdrom | ✅ accepted, **not live** | `true` | the device reads as `disconnected` until the guest restarts |
| add net | ❌ `409 vm_running` | n/a | |
| grow hdd | ❌ `409 vm_running` | n/a | the API refuses before Parallels does |
| enable / disable hdd | ✅ accepted | `true` | |
| remove hdd / cdrom | ✅ accepted | `false` | whether the guest notices before a restart is ⚠️ not verified |
| modify net adapter | ✅ accepted | `false`, see below | live effect inside the guest is ⚠️ not verified |
| connect / disconnect a device **added while running** | ❌ `409 restart_required` | n/a | restart the VM first |

**How `requires_restart` is decided.** It is `true` only when Parallels itself says so: its "changes will take effect after you restart" notice (copied into `warnings`), or a fresh disk or drive that reads as `disconnected`. The API never infers a restart from silence.

Parallels prints that notice for **any** change made while the VM already has pending restart-only changes. So a net adapter change normally answers `requires_restart: false`, but answers `true` if an earlier add on the same running VM has not been restarted yet. The response always mirrors what Parallels said. A disk added to a running VM also reports `state: disconnected` on a device read.

## Disks and snapshots

A disk that a snapshot references **cannot be detached or destroyed**. Plain detach and `image=destroy` both return `409 snapshot_in_use`, naming the snapshots in `stack[0].description`, and the VM is left unchanged. Options:

1. Delete the referencing snapshots first ([Snapshots API](/prl-devops-service/docs/devops/snapshots/delete/)) — the only non-destructive route.
2. `image=destroy_force&confirm=<name>` — deletes the disk files and leaves those snapshots **listed but very likely unrestorable** (restorability was not verified).

There is no non-destructive way to detach a snapshot-referenced disk.

Related disk facts, all measured:

- **Detach does not delete anything**: the `.hdd` bundle (a directory) stays inside the VM's `.pvm` folder and **accumulates**. Destroy is the operation that frees space.
- **One image, one attachment**: attaching an image that is already attached to **any** VM on the host, including the same VM, is refused with `409 image_in_use`, and the description names the VM. Parallels itself does not prevent sharing; for the same VM it fails with a bare "Failed to configure". ISOs may be shared.
- **Boot order is Parallels'**: adds append, removals drop entries, a re-attached OS disk lands **last**, a re-added `usb`/`sound` does not get its boot-order entry back. Every mutation returns the actual `boot_order` after the operation.

## Errors

Non-2xx answers are `models.ApiErrorResponse`: the human text in `message`, the HTTP status in `code`, the machine-readable slug in `stack[0].error`, and extra data (snapshot names, image paths, current sizes) in `stack[0].description`.

| HTTP | `stack[0].error` | When | What you get / what to do |
|---|---|---|---|
| 400 | `invalid_request` | wrong type, enum, required or exclusive fields; bad path; disk shrink; `destroy_force` without `confirm` | the message names the field; fix the request |
| 404 | `not_found` | VM not found, device does not exist, or a device name Parallels cannot have (anything other than `hddN`, `cdromN`, `netN`, `serialN`, `soundN` or `usb`) | list the devices first |
| 409 | `already_exists` | the singleton (`sound`, `usb`) is already present | nothing to do, or remove it first |
| 409 | `image_in_use` | the disk image is already attached to a VM on this host | the description names the VM and device |
| 409 | `snapshot_in_use` | the disk is referenced by snapshots | snapshot names are in `stack[0].description`; the VM is unchanged. See [Disks and snapshots](#disks-and-snapshots) |
| 409 | `vm_running` | the operation needs a stopped VM (net add, resize, other Parallels refusals) | stop the VM and retry |
| 409 | `restart_required` | connect or disconnect of a device that is waiting for a restart | restart the VM, then retry |
| 500 | `prlctl_failed` | Parallels failed on something that maps to none of the above | Parallels' stderr is in the description, verbatim |
| 502 | n/a | orchestrator only: the host is unreachable or did not answer | the message names the host |

The orchestrator routes answer these **with the host's status and body unchanged**. The orchestrator's own failures use the same contract: unknown host `404`, disabled or unhealthy host `400`, unreachable host `502`.

## Image paths

`image` (hdd/cdrom) and serial `output` are host paths: they must be **absolute**, are canonicalised (relative components resolved, symlinks resolved), must have an allowed extension (hdd: `.hdd`; cdrom: `.iso .cue .ccd .dmg`), and hdd/cdrom images must exist. Bad paths are `400 invalid_request`. There is **no root-directory restriction**: any absolute path the service user can read is accepted — run the host module as a user with access only to the directories you intend to expose.

## Orchestrator notes

- Both route families behave identically to the host's own routes: `/v2/orchestrator/machines/{id}/devices…` (resolves the VM, then its host) and `/v2/orchestrator/hosts/{id}/machines/{vmId}/devices…` (explicit host, then verifies the VM is on it). Responses are byte-for-byte the host's.
- Host checks before forwarding: unknown host `404`, disabled host `400`, not-healthy host `400`.
- The orchestrator does not cache device data; every call asks the host, which asks Parallels Desktop.
- A host that cannot be reached answers `502` naming the host; the host's own errors are never rewritten.

## Not supported (and what to do instead)

- Choosing device **names** — Parallels assigns them ([why](/prl-devops-service/docs/devops/vm-devices/list/#names-are-recycled--identify-devices-by-image-or-mac)).
- **Batch** changes in one request — one device per call; mutations are serialised per VM anyway.
- Physical host disk **passthrough** (`device`, `passthr`) and host optical drives as cdrom.
- Serial mapping to a **host serial port**.
- **IP/DHCP/gateway** options on network adapters (needs Parallels Tools in the guest).
- Changing a disk's **interface or position** — [remove and re-add](/prl-devops-service/docs/devops/vm-devices/remove/#recipes) it with the desired options.
- **ISO swap** on an existing cdrom (pending verification — planned).
- `fdd` and `parallel` devices — not supported by Parallels 27.1.

## Migrating from v1

`PUT /v1/machines/{id}/set` and the v1 device endpoints are **unchanged** and stay supported. v1 takes a free-form map of `prlctl` flags and returns the cached VM; v2 types and validates the same operations, refuses the dangerous ones Parallels accepts (silent shrink, shared disk images), and returns what actually happened (assigned name, boot order, restart notice). There is no forced migration path.
