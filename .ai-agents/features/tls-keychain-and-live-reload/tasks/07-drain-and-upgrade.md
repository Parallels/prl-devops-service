# Task 07 — Drain mode, orchestrator tolerance, upgrade runbook

**Depends on: 01 (S3), 06 · size: M**

Read [00-implementation-guide.md](00-implementation-guide.md) first (API contract §5).

1. **Drain:** `POST /v1/config/tools/drain` / `undrain` (`SUPER_USER_ROLE`) and the SIGTERM path. `GET /health/probe` (`restapi/health_controller.go`) returns `{"status":"DRAINING"}` with HTTP 200 while draining. New jobs and long operations get 503 + `Retry-After`; running jobs finish up to `DRAIN_TIMEOUT` (default 5 min); host reports `draining`.
2. **Orchestrator tolerance:** `GetHostHealthCheckState` (`orchestrator/get_hosts_health_check.go`) maps anything but `OK` to `"unhealthy"`; add a `draining` state and audit every consumer of `HealthyState`/`"unhealthy"` (`orchestrator/common.go`, `check_host_requirements.go`, `clone_/delete_host_*`). A `draining` host, or one failing N consecutive health checks, keeps its last known VM state and is skipped by host selection; it is not flushed as unhealthy. Check `get_hosts_health_check.go` and the event handlers first; follow `src/orchestrator/AGENTS.md`.
3. **Interrupted jobs:** jobs are persisted and a stale-job watcher exists (`database/jobs_watcher.go`, `DetectStaleJobs`, `Recover`, `RecoverByNode` in `database/jobs.go`). Per S3, add "mark interrupted on startup" only if that machinery leaves jobs stale after a restart; reuse it, do not build a second one.
4. **Runbook:** drain, wait, replace binary, `launchctl kickstart -k system/<label>` (`cmd/register_with_orchestrator.go:254-276`), re-admit.
5. **Stretch (separate card if pursued):** listener-fd handoff or `SO_REUSEPORT` under launchd for a refusal-free upgrade. Only if a spike shows launchd `KeepAlive` tolerates it.
