# Experiments log

Run one at a time, by hand, on a throwaway VM. Each result can change the next experiment and the
design in [plan.md](plan.md). Record: exact command, full output, exit code (`echo $?`), prlctl version.

Environment: `prlctl 27.1.0 (58756)`.

## Status

| # | Status | One-line result |
|---|---|---|
| E1 | **done (a/b/c); d moot** | `--device-add` takes the device **type**; prlctl **auto-assigns** the name (`hdd1`) and prints it. Explicit names are rejected. |
| E2 | **answered by E1a** | stdout contains `Created hdd1 (+) …` — parseable; still confirm with a `Hardware` diff as cross-check |
| E3 | **done** (stderr/stdout stream of errors still unknown) | detach is default and keeps the file; `--detach-only` works before **and** after `--device-del`; names are reused; delete drops the device from boot order; exit 0 ok / 1 on missing device |
| E4 | **done** | re-attach by `--image` works and recovers size/type; **the same image attached to a 2nd VM is NOT blocked** (exit 0); same image twice on one VM is blocked (exit 255) |
| E5 | **done** (E5d + snapshot restorability untested) | detach keeps the bundle; `--destroy-image` deletes it when no snapshot references the disk (exit 0); with a snapshot reference it fails atomically (exit 255); `--destroy-image-force` deletes the bundle even then (exit 0) and leaves the snapshot listed |
| E5d/E5e | **done** | detach is refused for a snapshot-referenced disk in **both** forms: default and explicit `--detach-only` (exit 255) |
| E7 | **done** | no renumbering; lowest-free name/port reuse; with the snapshot gone, the **boot disk `hdd0` detaches fine** (no prlctl guard); re-attaching it restores `hdd0`/`sata:0` but puts it **last in boot order** |
| E8 | **done** | `fdd` and `parallel` are **rejected** by 27.1 (`An incorrect parameter for --device-add is specified`) |
| E13 | **done (stopped VM)** | every type deletes with plain `--device-del`; `sound`/`usb` can be removed and re-added; `usb` removal drops it from boot order and re-add does **not** restore it; `Created usb (+)` has no index |
| E11 | **done (stopped VM, no snapshot)** | resize grow works; **shrink is accepted silently** (128→256→64Mb, exit 0) → data-loss risk, API must guard |
| E9 | **done** | all error text seen (5 messages) is on **stderr**; stdout carries only progress lines (`Creating …`, `Remove the … device.`) and the restart notice |
| E10 | **done** | `--type plain --size 4096` created in **0.41 s** on this APFS host → synchronous is fine; `--alloc-policy prealloc` untested |
| E6 | **mostly done** | per-type running-VM matrix filled in (see table below); only serial/singletons on a running VM untested |
| E12 | **partly done** | connect/disconnect on a cdrom **added while running** fails with the restart message; behaviour on a *live* device untested |

## E1 — how is the device name determined on `--device-add`?

Two assumptions were tried. The first (help text read literally: `<device_name>` means a name the
caller supplies) was **wrong**. The original one (type in, name out) was **right**: the help's
`<device_name>` placeholder is misleading; for `--device-add` it is the device *type*.

**Attempt 1 (inconclusive):**
```
$ prlctl set --device-add hdd --size 1024
Unrecognized option: hdd
```
The VM `<ID | NAME>` was omitted, so this is not evidence about naming. Do not draw conclusions.

**Re-run, with a VM, one command at a time (stopped throwaway VM):**

| Step | Command | What it tells us |
|---|---|---|
| E1a | `prlctl set <vm> --device-add hdd --size 1024` | does the bare type word work as a name (what v1 sends)? does it become `hdd1`? |
| E1b | `prlctl set <vm> --device-add hdd1 --size 1024` | explicit name accepted? |
| E1c | `prlctl set <vm> --device-add foo --size 1024` | is the type inferred from the name prefix, or is any name rejected? |
| E1d | `prlctl set <vm> --device-add hdd1 --size 1024` again when `hdd1` exists | clash → error text / exit code |
| after each | `prlctl list -i --json <vm>` → `Hardware` keys | what actually got created and under which key |

Paste each output; results go here.

### Results
E1a:
 ~/code/GitHub/devops-workspace/devops-service/ [dev] prlctl set qa-1 --device-add hdd --size 1024
Creating hdd1 (+) sata:2 image='/Users/carlos.lapao/Parallels/qa-1.pvm/harddisk1.hdd' type='expanded' 1024Mb online-compact=off

Created hdd1 (+) sata:2 image='/Users/carlos.lapao/Parallels/qa-1.pvm/harddisk1.hdd' type='expanded' 1024Mb online-compact=on


The VM has been successfully configured.
E1b:
 ~/code/GitHub/devops-workspace/devops-service/ [dev] prlctl set qa-1 --device-add hdd1 --size 1024
An incorrect parameter for --device-add is specified: hdd1
E1c:
 ~/code/GitHub/devops-workspace/devops-service/ [dev] prlctl set qa-1 --device-add foo --size 1024
An incorrect parameter for --device-add is specified: foo

