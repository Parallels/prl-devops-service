---
layout: page
title: Remove Device
subtitle: Detaching and destroying Virtual Machine devices
menubar: docs_devops_menu
show_sidebar: false
---

# Removing a Device

Check [Prerequisites](/prl-devops-service/docs/devops/vm-devices/#prerequisites) before removing devices.

**Endpoint:**
`DELETE /v2/machines/{id}/devices/{name}?image=<mode>`

Orchestrator equivalents (responses are identical):
`DELETE /v2/orchestrator/machines/{id}/devices/{name}` and
`DELETE /v2/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}`.

**Description:**
Removes one device from the VM. For hard disks the `image` query parameter decides what happens to the disk **files**; for every other type the only accepted value is the default `detach` (any other value → `400 invalid_request`). The response is a body, not an empty `204`: it carries the removed device, where its files went, and the boot order after the removal.

**Example Request (remove a disk, keep its files):**
```bash
curl -X DELETE "https://api.example.com/v2/machines/qa-1/devices/hdd1" \
     -H "Authorization: Bearer <YOUR_TOKEN>"
```

**Output Reference (`VmDeviceMutationResponse`, HTTP 200):**
```json
{
  "operation": "remove",
  "vm_id": "0E5C7C27-8A55-4D0F-B4A9-F00DEADBEEF",
  "vm_state": "stopped",
  "device": null,
  "removed": {
    "name": "hdd1",
    "type": "hdd",
    "image": "/Users/me/Parallels/qa-1.pvm/harddisk1.hdd",
    "image_deleted": false
  },
  "boot_order": "cdrom0 hdd0",
  "requires_restart": false,
  "warnings": []
}
```

`removed.image` is the path of the disk bundle, so a detached disk can be found and re-attached later.

## Detach vs destroy (hdd)

| `?image=` | Device removed | Disk files | Notes |
|---|---|---|---|
| omitted / `detach` | yes | **kept** | the `.hdd` bundle stays in the VM's `.pvm` folder |
| `destroy` | yes | **deleted** | refused (`409 snapshot_in_use`) if any snapshot references the disk |
| `destroy_force` (requires `&confirm=<name>`) | yes | **deleted** | deletes anyway even with snapshots — see below |

- **Detach does not free any space.** The detached bundle remains inside the VM's `.pvm` bundle and accumulates. To reclaim the space you must eventually remove it with `image=destroy` (from the detached device's `removed.image` path you can spot what is lying around).
- `destroy_force` exists for the snapshot-blocked case; `confirm` must equal the device name (`400` otherwise).
- Removing devices other than `hdd` — `DELETE /v2/machines/{id}/devices/cdrom1` — is a plain detach of the drive; its ISO file is never touched.

## Disks referenced by a snapshot

**A disk that a snapshot references cannot be detached or destroyed safely.** Both plain detach and `image=destroy` fail with:

```json
{
  "message": "this disk is in use by the following snapshots",
  "code": 409,
  "stack": [ { "error": "snapshot_in_use", "description": "before-upgrade, test-run" } ]
}
```

and the VM is left **unchanged**. Your options:

1. **Delete the snapshots that reference the disk first** (with the [Snapshots API](/prl-devops-service/docs/devops/snapshots/delete/)), then detach or destroy normally. This is the only non-destructive route.
2. `?image=destroy_force&confirm=<name>` — deletes the disk files **and leaves every snapshot that referenced the disk listed but very likely unrestorable**. Parallels does not warn again; whether such a snapshot can still be restored was not verified.

There is no way to detach a snapshot-referenced disk while keeping it attachable elsewhere.

## Recipes

**Detach a disk and re-attach it later** — detach returns the path; re-attach with it:

```bash
curl -X DELETE "https://api.example.com/v2/machines/qa-1/devices/hdd1" \
     -H "Authorization: Bearer <YOUR_TOKEN>"
# removed.image = /Users/me/Parallels/qa-1.pvm/harddisk1.hdd

curl -X POST "https://api.example.com/v2/machines/qa-1/devices" \
     -H "Authorization: Bearer <YOUR_TOKEN>" \
     -H "Content-Type: application/json" \
     -d '{ "type": "hdd", "hdd": { "image": "/Users/me/Parallels/qa-1.pvm/harddisk1.hdd" } }'
```

**Move a disk to another VM** — detach from the first VM (keep the files!), then attach by `image` on the second. **Never attach one disk image to two VMs at once** — the API refuses with `409 image_in_use` because Parallels itself does not, and shared writable disks corrupt. If the disk has snapshots on the old VM, delete them first (see above).

**Free the space of a detached disk** — a detached bundle sits inside the `.pvm` folder until it is destroyed, and the API only sees **attached** devices. Best practice: destroy while still attached (`?image=destroy`) instead of detaching, if you do not plan to re-attach. A bundle that is already detached and attached to no VM is outside this API's reach — it must be deleted from the VM's `.pvm` folder at the filesystem level (`harddiskN.hdd`), which is exactly the accumulation trap detach creates.

## Side effects on the boot order

Parallels drops a removed device from the boot order; re-adding it does **not** restore its old position — a re-attached disk (including an OS disk) is appended **last**, so an OS disk removed and re-added may no longer boot first. Adjust the boot order in the guest firmware settings, or remove and re-add until the order suits you. Re-adding a removed `usb` or `sound` device does not restore their boot-order entries either.

**Errors:** `404 not_found` (VM or device) · `400 invalid_request` (`image` mode wrong for the type, `destroy_force` without matching `confirm`) · `409 snapshot_in_use` · `409 vm_running` when Parallels refuses while the VM runs. See the [error table](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/#errors).
