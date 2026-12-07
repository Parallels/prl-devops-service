# Feature Brief — VM device management API (v2): add / set / remove / connect

| Field | Value |
|---|---|
| Issue | not opened yet — open once this brief and [plan.md](plan.md) are agreed |
| Feature folder | `.ai-agents/features/vm-devices-api-v2/` |
| Status | **Design consolidated, tasks cut, no code written.** Experiments E1–E13 done ([experiments.md](experiments.md)); design in [plan.md](plan.md); cards in [tasks/](tasks/). GitHub issue not opened. |
| Audience | Back-end, `Parallels/prl-devops-service`, sources under `src/` |
| Source | Customer escalation (blocker for them) |
| Last verified against code | 2026-12-01, branch `dev` @ `5ee0c950`, `prlctl 27.1.0 (58756)` |

---

## 1. The request (verbatim)

> Please provide the fix from API side and could you please check internally for timelines for PD
> event fixes? As this is a major blocker for us.
>
> The device / remove passes validation in `VirtualMachineConfigRequestOperation.Validate()` but
> `SetVmDeviceOperation` has no remove case, so it returns an invalid-operation error. Can you
> implement it with `--device-del` and a `--detach-only` option, or tell us the supported way to
> detach a disk through the API?

Two separate asks:

1. **API fix** — in scope of this feature.
2. **"Timelines for PD event fixes"** — this is about Parallels Desktop itself, not this repo.
   Nothing in `prl-devops-service` can answer it. It needs routing to the PD team by whoever owns
   the customer relationship. Not tracked further in this folder.

## 2. Decision already taken

Keep `PUT /v1/machines/{id}/set` exactly as the generic passthrough it is today, and build a **v2**
that is easier to understand and exposes **add, set (update) and delete** for devices.

## 3. Confirmed root cause of the reported bug (v1)

| Where | What |
|---|---|
| `src/models/virtual_machine_config.go:137-146` | group `device` validation accepts `add`, `remove`, `set`, `disconnect` |
| `src/serviceprovider/parallelsdesktop/main.go:2254-2308` | `SetVmDeviceOperation` switch handles `add`, `set`, `connect`, `disconnect` — **no `remove`** → falls to `default` → `ErrConfigInvalidOperation` (400 `invalid operation remove`) |

So the report is accurate. Related defects in the same code, found while tracing it:

| # | Defect | Location |
|---|---|---|
| D1 | `remove` validated, not implemented (the report) | above |
| D2 | `connect` handled but rejected by validation; `disconnect` the reverse is fine | `virtual_machine_config.go:141-144` vs `main.go:2293` |
| D3 | `add` uses `op.Value` as the device type (`--device-add hdd`). **This is correct** (E1: prlctl takes the type and assigns the name itself; explicit names are rejected). The real gap is that the response never reports the assigned name (`hdd1`), so the caller must re-list the VM to find it | `main.go:2260-2289` |
| D4 | `add` accepts `fdd` and `parallel`; prlctl 27.1 **rejects both** (`An incorrect parameter for --device-add is specified`, E8), so those v1 requests can never succeed | `main.go:2266-2280` |
| D5 | Free-form `flags` / `options` are passed straight to prlctl; the only sanitising is stripping newlines. Nothing stops a caller passing `--destroy-image-force` | `virtual_machine_config.go:196-240` |
| D6 | Group `network` is accepted by validation but `ConfigureVm` only **logs** it — returns `Success` having done nothing | `main.go:1873-1874` |
| D7 | Failure of any op makes the handler return a whole-request error, so the per-operation `status` array is never shown on failure; earlier ops in the batch have already been applied (partial apply) | `main.go:1826-1906`, `controllers/machines.go:757-760` |
| D8 | Response never says which device was created | `controllers/machines.go:762-782` |
| D9 | Device ops run via `helpers.ExecuteWithNoOutput`: prlctl errors are on stderr (E9) so error text does reach the caller, but **all success output is discarded** (assigned name, `(+)/(-)`, restart notice) | `main.go:2302`, `helpers/os.go:98-134` |

D6 and D7 are outside this feature, but D6 is a silent-success bug worth its own issue.

## 4. Supported way to detach a disk **today** (answer for the customer, to be verified)

v1 has an escape hatch: group `cmd` runs `prlctl <operation> <vmId> <flags/options>`
(`main.go:2777-2800`). In principle:

```json
{ "operations": [ {
    "group": "cmd", "operation": "set",
    "options": [ { "flag": "device-del", "value": "hdd1" } ],
    "flags": [ "detach-only" ]
} ] }
```

Caveats — **do not give this to the customer until experiment E3 passes**:

- `RunCustomCommand` refuses unless the VM is `stopped`.
- `GetCmdArgs` emits flags **before** options → `prlctl set <id> --detach-only --device-del hdd1`.
  Whether prlctl accepts `--detach-only` ahead of `--device-del` is unknown. `--detach-only` is the
  documented default, so omitting the flag is probably equivalent and avoids the ordering question.
- Needs the cmd group's own claim path; confirm the customer's role has it.

## 5. What the feature must deliver

1. REST resource for devices on a VM with **list, add, modify, remove, connect, disconnect**.
2. Typed, validated request bodies per device type (no free-form flag soup).
3. `remove` with explicit disk-image handling: **detach (default, preserves image)**, destroy image,
   destroy image + snapshots.
4. Create returns the **assigned device name** and the resulting device.
5. Same surface on the orchestrator, forwarded to the host (both existing forwarding families:
   `/orchestrator/machines/{id}/…` and `/orchestrator/hosts/{id}/machines/{vmId}/…`).
6. v1 untouched in behaviour (see decision O1 in the plan about the one-line `remove` fix).
7. Swagger, docs page, CHANGELOG, tests.

## 6. Non-goals

- Changing v1 request/response shapes.
- Other `/set` groups (cpu, memory, boot, shared-folder, rosetta, time). A later v2 can follow the
  same pattern; not here.
- Fixing the PD event issue (see §1).
- Guest-side partition/filesystem work after attaching a disk.
