---
layout: page
title: VM Devices
subtitle: Managing Virtual Machine Devices
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

# Managing Virtual Machine Devices

A **device** is a piece of virtual hardware attached to a virtual machine (VM): a hard disk (`hdd`), a CD/DVD drive (`cdrom`), a network adapter (`net`), a serial port (`serial`), the sound card (`sound`) and the (single) USB controller (`usb`).

The **v2 device API** manages those devices over REST. It is the first part of the DevOps Service API exposed under `/v2`, and it is deliberately different from the v1 way of changing hardware — `PUT /v1/machines/{id}/set`, which takes a free-form map of `prlctl` flags. With v2:

- **v1 stays and is unchanged.** Nothing about `PUT /v1/machines/{id}/set` (or the v1 device add/remove endpoints) is modified by this feature. You can keep using it.
- v2 is **typed**: one endpoint per operation, a typed request body per device type, and server-side validation before anything reaches Parallels Desktop.
- v2 **returns what happened**: the device as Parallels now knows it, the name Parallels assigned, the boot order after the operation, and a restart notice when one is needed.

Device behaviour described here was verified against Parallels Desktop `prlctl` **27.1.0 (58756)**.

## Prerequisites

1. The service installed and configured (see [Getting Started](/prl-devops-service/quick-start/)), running either on the host with Parallels Desktop or reached through the orchestrator.
2. An API token. All examples use `<YOUR_TOKEN>` as a placeholder for your Bearer token (see [How to get API token]({{ site.url }}{{ site.baseurl }}/docs/devops/restapi/reference/api_keys)).
3. A token allowed to **read** VMs (`LIST_VM` claim, reads) and to **change** them (`UPDATE_VM` claim, every mutation). When calling through the orchestrator, the corresponding orchestrator claims (`LIST` / `UPDATE`) apply.
4. A VM id or name. `{id}` accepts either, exactly like the v1 machine endpoints.

## Guides

- [Listing Devices](/prl-devops-service/docs/devops/vm-devices/list/) — what a VM has, and how to identify one device reliably.
- [Adding a Device](/prl-devops-service/docs/devops/vm-devices/add/) — disks, CD/DVD drives, network adapters, serial ports, sound, USB.
- [Modifying a Device](/prl-devops-service/docs/devops/vm-devices/modify/) — enable/disable, grow a disk, change a network adapter.
- [Removing a Device](/prl-devops-service/docs/devops/vm-devices/remove/) — detach vs destroy, and the snapshot restriction.
- [Connecting and Disconnecting](/prl-devops-service/docs/devops/vm-devices/connect/) — attaching/detaching a CD image or disk at runtime.
- [Behaviour and Limits](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/) — the full support matrix, running-VM rules, error contract, and everything that does not work.

## At a glance

| Mark | Meaning |
|---|---|
| ✅ | verified against `prlctl` 27.1.0 |
| ⚠️ | accepted by `prlctl` but not exercised in our testing — treat as *should work* |
| ❌ | refused or not supported |

What you can do with each device type (the per-option detail, with an evidence mark on every row, is in [Behaviour and Limits](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#support-matrix)):

| Device | Add | Modify | Remove | Connect / disconnect |
|---|---|---|---|---|
| **hdd** | ✅ new (`size_mb`)<br>✅ attach existing (`image`) | ✅ grow<br>✅ enable / disable<br>❌ shrink | ✅ detach<br>✅ destroy<br>✅ destroy_force | ⚠️ not exercised on a live disk |
| **cdrom** | ✅ needs `image` | ⚠️ enable / disable only<br>❌ ISO swap (not yet) | ✅ | ❌ if added while the VM was running (restart first)<br>⚠️ live drive not exercised |
| **net** | ✅ needs `net_type` | ✅ `net_type`, `adapter_type`<br>⚠️ `iface`, `mac` | ✅ | n/a |
| **serial** | ✅ `output` file<br>⚠️ `socket` | ✅ `output` | ✅ | n/a |
| **sound** | ✅ one per VM | ⚠️ `output`, `input` | ✅ | n/a |
| **usb** | ✅ one per VM | ❌ not supported by Parallels | ✅ | n/a |
| **fdd / parallel** | ❌ not supported by Parallels 27.1 | n/a | n/a | n/a |

On a **running** VM:

| Request | Result |
|---|---|
| add hdd / cdrom | accepted, takes effect after a restart (`requires_restart: true`) |
| add net | refused: `409 vm_running` |
| grow a disk | refused: `409 vm_running` |
| remove hdd / cdrom | accepted |
| change a net adapter | accepted |

The complete list, including what the guest sees, is in [Behaviour and Limits](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#running-vms).

Two facts to know before you start:

- **You do not choose device names.** Parallels assigns the lowest free name (`hdd1`, `net0`, …) and names are **recycled** after a delete, so `hdd1` today may be a different disk tomorrow. Identify devices like this:

  | Device | Identify it by |
  |---|---|
  | hdd, cdrom | `image` (the path) |
  | net | `mac` |
  | sound, usb | the name never changes (one per VM) |

- **A disk referenced by a snapshot cannot be detached or destroyed** without force. This is a Parallels Desktop restriction, not an API choice. See [Removing a Device](/prl-devops-service/docs/devops/vm-devices/remove/#disks-referenced-by-a-snapshot).

## Endpoints

All operations exist on the host and are mirrored on the orchestrator, which forwards to the host and returns its answer unchanged. `{id}` is a VM id or name; `{name}` is a device name such as `hdd1`.

| Operation | Method | Host path | Required claim |
|---|---|---|---|
| List devices | `GET` | `/v2/machines/{id}/devices` | `LIST_VM` |
| Get one device | `GET` | `/v2/machines/{id}/devices/{name}` | `LIST_VM` |
| Add | `POST` | `/v2/machines/{id}/devices` | `UPDATE_VM` |
| Modify | `PATCH` | `/v2/machines/{id}/devices/{name}` | `UPDATE_VM` |
| Remove | `DELETE` | `/v2/machines/{id}/devices/{name}` | `UPDATE_VM` |
| Connect | `POST` | `/v2/machines/{id}/devices/{name}/connect` | `UPDATE_VM` |
| Disconnect | `POST` | `/v2/machines/{id}/devices/{name}/disconnect` | `UPDATE_VM` |

On the orchestrator, every row above exists under two route families:

| Family | Path prefix | How the host is chosen |
|---|---|---|
| By VM | `/v2/orchestrator/machines/{id}/devices` | resolved from the VM |
| By host and VM | `/v2/orchestrator/hosts/{id}/machines/{vmId}/devices` | the host you name; the VM must be on it |

The orchestrator routes use the orchestrator claims `LIST` (reads) and `UPDATE` (writes).

Machine-readable reference: the [REST API reference](/prl-devops-service/docs/devops/restapi/) generated from the OpenAPI (swagger) document lists every request and response schema.