the json of the first command
[
        {
                "ID": "5af72ad5-e094-471e-a71c-f21f526f56a5",
                "Name": "qa-1",
                "Description": "",
                "Type": "VM",
                "State": "stopped",
                "OS": "ubuntu",
                "Template": "no",
                "Uptime": "0",
                "Home path": "\/Users\/carlos.lapao\/Parallels\/qa-1.pvm\/config.pvs",
                "Home": "\/Users\/carlos.lapao\/Parallels\/qa-1.pvm\/",
                "Restore Image": "",
                "GuestTools": {
                        "state": "not_installed"
                },
                "Mouse and Keyboard": {
                        "Smart mouse optimized for games": "auto",
                        "Sticky mouse": "off",
                        "Smooth scrolling": "off",
                        "Keyboard optimization mode": "auto"
                },
                "USB and Bluetooth": {
                        "Automatic sharing cameras": "on",
                        "Automatic sharing bluetooth": "off",
                        "Automatic sharing smart cards": "off",
                        "Automatic sharing gamepads": "on",
                        "Support USB 3.0": "on"
                },
                "Startup and Shutdown": {
                        "Autostart": "off",
                        "Autostart delay": 0,
                        "Autostop": "suspend",
                        "Startup view": "same",
                        "On shutdown": "close",
                        "On window close": "suspend",
                        "Pause idle": "off",
                        "Undo disks": "off"
                },
                "Optimization": {
                        "Faster virtual machine": "on",
                        "Hypervisor type": "apple",
                        "Adaptive hypervisor": "off",
                        "Disabled Windows logo": "on",
                        "Auto compress virtual disks": "off",
                        "Nested virtualization": "off",
                        "PMU virtualization": "off",
                        "Longer battery life": "off",
                        "Show battery status": "on"
                },
                "Security": {
                        "Encrypted": "no",
                        "TPM enabled": "no",
                        "TPM type": "off",
                        "Protected": "no",
                        "Archived": "no",
                        "Packed": "no"
                },
                "Smart Guard": {
                        "enabled": false
                },
                "Modality": {
                        "Opacity (percentage)": 50,
                        "Stay on top": "on",
                        "Show on all spaces ": "on",
                        "Capture mouse clicks": "on"
                },
                "Fullscreen": {
                        "Use all displays": "off",
                        "Activate spaces on click": "on",
                        "Optimize for games": "off",
                        "Gamma control": "on",
                        "Scale view mode": "auto"
                },
                "Coherence": {
                        "Show Windows systray in Mac menu": "on",
                        "Auto-switch to full screen": "on"
                },
                "Time Synchronization": {
                        "enabled": true,
                        "Smart mode": "off",
                        "Interval (in seconds)": 60,
                        "Timezone synchronization disabled": "off"
                },
                "Expiration": {
                        "enabled": false
                },
                "Boot order": "hdd0 cdrom0 usb hdd1 ",
                "BIOS type": "efi-arm64",
                "EFI Secure boot": "off",
                "Allow select boot device": "off",
                "External boot device": "",
                "SMBIOS settings": {
                        "BIOS Version": "",
                        "System serial number": "",
                        "Board Manufacturer": ""
                },
                "Hardware": {
                        "cpu": {
                                "cpus": 4,
                                "auto": "on",
                                "VT-x": true,
                                "hotplug": false,
                                "accl": "high",
                                "mode": "64",
                                "type": "arm"
                        },
                        "memory": {
                                "size": "9216Mb",
                                "auto": "on"
                        },
                        "video": {
                                "adapter-type": "virtio",
                                "size": "0Mb",
                                "3d-acceleration": "highest",
                                "vertical-sync": "on",
                                "high-resolution": "off",
                                "high-resolution-in-guest": "on",
                                "native-scaling-in-guest": "off",
                                "automatic-video-memory": "on"
                        },
                        "memory_quota": {
                                "auto": "yes"
                        },
                        "hdd0": {
                                "enabled": true,
                                "port": "sata:0",
                                "image": "\/Users\/carlos.lapao\/Parallels\/qa-1.pvm\/empty-test-vm-0.hdd",
                                "type": "expanded",
                                "size": "65536Mb",
                                "online-compact": "on"
                        },
                        "hdd1": {
                                "enabled": true,
                                "port": "sata:2",
                                "image": "\/Users\/carlos.lapao\/Parallels\/qa-1.pvm\/harddisk1.hdd",
                                "type": "expanded",
                                "size": "1024Mb",
                                "online-compact": "on"
                        },
                        "cdrom0": {
                                "enabled": true,
                                "port": "sata:1",
                                "image": "",
                                "state": "disconnected"
                        },
                        "usb": {
                                "enabled": true
                        },
                        "net0": {
                                "enabled": true,
                                "type": "shared",
                                "mac": "001C42BDD238",
                                "card": "virtio"
                        },
                        "sound0": {
                                "enabled": true,
                                "output": "Default",
                                "mixer": "Default"
                        }
                },
                "Host Shared Folders": {
                        "enabled": false
                },
                "Host defined sharing": "Off",
                "Shared Profile": {
                        "enabled": false
                },
                "Shared Applications": {
                        "enabled": true,
                        "Host-to-guest apps sharing": "on",
                        "Guest-to-host apps sharing": "on",
                        "Show guest apps folder in Dock": "off",
                        "Bounce dock icon when app flashes": "on"
                },
                "SmartMount": {
                        "enabled": true,
                        "Removable drives": "on",
                        "CD/DVD drives": "on",
                        "Network shares": "on"
                },
                "Network": {
                        "Conditioned": "off",
                        "ipAddresses": []
                },
                "Miscellaneous Sharing": {
                        "Shared clipboard mode": "on",
                        "Shared cloud": "on"
                },
                "Advanced": {
                        "VM hostname synchronization": "off",
                        "Public SSH keys synchronization": "off",
                        "Show developer tools": "off",
                        "Swipe from edges": "off",
                        "Share host location": "on",
                        "Rosetta Linux": "off"
                }
        }
]

### Findings (E1)

| Finding | Evidence |
|---|---|
| `--device-add <TYPE>` works; prlctl picks the name and index | E1a created `hdd1` at `sata:2`, image `<vm>.pvm/harddisk1.hdd` |
| Explicit names are **rejected** | E1b `hdd1`, E1c `foo`: `An incorrect parameter for --device-add is specified: <x>` |
| Name is returned on stdout | `Created hdd1 (+) sata:2 image='…' type='expanded' 1024Mb online-compact=on` |
| **Side effect:** boot order is modified | JSON after E1a: `"Boot order": "hdd0 cdrom0 usb hdd1 "` — new disk appended |
| Output is multi-line: a `Creating …` line, a blank line, a `Created …` line, then `The VM has been successfully configured.` | E1a |
| Exit code | **not captured** — please record `echo $?` on the next runs |
| Bad-parameter errors are plain text on one line | E1b/E1c |

(The `qa-1` VM is a clone of `empty-test-vm`: its `hdd0` image is still named `empty-test-vm-0.hdd`.)

### Open from E1

- E1d (name clash) is moot: names cannot be supplied.
- Which stream (stdout/stderr) carries the `Incorrect parameter` text, and the exit code.
- Does adding a disk always append to boot order, and does **deleting** it remove it (E3/E7)?

## Design impact of E1 (applied to plan.md)

- `POST /devices` takes **`type` only — no `name`** in the request. The response returns the name.
- Name discovery: parse `Created (\S+) \(\+\)` from output **and** cross-check against a
  `Hardware` before/after diff; if they disagree, trust the diff and log.
- v1 `add` sending the type is **correct**; D3 downgraded to "cannot read back the name".
- Boot-order mutation becomes part of the API contract (document it, return it).

## E3 — `--device-del`, detach semantics, option order (stopped VM `qa-1`)

Sequence run (all on stopped `qa-1`; `hdd1` existed from E1a at start):

| Step | Command | Output |
|---|---|---|
| 1 | `prlctl set qa-1 --device-del hdd1` | `Remove the hdd1 device.` / `The VM has been successfully configured.` |
| 2 | `prlctl set qa-1 --device-add hdd --size 1024` | `Created hdd1 (+) sata:2 image='…/qa-1.pvm/harddisk2.hdd' …` |
| 3 | `prlctl set qa-1 --detach-only --device-del hdd1` | `Remove the hdd1 device.` / `The VM has been successfully configured.` |
| 4 | `prlctl set qa-1 --device-del hdd1 --detach-only` | `The hdd1 device does not exist.` / `Failed to configure the virtual machine.` |

Exit codes: **not captured.**

### Findings (E3)

| Finding | Confidence |
|---|---|
| `--device-del <name>` with no image flag removes the device (detach is the default). | confirmed |
| Re-adding after a delete **reuses the name** `hdd1` (the `sata:2` slot too). Names are therefore **not stable identifiers** over a VM's life. | confirmed |
| The re-added disk got `harddisk2.hdd`, not `harddisk1.hdd` → prlctl avoids the leftover file, i.e. the detached image was **kept on disk**. | **inferred** — verify with `ls ~/Parallels/qa-1.pvm/` |
| `--detach-only` placed **before** `--device-del` is accepted. | confirmed (step 3) |
| `--detach-only` placed **after** `--device-del` is accepted. | **NOT tested** — step 4 failed only because step 3 already deleted `hdd1` |
| Deleting a missing device prints `The <name> device does not exist.` then `Failed to configure the virtual machine.` | confirmed text; exit code and stream unknown |
| Success text for del: `Remove the hdd1 device.` | confirmed |

### Design impact (E3)

- **v1 workaround is valid** (stopped VM): `cmd`/`set` with flag `detach-only` + option `device-del=hdd1`
  makes `prlctl set <id> --detach-only --device-del hdd1`, which step 3 proves works. Note the
  customer's v1 hotfix (O1) can emit the same argv.
