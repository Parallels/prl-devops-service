# Task 08 — Documentation (guide pages, menu, reference, CHANGELOG)

**Depends on: 06, 07 · size: M** (was S: the guide section below is real writing work)

`AGENTS.md`: "When behavior or an API changes, update the matching page under `docs/docs/devops/` and `CHANGELOG.md`"; new endpoints need "a docs page".
This card produces **three kinds of documentation** — do not confuse them:

| Kind | Where | How |
|---|---|---|
| **A. Guide section (hand-written)** — how the v2 device API works, what works and what does not | `docs/docs/devops/vm-devices/*.md` + menu entry | written by hand, this card's main work |
| **B. API reference (generated)** | `src/docs/` (swagger), `docs/docs/devops/restapi/reference/**/index.md`, `docs/Parallels_Desktop_API.postman_collection.json` | `make generate-all-docs`; **never hand-edit** |
| **C. CHANGELOG** | `CHANGELOG.md` | by hand |

## How docs are added in this repo (verified against the snapshots feature, commit `3f43046a`)

- Jekyll site in `docs/`. A feature is a **folder** `docs/docs/devops/<feature>/` with an `index.md` (overview + prerequisites + links) and **one page per operation** (`snapshots/` = `index`, `create`, `list`, `revert`, `delete`).
- Front matter on every page:
  ```yaml
  ---
  layout: page
  title: <Section title>
  subtitle: <one line>
  menubar: docs_devops_menu
  show_sidebar: false
  toc: true          # index/long pages; snapshots index uses it, operation pages omit it
  ---
  ```
- **Menu** is `docs/_data/docs_devops_menu.yml`: add a group `- label: VM Devices` with `items:` of `name` + `link` (links **without** the site prefix, e.g. `/docs/devops/vm-devices/add/`), placed right after the `Snapshots` group (line ~76).
- **In-page links** use the full prefix: `/prl-devops-service/docs/devops/vm-devices/add/` (see `snapshots/create.md`).
- Operation page shape (copy `snapshots/create.md`): `# Title`, one sentence, `**Endpoint:**`, `**Description:**`, `**Example Request:**` (a `curl` with `Authorization: Bearer <YOUR_TOKEN>` against `https://api.example.com`), `**Input Reference (...):**` and `**Output Reference (...):**` JSON blocks.
- Pages are Liquid-processed: **never write `{{` or `{%`** in prose or JSON; single `{id}` path templates are fine (existing pages use them).
- Reference pages under `restapi/reference/` are **generated**: `make generate-all-docs` = `generate-swagger` + `generate-postman` + `generate-api-docs` (`go run src/api_documentation/api_generate.go`, Makefile `:229-246`). Swagger output lives in **`src/docs/`**, not `docs/`.
- Build/preview: `make build-docs`, `make serve-docs` (`cd docs && bundle exec jekyll …`, Makefile `:257-264`).

## A. Guide section — `docs/docs/devops/vm-devices/`

