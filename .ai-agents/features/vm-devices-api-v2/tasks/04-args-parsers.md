# Task 04 — Argv builders, output parsers, error classifier

**Depends on: 03 · blocks: 05 · size: M · all pure functions, fixtures taken from real prlctl output**

Everything that touches prlctl **text** lives here and nowhere else, so prlctl wording drift is a one-file fix.

## Files

| File | Contents |
|---|---|
| `src/serviceprovider/parallelsdesktop/vm_devices_args.go` | argv builders |
| `src/serviceprovider/parallelsdesktop/vm_devices_parse.go` | success parsers + error classifier |
| `…_args_test.go`, `…_parse_test.go` | table tests; follow `execute_command_test.go` (`buildExecArgs`) |

## Argv builders (return `[]string` **after** `set <vmId>`; the caller adds `set`, id, and `AsUser`)

| Op | Argv |
|---|---|
| add hdd | `--device-add hdd [--size N] [--type expand\|plain] [--split] [--iface X] [--position N] [--subtype X] [--online-compact on\|off] [--alloc-policy X] [--image P]` |
| add cdrom | `--device-add cdrom --image P [--iface X] [--position N] [--subtype X]` |
| add net | `--device-add net --type shared\|bridged\|host-only [--iface X] [--mac M] [--adapter-type X]` |
| add serial | `--device-add serial --output P` **or** `--socket S [--socket-mode server\|client]` |
| add sound | `--device-add sound [--output X] [--input Y]` |
| add usb | `--device-add usb` |
| set | `--device-set <name> [--enable\|--disable] <per-type options>`; hdd: `--size N [--no-fs-resize] [--online-compact on\|off]` |
| del | `--device-del <name> [--detach-only\|--destroy-image\|--destroy-image-force]` (E3: order is not significant) |
| connect / disconnect | `--device-connect <name>` / `--device-disconnect <name>` |

Rules: every value is **one argv element** (never joined, never through a shell); the type word for `add` is the literal type, **never a name** (E1); `host_only` is
translated to `host-only` here via the mapper; bools that prlctl wants as `on/off` or `yes/no` follow the help text in `prlctl-matrix.md`. No generic "extra flags".

## Success parsers (operate on **stdout**; success is decided by exit code, these only extract)

| Parser | Regex (multiline) | Gives | Fixture (verbatim, experiments.md) |
|---|---|---|---|
| `ParseCreated` | `^Created (\S+) \(\+\)` | device name (`hdd1`, `net1`, `serial0`, `sound0`, `usb`) | E1a, E13 |
| `ParseConfigured` | `^Configured (\S+) \((\+\|-)\)` | name + enabled flag | E13 (`hdd3 (-)`) |
| `ParseRemoved` | `^Remove the (\S+) device\.` | name | E3 |
| `HasRestartNotice` | contains `The changes will take effect after you restart the virtual machine` | bool | E6 |
| `CreatedDisconnected` | the `Created …` line contains `state=disconnected` | bool | E6 (hdd, cdrom on running VM) |

Take the **last** `Created`/`Configured` line (some ops print a `Creating …` / `Configure …` line first, and the serial set prints `Creating serial0 (+)` before `Configured`).
Progress lines print **even when the op then fails** (E6 net, E5a) → parsers never imply success.

## Error classifier — `ClassifyPrlctlError(exitCode int, stderr, stdout string) PrlctlError{Kind, Message, Detail}`

Read **stderr first** (E9: all error text is there); fall back to stdout only to enrich. Table = plan §3.5. Kinds:
`NotFound` (exit 1 + `does not exist`), `AlreadyExists` (`already exists`), `ImageInUse` (`specified source is already used`), `SnapshotInUse`
(`in use by the following snapshots: <names>` — extract the names after the colon, trim the trailing `.`), `VmRunning`
(`cannot be added or removed while the virtual machine is running` / `virtual machine is busy` / `currently running`), `RestartRequired`
(`Failed to connect device:` / `Failed to disconnect device:` containing the restart notice), `InvalidParameter`
(`incorrect parameter for --device-add` / `parameter is not specified` / `device type is not specified`), `Unknown` (anything else, exit ≠ 0).
Order matters (RestartRequired before Unknown; VmRunning before generic). **Never** use disk numbers from messages (`Hard Disk 2`).

## Tests (these are the contract with prlctl 27.1)

- Builders: one row per op/type above, plus: `host_only`→`host-only`; no value starts with `-` slips through (builder asserts and errors as defence in depth); add never emits a device name.
- Parsers: paste the **verbatim stdout** from experiments.md for hdd/net/serial/sound/usb add, hdd set (`(-)` and `(+)`), del, and the two running-VM outputs (restart notice **between** `Creating` and `Created`; notice **before** `Configured`).
- Classifier: one verbatim stderr per row of §3.5, e.g. `Unable to commit VM configuration: Unable to delete Hard Disk 2.This disk is in use by the following snapshots: e5.` → `SnapshotInUse` with names `["e5"]`; `The hdd1 device does not exist.` exit 1 → `NotFound`; unknown text exit 255 → `Unknown`.
- A comment at the top of each fixture block: `prlctl 27.1.0 (58756)`.

## Done when

`go test ./serviceprovider/parallelsdesktop/ -run 'Device'` green; the three files together stay < ~500 lines each; no function in them performs I/O.
