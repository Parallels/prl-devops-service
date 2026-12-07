---
layout: page
title: Add Device
subtitle: Adding disks, drives, adapters and ports to a Virtual Machine
menubar: docs_devops_menu
show_sidebar: false
---

# Adding a Device

Check [Prerequisites](/prl-devops-service/docs/devops/vm-devices/#prerequisites) before adding devices.

**Endpoint:**
`POST /v2/machines/{id}/devices`

Orchestrator equivalents (responses are identical):
`POST /v2/orchestrator/machines/{id}/devices` and
`POST /v2/orchestrator/hosts/{id}/machines/{vmId}/devices`.

**Description:**
Adds one device to the VM. The body carries a `type` discriminator plus exactly one matching sub-object (`hdd`, `cdrom`, `net`, `serial`, `sound`; `usb` takes none). On success you get **201** and, in the response, the device **as Parallels assigned it** — including its name, which you cannot choose. Adding is synchronous: the disk exists by the time the response arrives.

**You cannot choose the device name.** Parallels assigns the lowest free name (`hdd1`, `net1`, …) and rejects explicit names. The assigned name is returned as `device.name`.

**Example Request (new 1 GB expanding disk):**
```bash
curl -X POST "https://api.example.com/v2/machines/qa-1/devices" \
     -H "Authorization: Bearer <YOUR_TOKEN>" \
     -H "Content-Type: application/json" \
     -d '{
           "type": "hdd",
           "hdd": { "size_mb": 1024, "disk_type": "expand" }
         }'
```

**Output Reference (`VmDeviceMutationResponse`, HTTP 201):**
```json
{
  "operation": "add",
  "vm_id": "0E5C7C27-8A55-4D0F-B4A9-F00DEADBEEF",
  "vm_state": "stopped",
  "device": {
    "name": "hdd1",
    "type": "hdd",
    "enabled": true,
    "state": "connected",
    "port": "sata:1",
    "image": "/Users/me/Parallels/qa-1.pvm/harddisk1.hdd",
    "disk_type": "expand",
    "size_mb": 1024
  },
  "boot_order": "cdrom0 hdd0 hdd1",
  "requires_restart": false,
  "warnings": []
}
```

`boot_order` is the VM's boot order **after** the operation — new hard disks and CD/DVD drives are appended to it by Parallels.

## Disk (hdd)

Two mutually exclusive shapes — exactly one of `size_mb` (new disk) or `image` (attach an existing disk bundle):

```json
{ "type": "hdd", "hdd": { "size_mb": 1024, "disk_type": "expand", "split": false, "iface": "sata" } }
```

- `size_mb` (required for a new disk) · `disk_type`: `expand` (thin, default) or `plain` · `split` · `iface`: `ide` | `scsi` | `sata` | `nvme` · `position`, `subtype`, `online_compact`, `alloc_policy` (`prealloc` | `sparse`).
- ⚠️ `iface: nvme` and `alloc_policy` are accepted by Parallels but were not exercised in our testing.

```json
{ "type": "hdd", "hdd": { "image": "/Users/me/disks/data.hdd" } }
```

- Attaches an **existing** disk bundle by host path. With `image`, the fields `size_mb`, `disk_type`, `split` and `alloc_policy` are **forbidden** — they are recovered from the image itself.
- The path must be absolute; the image must exist; it must not already be attached to any VM on this host (`409 image_in_use` — Parallels itself does not prevent it, the API does). See [image paths](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#image-paths).

## CD/DVD drive (cdrom)

```json
{ "type": "cdrom", "cdrom": { "image": "/Users/me/iso/ubuntu.iso" } }
```

- `image` is **required** — you cannot add an empty drive; give it an ISO to start with (`.iso`, `.cue`, `.ccd`, `.dmg`). Attaching a host optical device is not supported yet.
- `iface`, `position`, `subtype` optional.

## Network adapter (net)

```json
{ "type": "net", "net": { "net_type": "bridged", "adapter_type": "virtio" } }
```

- `net_type` is **required**: `shared` | `bridged` | `host_only`.
- `mac`: `auto` (default) or an explicit address · `iface` (port), `adapter_type`: `virtio` | `e1000` | `rtl`.
- IP/DHCP/gateway options are not exposed — configuring the address inside the guest needs Parallels Tools and is deferred.

## Serial port (serial)

```json
{ "type": "serial", "serial": { "output": "/Users/me/logs/qa-1-serial.log" } }
```

- Exactly one of `output` (a host file) or `socket` (`socket_mode`: `server` | `client`, ⚠️ not exercised). Mapping to a host serial device is not supported yet.

## Sound card (sound) and USB (usb)

```json
{ "type": "sound", "sound": { "output": "default" } }
{ "type": "usb" }
```

- Both are **singletons**: one per VM. Adding a second one returns `409 already_exists`. The USB device's name is the literal `usb`.

## Adding to a running VM

Adding a disk or CD drive to a **running** VM is accepted, but the guest does not see it until it restarts: the response carries `requires_restart: true` and the device is `disconnected` until then. Adding a **network adapter** to a running VM is refused: `409 vm_running`. Resizing is also refused while running. Full table: [Behaviour and Limits](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#running-vms).

**Errors:** `400 invalid_request` (missing/forbidden fields, bad enum, bad path) · `404 not_found` (VM) · `409 already_exists` (singleton present) · `409 image_in_use` · `409 vm_running`. See the [error table](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#errors).
