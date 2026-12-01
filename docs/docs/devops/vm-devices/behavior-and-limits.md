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

| Device type | Add | Modify (PATCH) | Remove (DELETE) | Connect / disconnect |
|---|---|---|---|---|
| **hdd** | ✅ new (`size_mb`) · ✅ attach existing (`image`) · ⚠️ `iface: nvme`, `alloc_policy: prealloc` | ✅ grow (`size_mb`) · ✅ enable/disable · ⚠️ `online_compact`, `no_fs_resize` · ❌ shrink (refused by the API, Parallels would accept silently) | ✅ detach · ✅ destroy · ✅ destroy_force | ⚠️ not exercised on a live disk |
| **cdrom** | ✅ **requires `image`** (an empty drive cannot be added) | ⚠️ `enabled` only; ISO swap not supported yet | ✅ | ❌ on a drive added while the VM was running (`409 restart_required`) · ⚠️ live device not exercised |
| **net** | ✅ **requires `net_type`** | ✅ `net_type`, `adapter_type` · ⚠️ `iface`, `mac` | ✅ | – (not applicable) |
| **serial** | ✅ `output` file · ⚠️ `socket` / `socket_mode` | ✅ `output` · ⚠️ `socket` | ✅ | – |
| **sound** | ✅ **only one per VM** (second add → `409 already_exists`) | ⚠️ `output` / `input` | ✅ (afterwards it can be added again) | – |
| **usb** | ✅ **only one per VM**; the name is the literal `usb` | ❌ Parallels does not support modifying it; only `enabled` (⚠️) is accepted | ✅ (re-adding does **not** restore its boot-order entry) | – |
| **fdd / parallel** | ❌ not supported by Parallels 27.1 (the v1 endpoint accepts them, and they always fail) | – | – | – |

## Running VMs

How each operation behaves while the VM is **running** (a stopped VM does all of this without the caveats):

| Operation on a running VM | Result |
|---|---|
| add hdd / add cdrom | accepted, **not live**: `requires_restart: true`, the device reads as `disconnected` until the guest restarts |
| add net | ❌ `409 vm_running` |
| grow hdd (`size_mb`) | ❌ `409 vm_running` (the API refuses before Parallels does) |
| remove hdd / cdrom | accepted — whether the guest notices before a restart is ⚠️ not verified |
| modify net adapter (`net_type`, `adapter_type`) | accepted, no restart notice; live effect ⚠️ not verified |
| enable / disable hdd | accepted with `requires_restart: true` |
| connect / disconnect a device that was **added while running** | ❌ `409 restart_required` |

`requires_restart` and the accompanying `warnings` entry come only from Parallels' own notice (or a `disconnected` state on a fresh add) — the API never infers a restart need from silence.

## Disks and snapshots

A disk that a snapshot references **cannot be detached or destroyed**. Plain detach and `image=destroy` both return `409 snapshot_in_use`, naming the snapshots in `stack[0].description`, and the VM is left unchanged. Options:

1. Delete the referencing snapshots first ([Snapshots API](/prl-devops-service/docs/devops/snapshots/delete/)) — the only non-destructive route.
2. `image=destroy_force&confirm=<name>` — deletes the disk files and leaves those snapshots **listed but very likely unrestorable** (restorability was not verified).

There is no non-destructive way to detach a snapshot-referenced disk.

Related disk facts, all measured:

- **Detach does not delete anything**: the `.hdd` bundle (a directory) stays inside the VM's `.pvm` folder and **accumulates**. Destroy is the operation that frees space.
- **One image, one VM**: attaching an image that another VM on the host already uses is refused with `409 image_in_use` (Parallels itself does not prevent it; the API does). ISOs may be shared.
- **Boot order is Parallels'**: adds append, removals drop entries, a re-attached OS disk lands **last**, a re-added `usb`/`sound` does not get its boot-order entry back. Every mutation returns the actual `boot_order` after the operation.

## Errors

Non-2xx answers are `models.ApiErrorResponse`: the human text in `message`, the HTTP status in `code`, the machine-readable slug in `stack[0].error`, and extra data (snapshot names, image paths, current sizes) in `stack[0].description`.

| Situation | HTTP | `stack[0].error` |
|---|---|---|
| own validation: type/enum/required/exclusive fields, bad path, shrink attempt, `destroy_force` without `confirm` | 400 | `invalid_request` |
| VM not found · device does not exist | 404 | `not_found` |
| device/singleton already exists | 409 | `already_exists` |
| disk image already attached to a VM on this host | 409 | `image_in_use` |
| disk referenced by snapshots | 409 | `snapshot_in_use` (+ snapshot names in `stack[0].description`, VM config unchanged) |
| operation refused on a running VM (net add, resize, Parallels' own refusals) | 409 | `vm_running` |
| connect/disconnect of a device pending a restart | 409 | `restart_required` |
| anything Parallels fails on that maps to none of the above | 500 | `prlctl_failed` (Parallels' stderr verbatim in the description) |
| orchestrator: host unreachable / did not answer | 502 | (message names the host) |

The orchestrator families answer these **with the host's status and body unchanged**; the orchestrator's own failures (unknown host `404`, disabled/unhealthy host `400`, unreachable host `502`) follow the same contract.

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