- Arg builders should emit `--device-del <name>` **first**, then the image flag, to match the documented
  form; step 3 proves the other order too, so either is safe. Re-verify "after" in E3b below.
- Error mapping: `does not exist` → **404**.
- Because names get reused, the API must not promise name stability. Return the device `image` path
  (hdd) / `mac` (net) as the stable identity, and document that deleting `hdd1` frees the name.
- `DELETE` of an already-removed name should be a clean 404, not 500.

### E3b — still to run (the confounded step, redone properly)

1. `prlctl set qa-1 --device-add hdd --size 1024; echo "exit=$?"`  (note the name)
2. `prlctl set qa-1 --device-del <name> --detach-only; echo "exit=$?"`   ← the untested order
3. `ls -la ~/Parallels/qa-1.pvm/`  ← are the `harddisk*.hdd` files still there after detach?
4. `prlctl set qa-1 --device-del hdd1; echo "exit=$?"`  ← no such device: exit code + which stream (`2>/dev/null` to test)
5. `prlctl list -i --json qa-1 | grep -i '"Boot order"'` after the delete ← does boot order drop the entry?

## E3b — results (stopped `qa-1`)

| Step | Command | Output | Exit |
|---|---|---|---|
| 1 | `--device-add hdd --size 1024` | `Created hdd1 (+) sata:2 image='…/harddisk3.hdd' …` | 0 |
| 2 | `--device-del hdd1 --detach-only` | `Remove the hdd1 device.` / `…successfully configured.` | 0 |
| 3 | `ls ~/Parallels/qa-1.pvm/` | `harddisk1.hdd`, `harddisk2.hdd`, `harddisk3.hdd` all present (directories), plus `empty-test-vm-0.hdd` | – |
| 4 | `--device-del hdd1` (does not exist) | `The hdd1 device does not exist.` / `Failed to configure the virtual machine.` | **1** |
| 5 | `list -i --json … "Boot order"` | `"hdd0 cdrom0 usb "` | – |

### Findings (E3b)

| Finding | Confidence |
|---|---|
| `--detach-only` **after** `--device-del` works. Both orders accepted → arg order is not a constraint. | confirmed |
| Detached images **stay on disk**: three adds/deletes left `harddisk1/2/3.hdd`. Each add picks the next unused `harddiskN`. Detach **orphans** files; repeated add/detach leaks disk space. | confirmed (supersedes the earlier inference) |
| A `.hdd` is a **directory bundle**, not a single file. Re-attach / cleanup must treat it as a directory. | confirmed |
| Delete removes the device from `Boot order` (`hdd1` gone after delete; it was appended on add). | confirmed |
| Exit code: **0** success, **1** failure (device missing). | confirmed |
| Which stream carries the failure text | still unknown (not tested with `2>/dev/null`) |

### Design impact (E3b)

- **Detach response must return the image path** (and size/type) of what was detached — it is the only
  handle left to re-attach (`POST /devices {type:hdd, image:<path>}`) or to clean up. Without it the file is
  orphaned and untraceable by the API.
- Document clearly: `detach` ≠ delete; the file remains in the `.pvm` bundle and counts toward host disk.
  Consider (later, not v2.0) a way to list orphaned `.hdd` bundles in a VM.
- Exit code 1 + the text `does not exist` → 404; any other exit 1 → 400/500 by message (matrix to build in E9).
- Arg builder: always `--device-del <name>` then optional image flag (documented order); the reverse is safe too.

## E4 — re-attach a detached disk by `--image`

Setup: `harddisk3.hdd` was detached from `qa-1` in E3b. `qa-2` is a second VM.

| Step | Command | Output | Exit |
|---|---|---|---|
| 1 | `set qa-1 --device-add hdd --image ~/Parallels/qa-1.pvm/harddisk3.hdd` | `Created hdd1 (+) sata:2 image='…/harddisk3.hdd' type='expanded' 1024Mb online-compact=on` | 0 |
| 2 | `set qa-2 --device-add hdd --image ~/Parallels/qa-1.pvm/harddisk3.hdd` (image still attached to `qa-1`) | `Created hdd1 (+) sata:2 image='…/qa-1.pvm/harddisk3.hdd' …` | **0** |
| 3 | `set qa-1 --device-add hdd --image …/harddisk3.hdd` again | `VM configuration validation result(s) :` / `* The specified source is already used by hard disk 1.Specify any other available source for this device and try again.` / `Failed to configure the virtual machine.` | **255** |

### Findings (E4)

| Finding | Confidence |
|---|---|
| Detach → re-attach round trip works; size and type (`expanded`, `1024Mb`) are **recovered from the image**, not from the request. | confirmed |
| The `Creating …` line omits type/size for an attach; only the `Created …` line is complete. Parse **`Created`**. | confirmed |
| A `.hdd` inside **another VM's `.pvm` bundle** can be attached to a different VM. | confirmed |
| prlctl does **not** stop the same image being attached to **two VMs** at config time. Two VMs writing one disk = corruption risk. Whether it is blocked at **start** is unknown. | confirmed (config), start untested |
| Same image twice on the **same** VM is rejected by prlctl validation. | confirmed |
| Exit code is **255** for config-validation failures vs **1** for "device does not exist". Exit code alone cannot classify errors. | confirmed |
| Validation errors use a different shape: header `VM configuration validation result(s) :` then `* <reason>` bullets. | confirmed |

### Design impact (E4)

- **The API must guard shared images itself.** Before `add hdd --image P`, resolve `P` and refuse (409) if any
  VM on the host already has it in `Hardware.Hdds[*].image`, unless an explicit opt-in is given (O10).
  prlctl will not do it for us.
- **Image path is an input from the caller → security surface.** It makes the host open an arbitrary path as a
  disk. Commands run `AsUser(vm.User)` so OS permissions bound it, but the API should still canonicalise
  the path (`filepath.Clean`, resolve symlinks), require an absolute path ending `.hdd`, and decide an
  allow-list of roots (O11). AGENTS.md: "sanitize file paths".
- Error mapping needs **text + exit code**: exit 1 + `does not exist` → 404; exit 255 + `validation result` → 400
  (or 409 for `already used`). Keep the raw bullet lines in the error detail.
- Detach→attach is the supported "move a disk" flow; document it, and that sizes are not specified on attach.

### Cleanup needed on the test VMs
`hdd1` (`harddisk3.hdd`) is now attached to **both** `qa-1` and `qa-2`. Detach it from at least one before
starting either VM. `harddisk1.hdd`/`harddisk2.hdd` are orphans inside `qa-1.pvm` (E3).

## E5a — `--destroy-image` on a disk that a snapshot references

Setup (all on `qa-1`, stopped): `qa-2` and `qa-1` both detached `hdd1` (E4 cleanup, both `exit` OK, no image
flag). Then a fresh disk was added **before** the snapshot, then the snapshot taken.

| Step | Command | Output | Exit |
|---|---|---|---|
| 1 | `set qa-1 --device-add hdd --size 512` | `Created hdd1 (+) sata:2 image='…/harddisk4.hdd' type='expanded' 512Mb …` | 0 |
| 2 | `snapshot qa-1 -n e5` | `The snapshot with id {f23e6a40-595f-433c-9a45-00d05252d629} has been successfully created.` | – |
| 3 | `ls qa-1.pvm` | new `Snapshots/` dir and `Snapshots.xml`; `harddisk4.hdd` and `empty-test-vm-0.hdd` now have **8** entries (others 6) | – |
| 4 | `set qa-1 --device-del hdd1 --destroy-image` | `Remove the hdd1 device.` then `Unable to commit VM configuration: Unable to delete Hard Disk 2.This disk is in use by the following snapshots: e5.` / `Failed to configure the virtual machine.` | **255** |
| 5 | `ls qa-1.pvm` | `harddisk4.hdd` **still present**; `config.pvs` mtime unchanged (09:59) | – |

