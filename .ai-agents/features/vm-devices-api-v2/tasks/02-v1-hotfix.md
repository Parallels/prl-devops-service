# Task 02 — v1 hotfix: `device/remove`

**Conditional on decision O1 · depends on: nothing · size: S · can ship before everything else**

The customer's literal bug. v1 validates `device/remove` and never handles it.
This card changes **only** behaviour that currently returns an error; nothing that works today changes.

## Interim answer for the customer (valid today, no code)

Works on a **stopped** VM (E3): group `cmd`, operation `set`, flag `detach-only`, option `device-del=<name>`:

```json
{ "operations": [ { "group": "cmd", "operation": "set",
    "flags": ["detach-only"], "options": [ { "flag": "device-del", "value": "hdd1" } ] } ] }
```

→ `prlctl set <id> --detach-only --device-del hdd1`. Limits: stopped VM only (`RunCustomCommand`, `main.go:2777`), and it
**fails (255) if a snapshot references the disk** — that limit is prlctl's, not ours (F5).

## Files

| File | Change |
|---|---|
| `src/serviceprovider/parallelsdesktop/main.go:2254-2308` | add `case "remove":` to `SetVmDeviceOperation` |
| `src/models/virtual_machine_config.go:137-146` | group `device`: also accept `connect` (handled in `main.go:2293`, rejected by validation today) |
| `src/serviceprovider/parallelsdesktop/vm_devices_v1.go` (new) | small pure helper `buildV1DeviceDelArgs(name string, flags []string) ([]string, error)` + test |
| `CHANGELOG.md` | `fix:` entry |

## Behaviour

- `remove`: `op.Value` = device name (`hdd1`, `net1`, `cdrom1`, `serial0`, `sound0`, `usb`) → `--device-del <name>`.
  Name must match `^(hdd|cdrom|net|serial|sound)[0-9]+$` or equal `usb`; else `ErrConfigInvalidOperation`-style 400.
- Image handling via **`flags` only**, allow-list: `detach-only` (default if none), `destroy-image`, `destroy-image-force`.
  **Any other flag or any `options` on `remove` → 400.** At most one image flag.
- Do **not** reuse `op.GetCmdArgs()` blindly for `remove`: that is the free-form passthrough (D5) and would let a request smuggle other prlctl flags.
- Keep `add` as is (sending the type is correct, E1). Do not touch `network`/`ConfigureVm` flow here (D6/D7 are separate issues).

## Tests (table-driven, no prlctl)

`buildV1DeviceDelArgs`: default → `["--device-del","hdd1"]`; `detach-only`; `destroy-image`; `destroy-image-force`;
two image flags → error; unknown flag → error; bad name (`foo`, `hdd`, `../x`, `-hdd1`) → error; `usb` ok.
Validation: `device/connect` now passes; `device/remove` still passes.

## Done when

- `go test ./models/... ./serviceprovider/parallelsdesktop/...` green; `make build` passes.
- Manual, on the throwaway VM: `remove` with `detach-only` removes the device and keeps the `.hdd`; with `destroy-image` deletes it; against a snapshot-referenced disk returns the prlctl error, not a panic (the error text comes back via stderr, E9).
- CHANGELOG states plainly: remove implemented; **detach is refused by prlctl when a snapshot references the disk**.
