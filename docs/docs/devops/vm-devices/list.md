---
layout: page
title: List Devices
subtitle: Reading the devices of a Virtual Machine
menubar: docs_devops_menu
show_sidebar: false
---

# Listing Devices

Check [Prerequisites](/prl-devops-service/docs/devops/vm-devices/#prerequisites) before listing devices.

**Endpoints:**
`GET /v2/machines/{id}/devices` — all devices
`GET /v2/machines/{id}/devices/{name}` — one device (404 if it does not exist)

Orchestrator equivalents (responses are identical):
`GET /v2/orchestrator/machines/{id}/devices[/{name}]` and
`GET /v2/orchestrator/hosts/{id}/machines/{vmId}/devices[/{name}]`.

**Description:**
Returns the devices of the VM, normalised from Parallels Desktop's own view of the VM configuration, together with the VM's boot order and state. The read is live — it asks Parallels Desktop for the VM's current hardware, so it reflects changes made outside this API too.

**Example Request:**
```bash
curl -X GET "https://api.example.com/v2/machines/qa-1/devices" \
     -H "Authorization: Bearer <YOUR_TOKEN>"
```

**Output Reference (`VmDeviceList`):**
```json
{
  "devices": [
    {
      "name": "hdd0",
      "type": "hdd",
      "enabled": true,
      "state": "connected",
      "port": "sata:0",
      "image": "/Users/me/Parallels/qa-1.pvm/harddisk0.hdd",
      "disk_type": "expand",
      "size_mb": 40960
    },
    {
      "name": "net0",
      "type": "net",
      "enabled": true,
      "mac": "5C:8C:3F:11:22:33",
      "net_type": "shared",
      "adapter_type": "virtio"
    }
  ],
  "boot_order": "cdrom0 hdd0",
  "vm_state": "stopped"
}
```

## What the fields mean

- **`name`** — the device key Parallels uses (`hdd0`, `cdrom1`, `net0`, `serial0`, `sound0`, `usb`). It is what you pass to `PATCH`/`DELETE`/`connect` — but see the warning below.
- **`type`** — `hdd`, `cdrom`, `net`, `serial`, `sound`, `usb`. (`fdd` and `parallel` are not supported by Parallels 27.1 and never appear.)
- **`enabled`** — whether the device is enabled in the VM configuration. A disabled device still exists.
- **`state`** — `connected` / `disconnected` for connectable devices (hdd, cdrom).
- **`image`** — host path of the disk bundle or ISO (hdd, cdrom). The reliable identity of a disk.
- **`mac`**, **`net_type`**, **`adapter_type`** — network adapter identity and configuration. `net_type` uses the request spellings `shared`, `bridged`, `host_only`.
- **`boot_order`** — the VM's actual boot order, device names separated by spaces. Every mutation endpoint returns it **after** the change.
- **`vm_state`** — the VM state the read was taken at (`running`, `stopped`, …).

## Names are recycled — identify devices by image or MAC

Parallels reuses the lowest free device name: delete `hdd1` and the next disk you add is called `hdd1`, even if it is a completely different disk. A name you stored earlier may therefore point at something else entirely.

When you need to recognise a device again, match on:

- **`image`** for disks and CD/DVD drives (the path is unique per disk bundle; several VMs must **not** share one disk image, and the API refuses it),
- **`mac`** for network adapters (the MAC survives re-adds only if you set it explicitly; `auto` gives a new one).

A practical pattern: `GET /v2/machines/{id}/devices`, find the entry whose `image` ends with the disk you added, take its current `name`, and use that name for the next operation.

**Errors:** unknown VM → `404` with `not_found`; the orchestrator additionally answers `404` for an unknown host and `400` for a disabled or unhealthy host. See the [error table](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#errors).