### Findings (E5a)

| Finding | Confidence |
|---|---|
| `--destroy-image` is **refused** when a snapshot references the disk; message names the snapshots (`e5`). | confirmed |
| Nothing was deleted: `harddisk4.hdd` survives and `config.pvs` was not rewritten. | confirmed (disk), device-still-attached **inferred** from unchanged `config.pvs` — verify with `list -i --json` |
| The output starts with `Remove the hdd1 device.` even though the operation **fails**. A progress line is not a success signal; use the **exit code**. | confirmed |
| The error's disk number (`Hard Disk 2`) does **not** match the device name (`hdd1`). (E4 said `hard disk 1` for `hdd1`.) The numbering is not stable across messages. | confirmed → **never parse disk numbers from errors** |
| Exit code **255** again for a commit/validation-style failure. | confirmed |
| Snapshot creation changes the disk bundle (extra entries in the `.hdd`) and adds `Snapshots/` + `Snapshots.xml`. | confirmed |

### Design impact (E5a)

- Destroy modes can legitimately fail → map `in use by the following snapshots` to **409** with a hint:
  "disk is referenced by snapshot(s) <names>; use `image=destroy_force` or delete the snapshot".
  Return the snapshot names (parse after `snapshots: ` — a text field; keep the raw message too).
- The API should **not** promise atomicity from the progress text: report success **only** on exit 0.
- Open: after a failed destroy is the device still attached? (determines whether the API can say
  "nothing changed" in the 409.)
- This reinforces **O4**: `destroy_force` also strips the disk from *every* snapshot, which damages other
  snapshots' restorability → keep the `confirm=<name>` requirement.

### Still to run

- **E5b (baseline, no snapshot reference):** add a disk **now** (after the snapshot exists, so `e5` does not
  reference it), then `--device-del <name> --destroy-image; echo $?`, `ls` → is the bundle deleted?
- **E5c:** `--device-del hdd1 --destroy-image-force; echo $?`, `ls`, `prlctl snapshot-list qa-1` → is `harddisk4.hdd` gone,
  does `e5` survive, is it still restorable-looking?
- **E5d:** plain detach (`--device-del hdd1`, no flag) of a disk **that a snapshot references** — works?
- First: `prlctl list -i --json qa-1 | grep -A6 '"hdd1"'` to confirm the failed destroy left `hdd1` attached.

## E5 follow-up results (`qa-1`, stopped, snapshot `e5` exists, `hdd1` = `harddisk4.hdd` 512Mb, referenced by `e5`)

| Step | Command | Output | Exit |
|---|---|---|---|
| 1 | `list -i --json qa-1 \| grep -A6 '"hdd1"'` | `hdd1` still present, `harddisk4.hdd`, `512Mb` | – |
| 2 | `--device-del <name> --destroy-image` | *(typo: literal `<name>`, zsh redirect error — ignore)* | – |
| 3 | `--device-del hdd1 --destroy-image` | same failure as E5a (`in use by the following snapshots: e5`) | **255** |
| 4 | `ls qa-1.pvm` | `harddisk4.hdd` still present | – |
| 5 | `--device-del hdd1 --destroy-image-force` | `Remove the hdd1 device.` / `…successfully configured.` | **0** |

### Findings

| Finding | Confidence |
|---|---|
| A **failed** destroy is **atomic**: device remains attached (step 1), disk remains (step 4). The API can truthfully say "nothing changed" on the 409. | confirmed |
| The failure is **repeatable/idempotent** (step 3 = E5a). | confirmed |
| `--destroy-image-force` **succeeds** on the very disk that `--destroy-image` refused. | confirmed (exit 0) |
| What force actually did to `harddisk4.hdd`, to the `e5` snapshot, and to `Boot order` | **not yet observed** |
| E5b: `--destroy-image` on a disk **not** referenced by any snapshot | **not run** (step 3 reused `hdd1`, which `e5` references) |

### Design impact

- 409 body for a refused destroy can state that the VM config is unchanged.
- `destroy_force` is confirmed to be the only way past a snapshot reference → keep it behind
  `confirm=<device>` (O4) and a clear warning in swagger/docs.

### To finish E5

1. After the force delete: `ls ~/Parallels/qa-1.pvm/` (is `harddisk4.hdd` gone?), `prlctl snapshot-list qa-1`
   (is `e5` still listed?), `prlctl list -i --json qa-1 | grep '"Boot order"'`.
2. **E5b:** add a disk **now** (after `e5`, so no snapshot references it):
   `prlctl set qa-1 --device-add hdd --size 256` → note the name from the output, then
   `prlctl set qa-1 --device-del <that name> --destroy-image; echo "exit=$?"` (use the real name, e.g. `hdd1`), then `ls`.
3. E5d (optional): add a disk, `prlctl snapshot qa-1 -n e5d`, then plain `--device-del <name>` (no flag) → does detach work when a snapshot references the disk?

## E5 final results

| Step | Command | Result | Exit |
|---|---|---|---|
| 1 | `ls qa-1.pvm` after the force delete | `harddisk4.hdd` **gone**; `harddisk1/2/3` orphans remain; `Snapshots/` + `Snapshots.xml` remain | – |
| 2 | `snapshot-list qa-1` | `{f23e6a40-…}` (`e5`) **still listed**, current (`*`) | – |
| 3 | `list -i --json … "Boot order"` | `hdd0 cdrom0 usb ` (no `hdd1`) | – |
| 4 | `--device-add hdd --size 256` | `Created hdd1 (+) … harddisk4.hdd` — the freed file name **was reused** | 0 |
| 5 | `--device-del hdd1 --destroy-image` (no snapshot references it) | `Remove the hdd1 device.` / `…successfully configured.` | **0** |
| 6 | `ls qa-1.pvm` | `harddisk4.hdd` **gone** | – |

### Complete behaviour table for hdd removal (stopped VM)

| Mode | Disk referenced by a snapshot? | Result | Image bundle | Exit |
|---|---|---|---|---|
| detach (default / `--detach-only`) | no (E3) | removed from VM | **kept** | 0 |
| `--destroy-image` | no (E5 step 5) | removed | **deleted** | 0 |
| `--destroy-image` | yes (E5a) | **refused**, VM unchanged | kept | 255 |
| `--destroy-image-force` | yes (E5 force) | removed | **deleted** | 0 |
| detach | yes | **untested (E5d)** | – | – |

### Findings

| Finding | Confidence |
|---|---|
| `--destroy-image` really deletes the `.hdd` bundle when it is safe. | confirmed |
| `--destroy-image-force` deletes the bundle even if a snapshot references it, and the **snapshot stays listed** (`snapshot-list` shows it). | confirmed |
| Whether snapshot `e5` can still be **restored/started** after the force delete | **unknown, untested** — treat as damaged |
| Boot order: the deleted disk is removed in every mode. | confirmed |
| Freed `harddiskN` file names are reused; the device name `hdd1` is reused too. | confirmed |

### Design impact

- The API contract for `DELETE /devices/{name}?image=` is now fully specified for hdd (table above), except the
  detach-with-snapshot cell.
