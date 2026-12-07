---
layout: page
title: Modify Device
subtitle: Enabling, disabling and changing Virtual Machine devices
menubar: docs_devops_menu
show_sidebar: false
---

# Modifying a Device

Check [Prerequisites](/prl-devops-service/docs/devops/vm-devices/#prerequisites) before modifying devices.

**Endpoint:**
`PATCH /v2/machines/{id}/devices/{name}`

Orchestrator equivalents (responses are identical):
`PATCH /v2/orchestrator/machines/{id}/devices/{name}` and
`PATCH /v2/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}`.

**Description:**
Changes fields of an existing device, and/or enables and disables it. The body is partial: send only what you want to change, plus the per-type sub-object carrying the changed fields. `{name}` is the device name as currently read from the VM (`hdd1`, `net0`, `usb`, …) — an unknown name is `404 not_found`, and the API checks the live configuration before calling Parallels.

**Example Request (disable a disk):**
```bash
curl -X PATCH "https://api.example.com/v2/machines/qa-1/devices/hdd1" \
     -H "Authorization: Bearer <YOUR_TOKEN>" \
     -H "Content-Type: application/json" \
     -d '{ "enabled": false }'
```

**Output Reference (`VmDeviceMutationResponse`, HTTP 200):**
```json
{
  "operation": "set",
  "vm_id": "0E5C7C27-8A55-4D0F-B4A9-F00DEADBEEF",
  "vm_state": "stopped",
  "device": {
    "name": "hdd1",
    "type": "hdd",
    "enabled": false,
    "state": "connected",
    "port": "sata:1",
    "image": "/Users/me/Parallels/qa-1.pvm/harddisk1.hdd",
    "disk_type": "expand",
    "size_mb": 1024
  },
  "boot_order": "cdrom0 hdd0 hdd1",
  "requires_restart": true,
  "warnings": [ "The changes will take effect after you restart the virtual machine." ]
}
```

## Enable / disable (any type)

`{ "enabled": true }` or `{ "enabled": false }`. On a running VM this is accepted with `requires_restart: true` — the change lands in the VM configuration, the guest sees it on restart.

## Growing a disk (hdd)

```json
{ "hdd": { "size_mb": 2048 } }
```

- **Disks can only grow.** A `size_mb` smaller than the current size is refused with `400 invalid_request` before anything is attempted — Parallels accepts silent shrinking and this API will not let you lose data that way.
- **The VM must be stopped**: resizing a running VM is `409 vm_running`.
- `no_fs_resize: true` skips the guest filesystem resize; `online_compact` (⚠️ not exercised) compacts the disk.
- Changing a disk's interface or position is not supported — [remove it and add it again](/prl-devops-service/docs/devops/vm-devices/remove/#recipes) with the desired options.

## Changing a network adapter (net)

```json
{ "net": { "net_type": "host_only", "adapter_type": "e1000" } }
```

`net_type`, `iface`, `mac` (explicit address), `adapter_type` (`virtio` | `e1000` | `rtl`). The MAC is preserved unless you give one. ⚠️ `iface` and `mac` changes are accepted by Parallels but were not exercised in our testing.

## Serial output and sound (serial, sound)

```json
{ "serial": { "output": "/Users/me/logs/qa-1-serial.log" } }
{ "sound": { "output": "default", "input": "default" } }
```

Serial can also switch to a socket (`{ "serial": { "socket": "tcp://…", "socket_mode": "server" } }`, ⚠️ not exercised). Sound `output`/`input` are ⚠️ not exercised.

## What cannot be modified

- **cdrom** — only `enabled`: the patch body has no cdrom fields, so swapping the ISO of a drive is not supported yet (remove and add the drive instead, or use [connect/disconnect](/prl-devops-service/docs/devops/vm-devices/connect/) with an already-present image). Sending an `hdd`, `net`, `serial` or `sound` sub-object against a `cdrom` device is `400 invalid_request` — the sub-object must match the device's type.
- **usb** — only `enabled` (⚠️ enable/disable of the USB controller was not exercised). Any sub-object against `usb` is `400 invalid_request`; an empty body is rejected as well.

**Errors:** `400 invalid_request` · `404 not_found` (VM or device) · `409 vm_running` (resize, or Parallels refusing on a running VM) · `409 already_exists` (e.g. setting a MAC another adapter owns). See the [error table](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#errors).
