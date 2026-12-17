---
layout: page
title: Telemetry
subtitle: Overview
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

# Telemetry

The service sends anonymous usage and stability data so we can see which parts of the API are slow or failing and
what kind of machines it runs on. It is designed to answer "where is the service unstable", not "who is using it".

## What is never sent

- Host names, IP addresses, user names, e-mail addresses, file paths.
- VM names or ids, job ids, catalog names, API keys, tokens or passwords.
- Request or response bodies, URLs with ids, and error or log text.

Anything that comes from a caller (a job type, a guest OS name, a command argument) is checked against a fixed list
and sent as `other` when it is not on it. Error messages are read on the machine to pick a category and are then
discarded; only the category is sent.

## Identity

Every event carries a `user_id` and a device id. Both are SHA-256 hashes of an install id. The raw id, the Parallels
Desktop license UUID and any client supplied source id are not sent, and the license serial is only sent hashed.
`user_id` is the only thing that links events together, and it says nothing about who or where the user is.

The install id comes from, in this order:

1. `TELEMETRY_INSTALL_ID`, if set. It is optional and most deployments never need it. It must be a random UUID (for
   example from `uuidgen`); anything else is ignored with a warning.
2. The machine id, so existing installs keep the `user_id` they have. On macOS this is the hardware id and survives
   reinstalls and upgrades. On Linux it is the DMI product UUID, then `/etc/machine-id`. It is **not** used inside
   Kubernetes (the service detects a pod from `KUBERNETES_SERVICE_HOST`), because there it is the node's id: a pod that
   moves would get a new user, and pods on one node would share one.
3. A random id stored in the service database (the single row in the `telemetry_identity` table). It is created the
   first time it is needed and every replica that uses the same database reads the same one, so a deployment keeps
   its `user_id` when pods are rescheduled or redeployed. This is what Kubernetes deployments use, with no
   configuration. The id is a random value that says nothing about the cluster or the customer.
4. A random id for this process, if none of the above is available (for example no SQL database). It changes on every
   restart.

`install_id_source` on every event says which one was used (`configured`, `machine`, `database` or `ephemeral`). Filter
out `ephemeral` when counting unique users.

If the database is deleted, or runs on storage that is lost when the pod restarts (SQLite without a volume), the
deployment gets a new id, the same way it loses its other data.

### Counting replicas

Every event also carries `instance_id`, a hash of a random value generated when the process starts. It is the same for
every event of one process and has nothing to do with the host or pod name. The number of distinct `instance_id`
values for one `user_id` in a time window, for example from the heartbeat, is the number of running replicas. A
restart or a rolling update gives a pod a new `instance_id`, so use a short window (a day or less) and `svc_uptime_hours`
if you want to ignore pods that have just been replaced.

Every event also carries `os` (`macos`, `linux` or `windows`), `architecture`, the service `version`, the enabled
modules (`enabled_modules`) and the Parallels Desktop edition and trial flag.

## Turning it off

Telemetry is off when no Amplitude key is available: there is no key compiled in and the `AMPLITUDE_API_KEY`
environment variable is empty. If the service is told the key is invalid it disables itself for the rest of the run.

## Events

High-volume data is aggregated in memory and sent every 5 minutes (and once more on shutdown), one event per distinct
combination of the grouping fields below.

### `PD-DEVOPS::API_STATS`

One event per route and outcome, covering every API call except health checks, `auth/token`, `/ws/subscribe` and
orchestrator refresh calls.

| Property | Meaning |
|---|---|
| `method`, `route` | HTTP method and the route **template**, for example `/api/v1/orchestrator/machines/{id}/status`. A request with no known template is `unmatched`. |
| `status_code` | HTTP status. |
| `error_class` | `none`, `client` (4xx), `auth` (401/403) or `server` (5xx). Only `server` is service instability. |
| `error_kind` | Probable cause, from a fixed list: `panic`, `timeout`, `database`, `parallels_desktop`, `host_unreachable`, `catalog_provider`, `disk_or_filesystem`, `validation`, `not_found`, `conflict`, `auth`, `rate_limited`, `client_other`, `other`, `none`. |
| `count`, `avg_ms`, `p50_ms`, `p95_ms`, `max_ms` | Number of calls and latency. Percentiles are bucket upper bounds, so they are estimates. |
| `window_seconds` | Length of the aggregation window. |

`error_kind` is chosen from the status code and from keywords in the error text. A large `server` / `other` count means
the keyword list needs another entry, not that the cause is unknown to the service.

### `PD-DEVOPS::API_PANIC`

Sent immediately when a handler panic is recovered: `method`, `route` and `panic_type` (the Go type of the panic
value). The message and stack trace are not sent.

### `PD-DEVOPS::JOB`

Sent once when a job finishes.