- `destroy_force` doc/swagger must say: *deletes the disk files, leaves snapshots listed but likely
  unrestorable.* Keep `confirm=<device>` (O4).
- Add to the success response for any delete: `removed_device`, `image` (path), `image_deleted` (bool), and
  the new `boot_order`.
- E5 is no longer a blocker for task cards 1–3.

## E7 — name stability, port allocation, deleting `hdd0` (`qa-1`, stopped, snapshot `e5` exists)

| Step | Command | Result | Exit |
|---|---|---|---|
| 1 | add ×3 (`--size 128`) | `hdd1` sata:2 `harddisk4`; `hdd2` sata:3 `harddisk5`; `hdd3` sata:4 `harddisk6` | 0 |
| 2 | `--device-del hdd2` | removed; `list` shows `hdd0`, `hdd1`, **`hdd3`** (sata:4, `harddisk6`) — **no renumbering** | 0 |
| 3 | add again | `hdd2` sata:3 image `harddisk7.hdd` — **fills the gap** (lowest free name + port); file name `harddisk7` because `harddisk5` still exists as an orphan | 0 |
| 4 | `--device-del hdd0` (boot disk, referenced by `e5`, no flag = detach) | `Remove the hdd0 device.` then `Unable to commit VM configuration: Unable to delete Hard Disk 1.This disk is in use by the following snapshots: e5.` / `Failed to configure…` | **255** |

### Findings (E7)

| Finding | Confidence |
|---|---|
| Device names are **not renumbered** after a delete: surviving devices keep their name, port and image. Gaps are allowed (`hdd0,hdd1,hdd3`). | confirmed |
| A new `add` takes the **lowest free** name and the lowest free `sata:N` port, so names **and ports are recycled**. | confirmed |
| Image file names increment independently (`harddiskN`, next unused number), so a recycled device name gets a different file. | confirmed |
| **Plain detach of a disk that a snapshot references is refused** (255, `in use by the following snapshots: e5`). The "detach keeps the file" mode in E3 only worked because that disk was not in any snapshot. | confirmed for `hdd0` |
| The refusal message says "Unable to **delete** Hard Disk 1" even though no image flag was given. | confirmed |
| Boot-disk-specific protection (if any) | **unknown** — the snapshot refusal fired first |
| Error disk numbering again unreliable: `hdd0` is reported as "Hard Disk 1" (E5a: `hdd1` was "Hard Disk 2" → this time it is 1-based; E4 said "hard disk 1" for `hdd1`). Do not parse it. | confirmed |

### Design impact (E7)

- **Identity:** the pair (`name`, `image`) identifies a device at a point in time; a name can be reused for a
  different disk later. Clients must not cache names across mutations; the response of every mutation
  should return the current device list (or at least affected device + its image/MAC).
- **BIG: the customer's "detach a disk" can be impossible when the VM has snapshots.** Detach on a
  snapshot-referenced disk fails exactly like destroy does. The only way through prlctl is
  `--destroy-image-force` (which **deletes** the image) or removing the snapshot first. The API cannot make
  a safe detach happen; it must return a clear **409** naming the snapshots, and docs must say so.
  → see **O12**.
- Pre-checking is cheap to add: `prlctl snapshot-list <vm>` before a remove tells us if snapshots exist
  (but not which disks they reference), so a pre-check can only *warn*; rely on prlctl's refusal for truth.

### Still to run for E7
- **E7b:** boot-disk behaviour with no snapshot. Needs the snapshot out of the way:
  `prlctl snapshot-list qa-1` → `prlctl snapshot-delete qa-1 -i {f23e6a40-595f-433c-9a45-00d05252d629}`, then
  `prlctl set qa-1 --device-del hdd0; echo "exit=$?"` (default detach — reversible),
  `ls ~/Parallels/qa-1.pvm/`, `… "Boot order"`, then re-attach:
  `prlctl set qa-1 --device-add hdd --image ~/Parallels/qa-1.pvm/empty-test-vm-0.hdd; echo $?` → name/port?
- **E5e:** `prlctl set qa-1 --device-del hdd0 --detach-only; echo "exit=$?"` (explicit flag, before E7b) — same refusal?

## E5e + E7b results (`qa-1`, stopped)

| Step | Command | Result | Exit |
|---|---|---|---|
| 1 | `--device-del hdd0 --detach-only` (snapshot `e5` exists) | `Unable to delete Hard Disk 1.This disk is in use by the following snapshots: e5.` | **255** |
| 2 | `snapshot-delete qa-1 -i {f23e6a40-…}` | `The snapshot has been successfully deleted.` | – |
| 3 | `--device-del hdd0` (boot disk, no snapshot) | `Remove the hdd0 device.` / success | **0** |
| 4 | `ls qa-1.pvm` | `empty-test-vm-0.hdd` **kept**; `harddisk1…7.hdd` all present (orphans from E3–E7) | – |
| 5 | `"Boot order"` | `cdrom0 usb hdd1 hdd3 hdd2 ` (hdd0 removed) | – |
| 6 | `--device-add hdd --image …/empty-test-vm-0.hdd` | `Created hdd0 (+) sata:0 … type='expanded' 65536Mb` | 0 |
| 7 | `"Boot order"` | `cdrom0 usb hdd1 hdd3 hdd2 hdd0 ` | – |

### Findings

| Finding | Confidence |
|---|---|
| `--detach-only` explicit is refused exactly like the default when a snapshot references the disk. | confirmed |
| Once the snapshot is deleted, detaching the **boot disk `hdd0` succeeds**. **prlctl has no boot-disk guard.** | confirmed |
| Re-attach by `--image` restores the **same name `hdd0` and port `sata:0`** (lowest free) and recovers type/size. | confirmed |
| Re-attached disk is **appended to the END of the boot order**: the OS disk now boots **after** `hdd1 hdd3 hdd2` (and empty `cdrom0`/`usb`). A VM whose OS disk was detached and re-attached may boot a blank disk first. | confirmed |
| `snapshot-delete` is the supported way to remove the blocker (it is a separate prlctl command). | confirmed |
| Detached `.hdd` bundles accumulate (7 `harddiskN.hdd` now in the bundle). | confirmed |

### Design impact

- **Boot order is a first-class side effect of add/remove**: every add appends; every remove drops. The v2
  response for add/remove/attach must return `boot_order`, and docs must call out the "re-attached OS disk goes
  last" trap. Fixing it is the existing v1 `boot-order` group (`Boot order` set); a v2 may later expose it, not
  in this feature.
- **No hard block on removing `hdd0`** (prlctl allows it and swapping the OS disk is legitimate). Add a
  `warnings[]` entry in the response instead (O13).
- O12 refined: the way to make a snapshot-blocked detach work is **delete the snapshot, then detach** — a
  destructive-to-snapshots step the caller must choose; the API must never do it implicitly.

## E13 adds + E8 (`qa-1`, stopped) — non-hdd device types

Starting devices: `hdd0..3`, `cdrom0` (empty), `net0`, `sound0`, `usb`.

| Command | Output | Exit |
|---|---|---|
| `--device-add cdrom` | `The device type is not specified. Use either the --device or --image option.` / `Failed to configure…` | 255 |
| `--device-add net --type shared` | `Created net1 (+) type=shared mac=001C425B96F2 card=virtio` | 0 |
| `--device-add sound` | `The sound0 device already exists.` | 255 |
| `--device-add serial --output /tmp/qa1-serial.log` | `Created serial0 (+) output='/tmp/qa1-serial.log' state=disconnected` | 0 |
| `--device-add usb` | `The USB device already exists.` | 255 |
| `--device-add fdd` | `An incorrect parameter for --device-add is specified: fdd` | 255 |
| `--device-add parallel` | `An incorrect parameter for --device-add is specified: parallel` | 255 |

