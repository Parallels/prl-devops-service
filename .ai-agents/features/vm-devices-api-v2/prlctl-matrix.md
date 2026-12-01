# prlctl device command matrix

Captured from `prlctl set --device-*-<type> --help` on **prlctl 27.1.0 (58756)**, 2026-12-01.
This is the CLI surface the v2 API has to wrap. Anything not in this help output is **not**
promised here.

Command shape: `prlctl set <ID|NAME> <--device-add|--device-set|--device-del|--device-connect|--device-disconnect> <device> [options]`

## Which verbs exist per device type

| Type | add | set | del | connect / disconnect |
|---|---|---|---|---|
| `hdd` | yes | yes | yes | yes |
| `cdrom` | yes | yes | yes | yes |
| `net` | yes | yes | yes | yes |
| `serial` | yes | yes | yes | yes |
| `sound` | yes | yes | yes | yes |
| `usb` | yes (no options) | **no** — `--device-set does not support USB` | (accepted by `--device-del` help list; verify) | verify |
| `fdd` | **rejected** (E8) | – | – | – |
| `parallel` | **rejected** (E8) | – | – | – |

`fdd` / `parallel` are accepted by v1 `add` today but prlctl 27.1 rejects them (E8): dropped from v2.

Observed constraints (experiments): `sound` and `usb` are **singletons** (second add → `already exists`, exit 255);
`cdrom` add needs `--image` or `--device`; `net`/`serial`/`hdd` auto-name (`net1`, `serial0`, `hdd1`) and print
`Created <name> (+) …`.

## Options per type

### hdd — add / set
| Option | Values | add | set | Note |
|---|---|---|---|---|
| `--image` | path | yes | yes | add without it creates a new `.hdd` |
| `--type` | `expand`/`plain` | yes | yes | |
| `--size` | MB | yes | yes | on `set` = **resize** |
| `--split` | – | yes | yes | 2 GB pieces |
| `--iface` | `ide`/`scsi`/`sata`/`nvme` | yes (incl. `nvme`) | `ide`/`scsi`/`sata` only | asymmetry |
| `--position` | int | yes | yes | |
| `--subtype` | `buslogic`/`lsi-spi`/`lsi-sas` | yes | yes | SCSI |
| `--online-compact` | `on`/`off` | yes | yes | |
| `--alloc-policy` | `prealloc`/`sparse` | yes | no | new vs v1 knowledge |
| `--no-fs-resize` | – | no | yes | skip last-partition resize |
| `--device` | host disk name | yes | no | **physical** disk |
| `--passthr` | `yes`/`no` | yes | no | physical only |

### cdrom — add / set
`--image`, `--iface <ide|scsi|sata>`, `--position`, `--subtype`; add also `--device` (physical) and `--passthr`.

### net — add / set (identical options)
`--type <shared|bridged|host-only>`, `--iface`, `--mac <addr|auto>`, `--dhcp`, `--dhcp6`,
`--gw`, `--gw6`, `--nameserver`, `--searchdomain`, `--configure`, `--apply-iponly`,
`--adapter-type <virtio|e1000|rtl>`; "any one of" `--ipadd` / `--ipdel` / `--dhcp` / `--dhcp6`.

### serial — add / set (identical)
Any one of `--device <host port #>`, `--output <file>`, `--socket <name>`; plus
`--socket-mode <server|client>` only with `--socket`.

### sound — add / set (identical)
`--output <host dev>`, `--input <host dev>`.

### usb — add
No options.

## del

```
prlctl set <ID> --device-del <device_name> [--detach-only | --destroy-image | --destroy-image-force]
```

| Flag | Effect |
|---|---|
| `--detach-only` | disk image preserved **(default)** |
| `--destroy-image` | image removed from server |
| `--destroy-image-force` | image removed from server **and all snapshots** |

Image flags only mean something for `hdd`. For `serial` the help says it removes "from server and
all snapshots".

## connect / disconnect
`prlctl set <ID> --device-connect <device>` / `--device-disconnect <device>`. No options. Running VM.

## Things the help does **not** tell us (→ experiments in plan §5)

- Which operations work on a **running** VM, per type (hot-plug).
- Whether `--device-add hdd` prints / lets us recover the assigned name (`hdd1`…).
- Whether device names are **renumbered** after a delete.
- Behaviour deleting the boot disk, or a disk that has snapshots.
- Whether option order matters (`--detach-only` before/after `--device-del`).
- Exit codes and stderr text for each failure, so the API can map them to 400/404/409 instead of 500.
- Does `--device-add` on `hdd` with a plain/prealloc size block for minutes (decides sync vs job).

## Observed (not in the help text)

- `--device-set <dev> --enable` / `--disable` exist and work (verified on `hdd`, stopped VM, E13).
- `net` type: input `host-only`, stored/printed as `host`; `--adapter-type` is stored/printed as `card`.
- `hdd` and `cdrom` adds are appended to the boot order; `net`, `serial` adds and `--enable/--disable` are not.
- Output shapes: add `Created <name> (+) …`; set `Configured <name> (+|-) …`; del `Remove the <name> device.`
  (failures: exit 1 `does not exist`; exit 255 for validation / already exists / in use by snapshots).