| File | Content |
|---|---|
| `index.md` | **Managing VM devices.** What a device is (disk, CD/DVD, network adapter, serial port, sound, USB). What v2 is and how it differs from `PUT /v1/machines/{id}/set` (**v1 stays and is unchanged**; v2 is typed, validated and returns what happened). Prerequisites (claims `LIST_VM`/`UPDATE_VM`, host or orchestrator, VM id or name). Links to the pages below. **A one-screen "At a glance" table: what works / what does not** (see §A.1). Note: "Verified against Parallels Desktop `prlctl` 27.1.0 (58756)." |
| `list.md` | `GET /v2/machines/{id}/devices` and `…/{name}`. Response shape, `boot_order`, `vm_state`, what `name` / `image` / `mac` mean and why **names are recycled** (identify a device by `image` or `mac`, not by `hdd1`). |
| `add.md` | `POST /v2/machines/{id}/devices`. One section per type (`hdd` new, `hdd` attach existing, `cdrom`, `net`, `serial`, `sound`, `usb`) with a request example, the required/forbidden fields (plan §3.1) and the response (`201`, `device.name` assigned by Parallels, `boot_order`). **You cannot choose the device name.** Running-VM behaviour. |
| `modify.md` | `PATCH …/{name}`: enable/disable, grow a disk, change a network adapter, serial output. **Disks can only grow** (shrink is refused). Needs a stopped VM for resize. |
| `remove.md` | `DELETE …/{name}?image=…`. **Detach vs destroy** with the exact consequences; the **snapshot restriction** (§A.2); recipes: *detach and re-attach a disk*, *move a disk to another VM* (detach → attach by `image`; never attach one image to two VMs), *free the space of a detached disk* (it stays in the `.pvm` bundle and accumulates). |
| `connect.md` | `POST …/{name}/connect` and `/disconnect`; what is verified and what is not. |
| `behavior-and-limits.md` | **The reference for "what works and what does not"**: the full support matrix (§A.1), running-VM rules, boot-order side effects, snapshots, error table (plan §3.5), orchestrator notes, the "not yet verified" list (plan §11). Every other page links here. |

Each operation page also states the **orchestrator paths** (`/v2/orchestrator/machines/{id}/devices…` and `/v2/orchestrator/hosts/{id}/machines/{vmId}/devices…`) and that responses are identical.

### A.1 Support matrix to publish in `index.md` (summary) and `behavior-and-limits.md` (full)

State **evidence level** per cell: ✅ verified on prlctl 27.1.0 · ⚠️ accepted by prlctl help but **not exercised** · ❌ not supported / refused.

| Type | Add | Modify | Remove | Connect / disconnect |
|---|---|---|---|---|
| **hdd** | ✅ new (size) · ✅ attach by `image` · ⚠️ `iface` `nvme`, `alloc_policy` prealloc | ✅ grow (`size_mb`) · ✅ enable/disable · ⚠️ `online_compact` · ❌ **shrink** (refused by the API) | ✅ detach · ✅ destroy · ✅ destroy_force | ⚠️ not exercised on a live disk |
| **cdrom** | ✅ **needs `image`** (cannot add an empty drive) | ⚠️ enable/disable only; ISO swap not yet supported | ✅ | ❌ fails on a device added while the VM is running (restart needed) · ⚠️ live device not exercised |
| **net** | ✅ **needs `net_type`** | ✅ `net_type`, `adapter_type` · ⚠️ `iface`, `mac` | ✅ | – |
| **serial** | ✅ `output` file · ⚠️ `socket` | ✅ `output` | ✅ | – |
| **sound** | ✅ **only one per VM** (singleton) | ⚠️ `output`/`input` not exercised | ✅ (then it can be added again) | – |
| **usb** | ✅ **only one per VM** (singleton) | ⚠️ Parallels does not support `set` for USB | ✅ (re-add does **not** restore its boot-order entry) | – |
| **fdd / parallel** | ❌ not supported by Parallels 27.1 (v1 accepts them but they always fail) | – | – | – |

**VM state** (rows for the same operation, publish as a second table):

| Operation on a **running** VM | Result |
|---|---|
| add hdd / add cdrom | accepted, **not live**: `requires_restart: true`, device is `disconnected` until the guest restarts |
| add net | ❌ refused (409 `vm_running`) |
| resize hdd | ❌ refused (409 `vm_running`) |
| remove hdd / cdrom | accepted (whether the guest sees it before a restart is **not verified**) |
| modify net adapter type | accepted, no restart notice (live effect **not verified**) |
| enable/disable hdd | accepted with `requires_restart: true` |
| connect/disconnect a device added while running | ❌ 409 `restart_required` |

### A.2 Must be said plainly (this is the customer's real scenario)