`Hardware` after: new keys `net1` (`type`, `mac`, `card`) and `serial0` (`enabled`, `output`, `state`).
`Boot order` unchanged by `net1` and `serial0`: `cdrom0 usb hdd1 hdd3 hdd2 hdd0`.

### Findings

| Finding | Confidence |
|---|---|
| `net` and `serial` auto-name (`net1`, `serial0`) and print `Created <name> (+) …`: the **same parser works for hdd, net and serial**. | confirmed |
| `net` add **generates the MAC** (`001C42…`) and `card=virtio`; the response should return `mac` as the stable identity. | confirmed |
| `cdrom` add **requires** `--image` or `--device`; an empty drive cannot be added (even though `cdrom0` exists empty). | confirmed |
| **`sound` and `usb` are singletons.** A second add fails with `The <x> device already exists.` (exit 255). Their identities are `sound0` and the bare key `usb` (no index). | confirmed |
| **`fdd` and `parallel` are not supported on 27.1.** v1 `add` accepts them (`main.go:2266-2280`) so those requests can never succeed. | confirmed |
| Only `hdd` appends to the boot order; `net` and `serial` do not. | confirmed (these two) |
| `serial0` has no `port`/`image`; identity is `output` (file) — and `state=disconnected` at creation. | confirmed |
| `models.Hardware` has no typed map for `serial` — it falls into `Extras`; so `GET /devices` must add one. | from code + this output |

### Design impact

- **Per-type request rules:** `hdd` (size or image), `cdrom` (**image or host_device required**), `net` (type…),
  `serial` (one of host device / output file / socket), `sound` (singleton), `usb` (singleton, no options).
- **Drop `fdd` and `parallel` from v2** (resolves O8's first half). v2 type enum: `hdd, cdrom, net, serial, sound, usb`.
- Mapping text → HTTP so far (E9 partial):

| Text (stdout) | Exit | HTTP |
|---|---|---|
| `The <x> device does not exist.` | 1 | 404 |
| `The <x> device already exists.` / `The USB device already exists.` | 255 | 409 |
| `The specified source is already used by …` (inside `VM configuration validation result(s)`) | 255 | 409 |
| `This disk is in use by the following snapshots: …` | 255 | 409 |
| `An incorrect parameter for --device-add is specified: <x>` | 255 | 400 |
| `The device type is not specified. Use either the --device or --image option.` | 255 | 400 |

  The API should validate all of the 400s itself before spawning prlctl, so these only appear on drift.
- Add a `serial` typed map to `models.Hardware` (task: model change; check the JSON codec and the existing
  `hardwareDeviceKey` regex, which currently excludes `serial`).
- Return `409` for singleton adds; pre-check from `Hardware` instead of parsing the text where possible.

### Still to do for E13
- cdrom with an image: `prlctl set qa-1 --device-add cdrom --image "/Applications/Parallels Desktop.app/Contents/Resources/Tools/prl-tools-lin-arm.iso"; echo "exit=$?"` → name (`cdrom1`?), port, boot order.
- `--device-set` per type: `net1 --type host-only`, `net1 --adapter-type e1000`, `serial0 --output /tmp/qa1-serial2.log`.
- `--device-del` for `net1`, `serial0`, `cdrom<N>`, `sound0`, `usb`.
- hdd `--device-set hdd1 --size 256` (grow) and `--size 64` (shrink) — this is E11.
- Does `--device-set <dev> --enable|--disable` exist? (the per-type `--device-set` help lists no such option, yet `Hardware` has `enabled`).

## E13 continued — cdrom add with image, `--device-set`, `--enable/--disable` (`qa-1`, stopped)

| Command | Output | Exit |
|---|---|---|
| `--device-add cdrom --image "/Applications/Parallels Desktop.app/…/prl-tools-lin-arm.iso"` | `Created cdrom1 (+) sata:5 image='…iso' state=disconnected` | 0 |
| `--device-set net1 --type host-only` | `Configure net1 (+) type=host mac=001C425B96F2 card=virtio` then `Configured net1 (+) type=host …` | 0 |
| `--device-set net1 --adapter-type e1000` | `Configured net1 (+) type=host mac=… card=e1000` | 0 |
| `--device-set serial0 --output /tmp/qa1-serial2.log` | `Creating serial0 (+) output='/tmp/qa1-serial2.log' …` then `Configured serial0 (+) output=… state=disconnected` | 0 |
| `--device-set hdd3 --disable` | `Configured hdd3 (-) sata:4 image='…harddisk6.hdd' type='expanded' 128Mb …` | 0 |
| `--device-set hdd3 --enable` | `Configured hdd3 (+) sata:4 …` | 0 |

`Hardware` after: `cdrom1` (`sata:5`, `image`=iso, `state=disconnected`), `net1` (`type: "host"`, `card: "e1000"`,
same MAC), `serial0` (`output` updated), `hdd3.enabled: true`. `Boot order`:
`cdrom0 usb hdd1 hdd3 hdd2 hdd0 cdrom1`.

### Findings

| Finding | Confidence |
|---|---|
| `cdrom` add with `--image` works → `cdrom1` on the **lowest free** port (`sata:5`). | confirmed |
| **`cdrom` is appended to the boot order** (`… hdd0 cdrom1`). hdd and cdrom change boot order; net and serial do not. | confirmed |
| **Enum translation needed:** input `--type host-only`, but `Hardware`/output say **`host`**. The API must accept one spelling and map it (and when reading back). `bridged` and `shared` not yet seen on read-back. | confirmed |
| `--adapter-type` shows up as **`card`** in `Hardware` and output (`card=e1000`). Request name ≠ read name. | confirmed |
| `net` set **preserves the MAC**. | confirmed |
| **`--enable` / `--disable` exist and work** (hdd, stopped), even though the `--device-set-hdd --help` text lists neither. Output marks state with `(+)` enabled / `(-)` disabled. | confirmed (hdd only) |
| Disable/enable **does not change boot order**. | confirmed |
| `set` output verbs differ from add: `Configure …` / `Configured …` vs `Creating` / `Created`. A **second regex** is needed: `Configured (\S+) \((\+|-)\)`. | confirmed |
| Option typo risk: the `serial0` set prints a `Creating serial0 (+)` line before `Configured` — noisy; parse only the final `Configured` line. | confirmed |
| `--enable/--disable` on net/serial/cdrom/sound | **not tested** |

### Design impact

- `PATCH` body `{ "enabled": true|false }` → `--enable` / `--disable`. Undocumented in help but working; guard
  with a prlctl-version note in docs and a clear error mapping if a future PD drops it.
- Each type needs two names per field in the schema/docs: **request** (what `prlctl` takes) and **observed** (what
  `Hardware` returns): `host-only`→`host`, `adapter_type`→`card`, `iface`/`port` for disks. A single enum mapper
  (tested in both directions) belongs in `models`.
- The cdrom `image` path is an input path like hdd's → falls under **O11** (the iso lives inside the PD app bundle
  here; a host allow-list must include the Parallels Tools ISO directory, or accept any readable absolute file).
- Return `boot_order` for cdrom adds too.

