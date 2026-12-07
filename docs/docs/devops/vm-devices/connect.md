---
layout: page
title: Connect Disconnect
subtitle: Connecting and disconnecting Virtual Machine devices at runtime
menubar: docs_devops_menu
show_sidebar: false
---

# Connecting and Disconnecting Devices

Check [Prerequisites](/prl-devops-service/docs/devops/vm-devices/#prerequisites) before connecting or disconnecting devices.

**Endpoints:**
`POST /v2/machines/{id}/devices/{name}/connect`
`POST /v2/machines/{id}/devices/{name}/disconnect`

Orchestrator equivalents (responses are identical):
`POST /v2/orchestrator/machines/{id}/devices/{name}/connect|disconnect` and
`POST /v2/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}/connect|disconnect`.

**Description:**
Connects or disconnects a connectable device — typically mounting or unmounting a CD/DVD image, or disabling the connection of a disk without removing the device. The device must exist in the VM's live configuration (`404` otherwise) and the VM's current state is returned alongside the result.

**Example Request (mount an ISO into an existing drive):**
```bash
curl -X POST "https://api.example.com/v2/machines/qa-1/devices/cdrom0/connect" \
     -H "Authorization: Bearer <YOUR_TOKEN>"
```

**Output Reference (`VmDeviceMutationResponse`, HTTP 200):**
```json
{
  "operation": "connect",
  "vm_id": "0E5C7C27-8A55-4D0F-B4A9-F00DEADBEEF",
  "vm_state": "running",
  "device": {
    "name": "cdrom0",
    "type": "cdrom",
    "enabled": true,
    "state": "connected",
    "port": "ide:0",
    "image": "/Users/me/iso/tools.iso"
  },
  "boot_order": "cdrom0 hdd0",
  "requires_restart": false,
  "warnings": []
}
```

## What is verified and what is not

The API verifies — before calling Parallels Desktop — that the device **name is well-formed and exists** in the VM's live hardware, that the VM exists, and (for the orchestrator routes) that the host is enabled and healthy. It also serialises mutations per VM, so two concurrent requests for the same VM never interleave.

The API does **not** pre-verify the Parallels-side preconditions; those are answered by Parallels itself and mapped to the [error contract](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#errors):

- Connecting a device that was **added while the VM was running** fails with `409 restart_required` — the device is not visible to the runtime until the guest restarts. This was measured on CD/DVD drives; the same applies to disks added while running.
- Connect/disconnect behaviour on a **live** (VM-running, device-pre-existing) drive or disk is ⚠️ accepted by Parallels but was not exercised in our testing — expect Parallels' own verdict, surfaced faithfully.

**Errors:** `404 not_found` · `409 restart_required` · `409 vm_running` (Parallels refusing while running) · `400 invalid_request`. See the [error table](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#errors).