| Property | Meaning |
|---|---|
| `job_type`, `job_operation` | `catalog`, `machines`, `orchestrator` and `push`, `pull`, `create`, `deploy`; anything else is `other`. |
| `success`, `is_orchestrator_job` | Outcome, and whether the job mirrors one running on another host. |
| `duration_ms` | Time from job creation to its terminal state. |
| `steps_total`, `steps_completed`, `steps_failed` | Step counts. Jobs do not record per-step timings. |
| `error_kind`, `failed_step` | On failure only: the category from the list above and the step that failed, when it is a known step. |

### `PD-DEVOPS::COMMAND_STATS`

Duration and failures of the external tools the service runs, for `prlctl`, `prlsrvctl`, `prl_disk_tool`, `packer`
and `git`. Commands from other tools are not recorded, and arguments are never read beyond the subcommand.

| Property | Meaning |
|---|---|
| `tool`, `subcommand` | For example `prlctl` / `list`. A subcommand that is not on the known list is `other`. |
| `outcome` | `ok`, `error` or `timeout`. |
| `error_kind`, `exit_code` | Probable cause (as above, plus `not_installed`) and the process exit code. |
| `count`, `avg_ms`, `p50_ms`, `p95_ms`, `max_ms`, `window_seconds` | As for API stats. |

### `PD-DEVOPS::HEARTBEAT`

Sent at startup and every 30 minutes, with a host profile:

| Property | Meaning |
|---|---|
| `os_version`, `cpu_type`, `cpu_brand`, `cpu_physical_cores`, `cpu_logical_cores` | The machine class. |
| `memory_gb`, `disk_total_gb` | Rounded **up** to the next power of two. |
| `disk_free_pct` | Rounded **down** to a multiple of 10. |
| `pd_version` | Parallels Desktop version, when installed. |
| `vm_total`, `vm_running`, `vm_guest_os` | VM counts, and counts per guest OS id (`{"win-11": 3}`). Skipped if listing VMs takes more than 10 seconds. |
| `svc_goroutines`, `svc_heap_mb`, `svc_sys_mb`, `svc_uptime_hours` | Health of the service process, useful for spotting leaks. |

The VM counts describe the machine that runs the service. An orchestrator reports its own machine, not its hosts.

### `PD-DEVOPS::VM_OPERATION`

Sent once when a VM is pulled from a catalog, cloned, or created from a packer template, to show which kinds of VMs
are used and where their images live.

| Property | Meaning |
|---|---|
| `operation` | `pull`, `clone` or `create`. |
| `source` | `catalog_storage` (a storage provider directly), `catalog_manager` (through a catalog manager), `local_vm` (a clone) or `template`. |
| `guest_os` | The Parallels OS id of the VM, for example `win-11`, `macos` or `ubuntu`. Anything that is not a plain id is `other`. |
| `vm_type`, `architecture` | `pvm` / `macvm`, and `arm64` / `x86_64`. |
| `storage_provider` | For pulls: `local-storage`, `minio`, `artifactory`, `aws-s3`, `azure-storage-account`, `s3-compatible`, or `other`. |
| `cache_enabled`, `cache_hit` | For pulls: whether the local catalog cache is on and whether it already held the image (a miss downloads it). |
| `storage_class` | Where the VM is written: `default`, `internal`, `user_home`, `external_volume` or `other`. The path itself is never sent. |
| `image_size_gb`, `packed_size_gb` | Image size and transferred (compressed) size, rounded up to the next power of two. |
| `duration_ms`, `success`, `error_kind` | Time taken, outcome and, on failure, the cause category. |

Catalog and VM names, ids, versions and hosts are not sent. Clones started from the command line or from a PDFile are
not counted; neither are catalog pushes or imports.

### Other events

`PD-DEVOPS::START`, `START_API` and `START_ORCHESTRATOR` mark lifecycle.

### `DEVOPS::PULL_MANIFEST` (sent for a client)

Some clients cannot reach Amplitude themselves, so a pull request, or a `CLIENT` line in a PDFile, can carry a base64
event and the service sends it on the client's behalf. The service does not trust that payload:

- The event name must be `DEVOPS::PULL_MANIFEST` (or empty, which means the same). Any other name is dropped and the
  event is not sent.
- The only client values that are used are a client id and an `origin` label. Event properties, user properties and
  any other field are discarded.
- The client id (`app_id`, and optionally `device_id`) must be a random UUID. It is hashed before it is sent, so the
  same client has the same anonymous id on every service and the raw id never leaves the service. An id that is not a
  UUID, such as an email address or a username, is ignored and the service's own anonymous id is used instead.
- `origin` is a short lowercase label (letters, digits, `.`, `_`, `-`, up to 32 characters). Anything else is sent as
  `other`.
- The event carries the usual service properties, plus `success`, `client_identity` (`client` or `service`, showing
  which id was used) and `service_user_id` (the service's own anonymous id, so clients can be counted per service).
- Payloads over 8 KB are ignored, and the payload is never written to the log.

## Changes from earlier versions

- `PD-DEVOPS::CALL_API_ENDPOINT`, one event per request with the raw path, is replaced by `API_STATS`. Dashboards built
  on it need to move to the new event.
- The `hardware_id` and `pd_uuid` properties and the `sourceId` property are no longer sent.