> **A disk that a snapshot references cannot be detached or destroyed.** Both `image=detach` and `image=destroy` return `409 snapshot_in_use` naming the snapshots, and the VM is left unchanged. Options: delete the snapshot first (the Snapshots API), or use `image=destroy_force&confirm=<name>` — which **deletes the disk files** and leaves the snapshot listed but very likely unrestorable. There is no non-destructive way to detach such a disk.

Also state explicitly: detach **does not delete** the image (it stays in the VM's `.pvm` bundle and accumulates); two VMs cannot share one disk image through this API (409 `image_in_use`); re-attaching the OS disk puts it **last** in the boot order; deleting `usb`/`cdrom` removes them from the boot order.

### A.3 Other things that do not work / are deferred (list in `behavior-and-limits.md`)

Choosing a device name · batch changes in one request · physical host disk passthrough (`device`, `passthr`) · serial host-port mapping · IP/DHCP/gateway options on network adapters · changing a disk's interface/position (remove + add instead) · cdrom ISO swap (pending) · attaching/creating `fdd` or `parallel`.

### A.4 Writing rules

- Plain, accurate, no marketing. Every claim in A.1/A.2 traces to `experiments.md` or `plan.md` §3/§11; if a statement is only "per prlctl help", it is ⚠️.
- Examples use the real request/response shapes from `plan.md` §3 (re-check against the swagger from card 06 before publishing).
- State the prlctl version the behaviour was verified on, once, in `index.md` and `behavior-and-limits.md`.

## B. Generated reference

1. `make generate-all-docs` after cards 06/07 are merged. Commit only what the generators produce; the diff should be the new `/v2/...` entries in `src/docs/*`, `docs/docs/devops/restapi/reference/machines/index.md` (+ `orchestrator/index.md`), and the Postman collection.
2. If `generate-api-docs` does not pick up `/v2` paths (it is driven by swagger tags/paths — **first `/v2` in the repo**, see card 01), fix the generator in `src/api_documentation/`, not the generated pages.

## C. CHANGELOG

`CHANGELOG.md`, section `## [1.2.0] - Unreleased` (current top): a `feat:` entry for the v2 device API in the file's prose style, mentioning the guide section; a `fix:` entry for the v1 `device/remove` if card 02 shipped (and link the guide's "migrating from v1" note to it).

## Done when

- `docs/docs/devops/vm-devices/` has the 7 pages; the menu shows **VM Devices** after Snapshots; every internal link resolves.
- `make build-docs` succeeds and the pages render (`make serve-docs`, check the menu, the two tables, the A.2 callout).
- The support matrix agrees with the API behaviour measured in card 09 — verified in its **Documentation verification** section D1–D4 (**update the matrix if QA disagrees**).
- `make generate-all-docs` diff is only the new v2 entries; CHANGELOG entry present.
- No `{{` / `{%` in any new page.

### Findings (card 08, 2026-12-01 handoff)

- The 7 pages + menu entry are written; the only `{{` in the section is the `{{ site.url }}{{ site.baseurl }}` token copied verbatim from `snapshots/index.md`.
- Generated reference: swagger was produced with `out/tools/swag init -g main.go` alone (Makefile's `generate-swagger` additionally runs `swag fmt`, which churns every annotation file); Postman and `restapi/reference/**` via `scripts/generate-postman.sh` + `go run src/api_documentation/api_generate.go`. The generator's output also carries **pre-existing** drift — the catalog HTTP routes from #626/#627 had never been regenerated into `restapi/reference/**` — so pages outside machines/orchestrator changed too. The committed set is now consistent with `src/docs/swagger.json`; that is generator output, not hand-editing.
- `make build-docs`/`serve-docs` could not run here (no Ruby/Jekyll toolchain on this machine): D2 (render, menu, links) rides with the card-09 human QA, alongside D3/D4.
- O11 (accepted default, recorded in plan): image paths are canonicalised + extension-allow-listed with **no root restriction**, documented as such in `behavior-and-limits.md` §Image paths.
