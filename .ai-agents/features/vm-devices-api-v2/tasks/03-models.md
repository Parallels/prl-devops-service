# Task 03 — Models, enums, mapper, `Hardware` serial

**Depends on: nothing · blocks: 04, 05 · size: M · all pure, no prlctl**

## Files

| File | Contents |
|---|---|
| `src/models/vm_device.go` (new) | request/response DTOs, enums, `Validate()` |
| `src/models/vm_device_mapper.go` (new) | request-spelling ↔ read-back mapper; `Hardware` → `[]VmDevice` |
| `src/models/virtual_machines.go` | add `Serials map[string]Serial` to `Hardware` (+ `Serial` struct, regex, codec) |
| `src/mappers/virtual_machine_hardware.go` | keep API↔data `Hardware` mapping in step (it copies `Extras` at `:51` and `:100`; check whether `data/models` also needs the new field) |
| `src/models/vm_device_test.go`, `…_mapper_test.go` | table tests |

## DTOs (spec: plan §3)

`VmDeviceAddRequest{Type; Hdd *HddAdd; Cdrom *CdromAdd; Net *NetAdd; Serial *SerialAdd; Sound *SoundAdd}` — exactly the object
matching `Type` may be set; `usb` has none. `VmDevicePatchRequest{Enabled *bool; Hdd *HddPatch; Net *NetPatch; Serial *SerialPatch; Sound *SoundPatch}`.
`VmDeviceRemoveQuery{Image string; Confirm string}`. `VmDevice`, `VmDeviceList`, `VmDeviceMutationResponse{Operation, VmID, VmState, Device *VmDevice, Removed *RemovedDevice, BootOrder, RequiresRestart bool, Warnings []string}`.
JSON names exactly as in plan §3.4.

## `Validate()` rules (all return `errors.NewWithCodef(400, …)` / like neighbours)

| Type | Rules |
|---|---|
| any | `type` ∈ `hdd cdrom net serial sound usb`; the matching sub-object present/absent as required; unknown extra sub-objects → 400 |
| `hdd` | exactly one of `size_mb`(>0) / `image`; with `image`: `size_mb`, `disk_type`, `split`, `alloc_policy` **forbidden**; enums: `disk_type` `expand\|plain`, `iface` `ide\|scsi\|sata\|nvme`, `subtype` `buslogic\|lsi-spi\|lsi-sas`, `alloc_policy` `prealloc\|sparse`; `position` ≥ 0 |
| `cdrom` | `image` required; `iface` `ide\|scsi\|sata`; `subtype` as above |
| `net` | `net_type` required ∈ `shared\|bridged\|host_only`; `adapter_type` ∈ `virtio\|e1000\|rtl`; `mac` = `auto` or `^([0-9A-Fa-f]{2}[:-]?){5}[0-9A-Fa-f]{2}$` |
| `serial` | exactly one of `output` / `socket`; `socket_mode` only with `socket`, ∈ `server\|client` |
| every free string | **must not start with `-`** (it becomes one argv element; no flag smuggling), no control characters/newlines |
| paths | syntax only here (non-empty, absolute, no NUL); canonicalisation/roots are the service's job (card 05, G4) |
| patch | at least one field; `hdd.size_mb` > 0; `enabled` allowed for every type except as noted in plan §3.2 |
| remove query | `image` ∈ `detach\|destroy\|destroy_force` (default `detach`); `confirm` only meaningful with `destroy_force` |

## Enum mapper (F11) — one place, tested both directions

| Request value | prlctl argument | Read-back in `Hardware` |
|---|---|---|
| `net_type: host_only` | `--type host-only` | `type: "host"` |
| `net_type: shared / bridged` | same | `shared` / `bridged` (**`bridged` read-back unverified, E-check in card 09**) |
| `disk_type: expand` | `--type expand` | `type: "expanded"` |
| `disk_type: plain` | `--type plain` | `plain` (verified, E10) |
| `adapter_type` | `--adapter-type` | field **`card`** |
| `online_compact: true/false` | `--online-compact on/off` | `online-compact: "on"/"off"` |
| `size_mb` | `--size <MB>` | `size: "128Mb"` → int via `helpers.GetSizeByteFromString` + `ConvertByteToMegabyte` |

## `Hardware` → devices

`Hardware.Hdds/CdRoms/Nets/Sounds` exist; **`serial` does not** (falls into `Extras`; `hardwareDeviceKey` regex at `virtual_machines.go:~108` excludes it). Add:
`Serial{Enabled bool; Output string; Socket string; SocketMode string; State string}` (field names from the observed JSON: `enabled`, `output`, `state`), regex `^(hdd|cdrom|net|serial|sound|fdd)[0-9]+$`,
Unmarshal/Marshal in the existing flat codec, and make sure an unknown key still lands in `Extras` verbatim. `usb` is `Hardware.USB` (`Expiration{Enabled}`), **not** a map: `HardwareToDevices` emits it as `{name:"usb", type:"usb"}`.
Output ordering: deterministic (type order hdd, cdrom, net, serial, sound, usb; then numeric index) so tests and clients are stable.
Keep `fdd` in the read path (v1 behaviour) but it is **not** creatable in v2 (E8).

## Tests

- Validate: every row above, positive and negative, including `-`-prefixed values and the hdd exclusivity matrix.
- Mapper: round-trip each enum; unknown read-back (`"bridged"` unseen) passes through unchanged rather than erroring.
- Hardware codec: **fixture = the verbatim `Hardware` JSON in experiments.md** (E13 round: `hdd0..3`, `cdrom0`, `net0`, `net1`, `serial0`, `sound0`, `usb`) decodes to the typed maps and re-encodes byte-compatible; a `serial0` no longer appears in `Extras`.
- `HardwareToDevices` against that fixture: names, order, `usb` singleton, sizes.

## Done when

`go test ./models/... ./mappers/...` green; `make build` passes; no change to the v1 JSON output of `GET /v1/machines` except `serial*` devices now being typed rather than in `Extras` (**verify with a before/after diff of a VM that has a serial port and say so in the CHANGELOG** — if that is unacceptable, keep serials in `Extras` and parse them only inside `HardwareToDevices`).