### Still to do
- `--device-del` for `net1`, `serial0`, `cdrom1` (no image flags — they don't apply), and `sound0` / `usb` followed by
  re-adding them (singletons: is the name recycled? where in `Hardware`?).
- E11 (hdd resize grow/shrink), E12 (connect/disconnect — needs a **running** VM), E6 (what works hot), E9 (stderr vs
  stdout), E10 (plain disk duration).

## E13 final + E11 (`qa-1`, stopped, no snapshot)

| Command | Output | Exit |
|---|---|---|
| `--device-del net1` / `serial0` / `cdrom1` | `Remove the <name> device.` / success | 0 |
| `--device-del sound0` then `--device-add sound` | `Created sound0 (+) output='Default' mixer='Default'` | 0 |
| `--device-del usb` then `--device-add usb` | `Creating usb.` / `Created usb (+)` | 0 |
| `--device-set hdd1 --size 256` (was 128) | `Resize disk image '…harddisk4.hdd' up to 256` / `Configured hdd1 (+) sata:2 … 256Mb` | 0 |
| `--device-set hdd1 --size 64` (was 256) | `Resize disk image '…' up to 64` / `Configured hdd1 (+) sata:2 … **64Mb**` | **0** |

`Boot order` at the end: `cdrom0 hdd1 hdd3 hdd2 hdd0` — **no `usb`**, **no `cdrom1`**.
`Hardware`: `usb`, `sound0`, `net0`, `cdrom0`, `hdd0..3` (`hdd1` = `64Mb`).

### Findings

| Finding | Confidence |
|---|---|
| Plain `--device-del` removes `net`, `serial`, `cdrom`, `sound`, `usb`; no image flag needed or meaningful. | confirmed |
| Singletons are re-addable after delete: `sound0` (`output`/`mixer` = `Default`, no `port`) and `usb`. | confirmed |
| `usb`'s identity is the literal name `usb`; its add output is `Creating usb.` / `Created usb (+)` — the **same `Created (\S+) \(\+\)` regex matches**. | confirmed |
| **Deleting `usb` removes it from the boot order and re-adding it does not restore it.** (hdd/cdrom adds append; usb add does not.) Deleting `cdrom1` also removed it from the order. | confirmed |
| **Resize grow works. Resize SHRINK ALSO SUCCEEDED** (exit 0, `256Mb`→`64Mb`) with no prompt or warning. Both print `Resize disk image … up to <N>` — the wording is wrong for a shrink; do **not** infer direction from it. | confirmed (empty disk, no guest) |
| Resizing changes only the image size: no guest-partition/filesystem resize happened (no guest tools). | consistent with `--no-fs-resize` existing |
| Shrinking a disk with data would **truncate it**; prlctl did not refuse. | inferred risk — **not tested with data** (do not test casually) |

### Design impact

- **O14 — shrink guard:** `PATCH {"hdd":{"size_mb":N}}` with `N` < current size → **400/409 by default**. No override in v2.0
  (destructive and prlctl will not protect us). Pre-read the current size from `Hardware` to compare.
- Add/remove response must be careful with boot order: it can change on remove for `usb`/`cdrom`/`hdd`, and **not** be restored
  on re-add for `usb`. Always return `boot_order` (the actual value after the op).
- Output parsers needed: add `Created (\S+) \(\+\)`; set `Configured (\S+) \((\+|-)\)`; del `Remove the (\S+) device\.` Exit code is the truth;
  the parsers only extract the name.
- The stopped-VM matrix is now **complete** for hdd/cdrom/net/serial/sound/usb: add, set, del.

### Remaining (running-VM and misc.)
- **E9** which stream carries errors (`2>/dev/null`).
- **E10** plain/preallocated disk creation time.
- **E6** hot add/set/del on a running VM; **E12** connect/disconnect (needs a running VM).
- Untested: `--enable/--disable` for non-hdd; `--device-set cdrom1 --image …` (swap ISO); resize with a snapshot present;
  `serial` add with `--socket`/`--device`.

## E9 / E10 / E6 round 1 (`qa-1`)

| Command | Output | Exit |
|---|---|---|
| `--device-del nosuch 2>/dev/null` | *(nothing printed)* | **1** |
| `time --device-add hdd --type plain --size 4096` | `Created hdd4 (+) … type='plain' 4096Mb` — `0.414 total` | 0 |
| `--device-del hdd4 --destroy-image` | `Remove the hdd4 device.` / success | – |
| `prlctl start qa-1` | `The VM has been successfully started.` | – |
| **running:** `--device-add hdd --size 128` | `Creating hdd4 (+) sata:5 … ` / **`The changes will take effect after you restart the virtual machine. To apply the changes, shut down your guest operating system and then start the virtual machine again.`** / `Created hdd4 (+) sata:5 … state=disconnected …` / success | not captured |
| **running:** `--device-set hdd4 --size 256` | `Resize disk image '…harddisk8.hdd' up to 256` / **`Failed to resize: Unable to perform the action because the virtual machine is busy. The virtual machine is currently running. Please try again later.`** / `Failed to configure the virtual machine.` | not captured |
| **running:** `--device-del hdd4` | `Remove the hdd4 device.` / success | not captured |
| **running:** `--device-add net1` | `An incorrect parameter for --device-add is specified: net1` | 255 |
| **running:** `--device-add net` (no `--type`) | `The --type parameter is not specified.` / `Failed to configure the virtual machine.` | 255 |

### Findings

| Finding | Confidence |
|---|---|
| The `does not exist` error goes to **stderr** (nothing printed with `2>/dev/null`), exit 1. | confirmed for this message only |
| Plain 4 GB disk creation took **0.41 s** here. Creation is effectively instant on APFS; prealloc and other filesystems untested. | confirmed (this host/FS) |
| **Hot-add on a running VM is accepted as a config change but is NOT live**: the new disk shows `state=disconnected` and prlctl says a restart is required. | confirmed (hdd) |
| The restart notice appears **between** the `Creating` and `Created` lines on stdout, and the final `Created` line then carries an extra `state=disconnected` field. | confirmed |
| **Resize on a running VM is refused**: `Failed to resize: … the virtual machine is busy … currently running`. | confirmed |
| Deleting an hdd on a running VM is accepted (config removal); whether the guest still sees it until restart is **unknown**. No restart notice was printed for it. | confirmed (accepted), effect unknown |
| `net` add **requires `--type`**: without it → `The --type parameter is not specified.` (255). | confirmed |
| Exit codes for the running-VM hdd cases were not captured. | gap |

### Design impact

- **v2 results need `requires_restart`** (bool) for add on a running VM, plus a `warnings[]` line carrying prlctl's notice. Detect by the notice text and/or `state=disconnected` in the `Created` line and/or VM state ≠ stopped.
- **Static pre-check: resize requires a stopped VM** → 409 `virtual machine is running` before calling prlctl (matches prlctl's own refusal, gives a cleaner error).
- **Do not** pre-block add/del on running VMs (prlctl accepts them), but say precisely what happened (`applied_to_config: true`, `live: false`).
- E10 → **synchronous** for add/resize in v2.0 (0.4 s observed). Keep the orchestrator forward timeout as is. Revisit only if `prealloc` proves slow (optional E10b: `--alloc-policy prealloc --size 4096`).
- Per-type add requirements (from E13 + now): `hdd` (size **or** image), `cdrom` (**image or host_device**), `net` (**type required**), `serial` (one of device/output/socket — to confirm with no option), `sound`/`usb` (none, singletons).

### D9 — the existing executor hides stdout errors (found while reading `helpers/os.go`)

`SetVmDeviceOperation` runs prlctl through `helpers.ExecuteWithNoOutput` (`main.go:2302`). On failure it
returns `"<stderr>, err: <exit status>"`, and if **stderr is empty** it returns **`"empty output, err: exit status 255"`**
**discarding stdout**. E9 shows some prlctl errors are on stderr (`does not exist`) but others (e.g. `The sound0 device already exists.`)
may be on **stdout** — v1 callers would then see the useless text `empty output, err: exit status 255`.
→ v2 must use **`helpers.ExecuteWithOutput`** (`os.go:136`), which returns stdout, stderr and the exit code separately,
and map errors from **both streams + exit code**.

### Next (running VM is still up)
- Which stream carries the 255 errors: `prlctl set qa-1 --device-add net 2>/dev/null; echo "exit=$?"` and `… >/dev/null; echo "exit=$?"`.
- E6/E12 batch B: see chat.

## E9 stream check + E6 net on a running VM

| Command | Output | Exit |
|---|---|---|
| `--device-add net 2>/dev/null` (no `--type`) | *(nothing printed)* | **255** |
| **running:** `--device-add net --type shared` | `Creating net1 (+) type=shared mac=001C42578065 card=virtio` / **`Unable to commit VM configuration: The device cannot be added or removed while the virtual machine is running.Stop the virtual machine and try again.`** / `Failed to configure the virtual machine.` | not captured |

### Findings

| Finding | Confidence |
|---|---|
| `The --type parameter is not specified.` and `Failed to configure…` are on **stderr** (exit 255). With `does not exist` (stderr, exit 1), **parameter/validation errors are on stderr**. | confirmed |
| **Adding a `net` to a running VM is refused**: `The device cannot be added or removed while the virtual machine is running.` This **contradicts** hdd, where a running-VM add was accepted (config only, restart needed, E6 round 1). **Behaviour is per device type**, so no single "running VM" rule exists. | confirmed |
| The `Creating net1 (+) …` line is printed even though the add then fails → again a progress line is **not** a success signal. | confirmed |
| Stream of the `Unable to commit VM configuration: …` text | **unknown** (not piped) |

### Design impact

- **Per-type running-VM table is real**, so **do not hard-code one**: pass through to prlctl and **map by text**:
  `cannot be added or removed while the virtual machine is running` → **409** `vm_running`;
  `virtual machine is busy … currently running` → **409** `vm_running`; hdd add success + restart notice → **200/201 with `requires_restart:true`**.
  (O6 revised — see plan.) A cheap static pre-check is only worth it for **resize**, which is known to be refused.
- Because prlctl creates the MAC *before* failing, the failure leaves **no device** (Hardware not changed) — confirm with `list -i --json` if needed.
- Error classification must read **both streams** and the exit code (D9 stays; the evidence that errors are on stderr makes v1's `ExecuteWithNoOutput` less bad than feared for these messages, but `Unable to commit…` is unconfirmed).

### Still to do on the running VM
- `--device-add cdrom --image <iso>`; `--device-connect cdrom1`; `list` → `state`; `--device-disconnect cdrom1`; `--device-del cdrom1`.
- `--device-set hdd1 --disable` on the running VM; `--device-set net0 --adapter-type e1000`.
- Which stream carries `Unable to commit …`: `prlctl set qa-1 --device-add net --type shared 2>/dev/null; echo "exit=$?"`.

## E6 / E9 / E12 final round (running VM `qa-1`)

| Command | Output (key lines) | Exit |
|---|---|---|
| `--device-add net --type shared 2>/dev/null` (running) | stdout: `Creating net1 (+) …` only | **255** |
| `--device-add cdrom --image <iso>` (running) | `Creating cdrom1 (+) sata:5 … state=disconnected` / **restart notice** / `Created cdrom1 (+) … state=disconnected` / success | not captured |
| `--device-connect cdrom1` | `Connect device: cdrom1` / `Failed to connect device: The changes will take effect after you restart the virtual machine…` / `Failed to configure…` | not captured |
| `list -i --json … cdrom1` | `state: "disconnected"` | – |
| `--device-disconnect cdrom1` | `Disconnect device: cdrom1` / `Failed to disconnect device: The changes will take effect after you restart…` | not captured |
| `--device-del cdrom1` (running) | `Remove the cdrom1 device.` / success, **no restart notice** | not captured |
| `--device-set net0 --adapter-type e1000` (running) | `Configured net0 (+) type=shared … card=e1000` / success, **no restart notice** | not captured |
| `--device-set hdd1 --disable` (running) | restart notice **first**, then `Configured hdd1 (-) …` / success | not captured |
| `prlctl stop qa-1` | *(no output shown)* | – |

### Findings

| Finding | Confidence |
|---|---|
| **All error text is on stderr** (`Unable to commit VM configuration…` and `Failed to configure…` vanish under `2>/dev/null`; stdout keeps only `Creating net1 (+) …`). stdout never holds an error. | confirmed |
| `cdrom` add on a running VM is accepted but **not live** (`state=disconnected`, restart notice) — same as hdd. | confirmed |
| `--device-connect` / `--device-disconnect` on a device **added while running and still pending a restart** fail, and the error is the restart notice itself. | confirmed |
| `--device-del` of hdd/cdrom on a running VM is accepted **with no restart notice**; whether the guest still sees the device until restart is unknown. | confirmed (accepted), live effect unknown |
| `--device-set net0 --adapter-type e1000` on a running VM is accepted with **no** restart notice. A change of NIC model cannot really be live → **absence of the notice is not proof the change is live.** | confirmed (accepted), liveness unknown |
| `--device-set hdd1 --disable` on a running VM is accepted **with** the restart notice (printed *before* `Configured`). | confirmed |
| The restart notice is a single stable sentence: `The changes will take effect after you restart the virtual machine.` | confirmed |

### Running-VM matrix (observed, prlctl 27.1)

| Operation | hdd | cdrom | net |
|---|---|---|---|
| add | accepted, **not live** + notice | accepted, **not live** + notice | **refused** (`cannot be added or removed while … running`, 255) |
| delete | accepted, no notice | accepted, no notice | untested |
| set | resize **refused** (`busy`); `--disable` accepted + notice | untested | `--adapter-type` accepted, **no** notice |
| connect / disconnect | – | on a pending device: **fails** with the restart notice | – |

(serial, sound, usb on a running VM: not tested.)

### Design impact

- `requires_restart` = true when the output contains `The changes will take effect after you restart the virtual machine`
  **or** the final line has `state=disconnected` for an add on a running VM. Do not set it from the absence of the notice.
- Connect/disconnect: map the restart-notice failure to **409 `restart_required`**.
- v2 results for operations on a running VM should always include `vm_state` so the client can interpret `live:false`.
- **D9 corrected:** every error is on stderr, so v1's `ExecuteWithNoOutput` surfaces the real message in practice. The real loss in
  v1 is that **success output (the restart notice, the created name, `(+)/(-)`) is thrown away**; v2 still needs
  `ExecuteWithOutput` for that, not for errors.

### Left unverified (acceptable to ship v2.0 with documented behaviour, or run if you want certainty)
1. connect/disconnect on a **live** cdrom (needs a running VM and `--device-set cdrom0 --image <iso>` first).
2. serial `--socket` / `--device`; serial/sound/usb on a running VM; `--enable/--disable` for non-hdd types.
3. `--alloc-policy prealloc` timing; resize with a snapshot present; restorability of a snapshot after `destroy-image-force`.
4. Guest-visible effect of a running-VM delete / NIC change.
