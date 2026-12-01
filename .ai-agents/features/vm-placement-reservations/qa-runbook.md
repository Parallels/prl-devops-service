# QA runbook — capacity reservations on the local stack

**Feature under test:** `.ai-agents/features/vm-placement-reservations/` (orchestrator
capacity reservations, the per-replica identity that owns them, and the settings
that configure both).

**Stack:** `developer/docker-compose.dev.yml` — Postgres + catalog node +
orchestrator node in Docker, and the macOS host agent running natively. See
[Local testing stack](../../../docs/docs/devops/getting-started/local-testing-stack.md)
for what the stack is; this document assumes it and only drives it.

**Who runs it:** a human, on one Apple Silicon or Intel mac with Docker Desktop
and Parallels Desktop installed. Nothing here touches a lab, a cloud account or a
second machine.

---

## How to read this

- Cases are numbered **A–D** (plumbing), **E** (placement), **F** (identity and
  settings), **G** (failure modes). A plumbing case that fails invalidates
  everything below it — fix it before going on.
- Every case has **Proves / Run / Expect / If not**. *Expect* is the pass
  criteria; if what you see differs, you have a finding — record it in the table
  at the bottom with the exact command and the actual output.
- Copy whole blocks. They are written to be pasted into one zsh session in the
  repository root, and later blocks reuse variables from earlier ones.
- Two numbers decide most outcomes: **F_CPU**, the free logical CPUs on the host,
  and the row count of `resource_reservations`. Write both down each time you
  read them.

### Pass criteria for the feature as a whole

The bug this feature closes: two concurrent creates asked the same host the same
question, both were told the same free CPU count, and both were accepted — the
host ended over-committed with a negative `total_available`. So a run of this
runbook passes when:

1. Two concurrent creates that cannot both fit produce **one success and one
   refusal naming the CPU shortage** (E2).
2. Nothing is claimed by a read: the pre-flight endpoint leaves the ledger
   untouched (E4).
3. Capacity comes back: on completion, on refusal, and by lease expiry (E3, E5, G1).
4. A replica can say who it is, and renaming it takes its rows along (F1, F5).
5. `placement` appears in the module list exactly when it is enforcing (F2, F3).

---

## 0. Prerequisites

| Needed | Check |
|---|---|
| Docker Desktop running | `docker info >/dev/null && echo ok` |
| Parallels Desktop installed and licensed | `open -a Parallels` — and one small VM you are willing to clone |
| `curl`, `jq`, `openssl` | `command -v curl jq openssl` (`openssl` is used by `make dev-local-keys`) |
| A go toolchain for `make dev-local-build` | `go version` |
| ~30 GB free: the clone, the pushed pack, and the VMs this runbook creates | `df -h .` and Docker Desktop's disk usage |
| A VM to publish as the catalog image | `prlctl list -a` — pick a small one. It is only a payload: the CPU and memory charged come from the request, not from the bundle. |

Parallels Desktop is required because the host agent *is* the product under test
there; it cannot run in a container.

> **One host is enough**, and that is the honest limit of this stack: the `host`
> module is darwin-only, so a second candidate host means a second mac. Cases
> that need two candidates say so and give you the single-host variant.

---

## Part A — bring the stack up

### A1. The stack comes up healthy

**Proves** the three containers boot against one Postgres and answer.

```bash
cd /Users/carlos.lapao/code/GitHub/devops-workspace/devops-service
make dev-local-up
make dev-local-verify
```

**Expect** `dev-local-verify` to end with:

```
OK:   devops-postgres is healthy
OK:   devops-catalog is healthy
OK:   devops-orchestrator is healthy
OK:   127.0.0.1:5080 -> {"status":"OK",...}
OK:   127.0.0.1:5081 -> {"status":"OK",...}
Local testing stack is up.
```

Anything else exits 1 and prints the failing container's last 40 log lines — read
those before doing anything else.

**If not** — see the troubleshooting table at the end of the stack page. Most
common: `developer/config/keys/dev.keys` deleted (run `make dev-local-keys`), or
`developer/data/postgres` holding a cluster from an earlier config (`make
dev-local-reset`).

### A2. Both databases exist and are migrated

```bash
docker exec -i devops-postgres psql -U devops -d postgres -tA -c '\l' | cut -d'|' -f1 | grep devops
docker exec -i devops-postgres psql -U devops -d devops_orchestrator -tA -c '\dt' | head
```

**Expect** `devops`, `devops_catalog`, `devops_orchestrator`; and in the
orchestrator database a table list including `resource_reservations`,
`placement_guards`, `jobs`, `orchestrator_hosts`, `setting_values`.

**If not** `resource_reservations` is missing: the placement model is not
registered in `database/migrate.go` — stop, this is a build finding.

### A3. Session variables

Run these in the same shell for the rest of the runbook.

```bash
export ORCH=http://127.0.0.1:5081/api        # orchestrator node
export CAT=http://127.0.0.1:5080/api         # catalog node
export HOST=http://127.0.0.1:5090/api        # mac host agent
export PASS='Dev0ps-Loca1-Dev0ps'
export CATALOG_ID=qa-ubuntu VERSION=1.0.0 ARCH=arm64   # ARCH: arm64 on Apple Silicon, amd64 on Intel

# psql against the orchestrator database, parseable output
q() { docker exec -i devops-postgres psql -U devops -d devops_orchestrator -tA -c "$1"; }

# A root bearer token for any node
tok() { curl -fsS -X POST "$1/v1/auth/token" -H 'Content-Type: application/json' \
        -d "{\"username\":\"root\",\"password\":\"$PASS\"}" | jq -r .token; }
```

> `ARCH` must be the architecture of the VM you clone in C1 — an arm64 guest and an
> amd64 one are different manifests. Check it with
> `prlctl list -a --info | grep -E 'name|os|template'`.

---

## Part B — credentials

### B1. Tokens on both nodes

```bash
export TOK=$(tok $ORCH); echo "orchestrator token: ${TOK:0:12}..."
export TOK_CAT=$(tok $CAT)
[ -n "$TOK" ] && [ "$TOK" != "null" ] && echo orchestrator-auth-ok
[ -n "$TOK_CAT" ] && [ "$TOK_CAT" != "null" ] && echo catalog-auth-ok
```

**Expect** both `*-auth-ok` lines. The root password is re-applied at boot from
each node's config file, so it does not drift.

### B2. One API key on the catalog node

The key is what both the push (C2) and the host's pull authenticate with.
Created without a user it binds to root, which holds every claim.

```bash
curl -fsS -X POST "$CAT/v1/auth/api_keys" -H "Authorization: Bearer $TOK_CAT" \
  -H 'Content-Type: application/json' \
  -d '{"name":"qa-local","key":"qa-local","secret":"qa-secret"}' | tee /tmp/qa-key.json
export CAT_CON='provider=local-storage;host=qa-local:qa-secret@catalog:5080'
```

**Expect** a response containing `"encoded":"qa-local:qa-secret"`.

**If not** re-check B1. A key that later gets `403` is bound to no account; `401`
naming a claim means the bound account lacks it — different problems, read the
status.

### B3. Let the mac resolve `catalog` the way the containers do

The create request carries one connection string, and **two** processes read it:
the orchestrator container resolves the manifest from it, and the host agent on
your mac pulls the pack through it. Inside compose, `catalog` is Docker DNS; on
the mac it has to become loopback so the published port answers.

```bash
grep -q '[[:space:]]catalog$' /etc/hosts || sudo sh -c 'printf "127.0.0.1\tcatalog\n" >> /etc/hosts'
curl -fsS -o /dev/null -w 'catalog from the mac -> %{http_code}\n' http://catalog:5080/api/health/probe
docker exec devops-orchestrator sh -c 'curl -fsS -o /dev/null -w "catalog from the container -> %{http_code}\n" http://catalog:5080/api/health/probe'
```

**Expect** `200` twice. This is the single most common way the catalog create path
fails on this stack: `127.0.0.1:5080` in that string is unreachable from the
container, and `catalog:5080` is unreachable from the mac.

Remove the line when you finish (Cleanup).

---

## Part C — publish one catalog VM

The pack is only a payload. What matters for placement is that a manifest row
exists, because the orchestrator reads the VM's requirements from it.

### C1. Clone a VM to a directory the catalog node can see

`local_path` for a push must be a **directory** — the node zips it into the pack —
so this is a cloned `.pvm` bundle, not a `prlctl pack` archive.

```bash
prlctl list -a
export SRC_VM='<name-from-the-list>'
prlctl clone "$SRC_VM" --name qa-golden --destination /tmp
cp -R /tmp/qa-golden.pvm developer/data/catalog-machines/qa-golden.pvm
docker exec devops-catalog ls -l /var/lib/devops/catalog-machines/qa-golden.pvm
```

**Expect** the last command to list the bundle's files from *inside* the
container — that is the mount working, which is what the push will read.

Pick a small VM. This copy is the slowest step of the runbook, it doubles the
disk usage of whatever you clone, and the push compresses it into the container's
`/tmp` — check `df -h` on Docker Desktop if a push fails mid-way.

### C2. Push it through the catalog module

Pushing (rather than dropping files in the directory) is what creates the
manifest row the serving routes look up. Source and destination are the same
directory on purpose: the node stores into its own local-storage. It is a long
transfer, so it goes through the async route and a job.

```bash
PUSH_JOB=$(curl -fsS -X POST "$CAT/v1/catalog/push/async" \
  -H "Authorization: Bearer $TOK_CAT" -H 'Content-Type: application/json' -d @- <<JSON | jq -r .id
{
  "local_path": "/var/lib/devops/catalog-machines/qa-golden.pvm",
  "catalog_id": "$CATALOG_ID",
  "version": "$VERSION",
  "architecture": "$ARCH",
  "description": "QA placement fixture",
  "connection": "provider=local-storage;catalog_path=/var/lib/devops/catalog-machines"
}
JSON
)
echo "push job: $PUSH_JOB"
curl -fsS -H "Authorization: Bearer $TOK_CAT" "$CAT/v1/jobs/$PUSH_JOB" | jq '{state,message,error}'
```

**Expect** the job to reach `completed`. Re-run the second command until it does.

**If not** the error names what it disliked. `the path ... is not a directory`
means you copied a file rather than a bundle (C1); `missing local path` means the
body key is wrong; anything about the connection means `catalog_path` does not
match the mount.

### C3. The manifest is indexed and the bytes are published

```bash
q "select catalog_id,version,architecture,type,size,pack_size,pack_file,metadata_file from catalog_manifests"
docker exec devops-catalog ls -l /var/lib/devops/catalog-machines/
curl -fsS -o /dev/null -w 'pack HEAD -> %{http_code}\n' \
  -H "X-Api-Key: qa-local:qa-secret" \
  "$CAT/v1/catalog/local/$CATALOG_ID/$VERSION/$ARCH/pack"
curl -sS -o /dev/null -w 'unauthenticated -> %{http_code}\n' \
  "$CAT/v1/catalog/local/$CATALOG_ID/$VERSION/$ARCH/pack"
```

**Expect** one manifest row: `type` = `pvm`, a non-zero `size`/`pack_size`, and
`pack_file` / `metadata_file` naming `<catalog_id>-<arch>-<version>.pdpack` and its
`.meta` sidecar — which is what should now sit in the directory listing alongside
the bundle you copied in C1. Then `200` from the pack route with the key, and
`401` without it — **not** `404`, which would mean the serving routes were never
registered (`CATALOG_LOCAL_PATH` does not match the mount; the routes are
registered only when the path is usable).

---

## Part D — join the mac host

### D1. Build and run the agent

```bash
make dev-host-build
```

Then **in a second terminal** (this one blocks — the agent runs in the
foreground, and you will want its log for E7):

```bash
cd /Users/carlos.lapao/code/GitHub/devops-workspace/devops-service
make dev-host-run
```

**Expect** it to start listening on 5090 and stay running. Its state lives under
`~/.prl-devops-dev/`, never in the repository. Keep the first terminal — every
block after this one runs there.

### D2. Give the host a root password

The host's root password is generated randomly at first boot and not printed, so
without this you cannot query the host's own API — which Part F needs. Add one
line to `developer/config/host.yaml`, in the same `environment:` block as the
others:

```yaml
  ROOT_PASSWORD: "Dev0ps-Loca1-Dev0ps"
```

Then `Ctrl-C` the agent and run `make dev-host-run` again. The seed re-applies
the password at boot.

```bash
TOK_HOST=$(tok $HOST); [ -n "$TOK_HOST" ] && [ "$TOK_HOST" != "null" ] && echo host-auth-ok
```

### D3. Register it with the orchestrator

```bash
export ENROLL=$(curl -fsS -X POST "$ORCH/v1/orchestrator/enrollment-token" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' \
  -d '{"host_name":"mac-lab-1","ttl_minutes":60}' | jq -r .token)
echo "enrollment token: ${ENROLL:0:8}..."
make dev-host-register DEV_HOST_TOKEN="$ENROLL" DEV_HOST_NAME=mac-lab-1
```

**Expect** the register command to report success. Without a token it prints the
exact calls that mint one — that output is the help, not an error.

### D4. Baseline: the host is known and its numbers are sane

```bash
export HOST_ID=$(curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/hosts" | jq -r '.[0].id')
export F_CPU=$(curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/overview/$HOST_ID/resources" \
                 | jq -r '.total_available.logical_cpu_count')
echo "host id: $HOST_ID, free logical CPUs: $F_CPU"
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/overview/$HOST_ID/resources" \
  | jq '{total_available, total_in_use, pending_cpu, pending_memory}'
q 'select count(*) from resource_reservations'
```

**Expect** a host id; **F_CPU** a plausible number for your mac (typically
physical cores × 2 minus what the host keeps — on an 8-core machine expect
something around 12–15); `pending_cpu` absent or `0`; and `0` reservations on a
clean stack.

If F_CPU reads `null` or `0`, the host has not reported yet — wait for the next
hardware refresh (~30 s) and re-read. Still nothing: `docker logs
devops-orchestrator 2>&1 | tail -50`.

### D5. The plumbing works end to end

One create, comfortably small, before anything is asserted.

```bash
create_vm() { # create_vm <name> <cpu> <memory>
  local name=$1 cpu=$2 mem=$3 code
  code=$(curl -sS -o /tmp/qa-$name.json -w '%{http_code}' -X POST "$ORCH/v1/machines/async" \
    -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d @- <<JSON
{
  "name": "$name",
  "owner": "root",
  "architecture": "$ARCH",
  "catalog_manifest": {
    "catalog_id": "$CATALOG_ID",
    "version": "$VERSION",
    "architecture": "$ARCH",
    "connection": "$CAT_CON",
    "specs": { "cpu": "$cpu", "memory": "$mem" }
  },
  "start_on_create": false
}
JSON
)
  echo "$code $(jq -r .id /tmp/qa-$name.json)"
}

job() { curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/jobs/$1" \
        | jq '{id,state,message,error,progress}'
}

OUT=$(create_vm qa-plc-smoke 1 1024); echo "$OUT"; SMOKE_JOB=${OUT##* }
```

**Expect** `202 <job-id>`, then the job walking to `completed` — poll it:

```bash
job "$SMOKE_JOB"
```

with the log telling the story:

```bash
docker logs devops-orchestrator 2>&1 | grep Placement | tail -10
```

Expect `[Placement] Admitted job=... host=... cpu=1 pending_cpu=... available_cpu=...`.

**If not**

| Where it stops | Look at |
|---|---|
| `400 Invalid request body` | `name`, `architecture` and `catalog_manifest` are required; only `catalog_manifest` is supported on the async route |
| `Cannot determine VM requirements for catalog ...` | B3 (address resolution) or B2 (key claims). The orchestrator itself contacts the catalog to read the manifest |
| Admitted, then the job fails on the host | the host's own terminal window — usually the pack pull. `docker exec devops-catalog ls -l /var/lib/devops/catalog-machines` and re-run C3 |
| Never leaves `pending` | `docker logs devops-orchestrator 2>&1 | tail -50` |

**Do not go on until this passes.** Everything below depends on the same path.

---

## Part E — placement

Read the ledger the same way every time:

```bash
res() { q "select job_id,host_id,node_id,vm_name,cpu,memory from resource_reservations order by job_id"; }
```

Clean up between cases so F_CPU is stable (see Cleanup): delete the VMs you
created, then confirm `res` is empty. Keep the D5 smoke VM until **E3** has run —
that case depends on it being registered.

### E1. Two creates that both fit share one host

**Proves** the ledger charges, it does not reserve a seat: several creates are
expected to keep landing on the same good host while it has room.

```bash
res   # must be empty
( create_vm qa-plc-e1a 1 1024 & create_vm qa-plc-e1b 1 1024 & wait )
res
```

**Expect** both `202`; **both rows on the same host id**; Σ `cpu` = 2. Then both
jobs reach `completed`.

### E2. Two concurrent creates that cannot both fit — the original bug

This is the case the feature exists for.

```bash
res   # empty
N=$F_CPU        # each request alone fits exactly; together they cannot
( create_vm qa-plc-e2a $N 1024 > /tmp/qa-e2a.out & \
  create_vm qa-plc-e2b $N 1024 > /tmp/qa-e2b.out & wait )
cat /tmp/qa-e2a.out /tmp/qa-e2b.out
```

Both calls return `202` immediately — the claim happens inside the job, not in
the handler — so the assertion is on the two jobs:

```bash
job $(awk '{print $2}' /tmp/qa-e2a.out); job $(awk '{print $2}' /tmp/qa-e2b.out)
docker logs devops-orchestrator 2>&1 | grep -E 'Placement|skipped' | tail -20
```

**Expect**, exactly one of each:

- one job `completed`, one job `failed` whose `error` contains
  `CPU: required <N> logical CPUs, available <M>` with `M` ≈ F_CPU − N. With a
  single candidate host the refusal normally comes from the validation loop, and
  the whole error reads
  `No host available to create the virtual machine:`
  newline `Host mac-lab-1 skipped: Insufficient host resources: CPU: required <N> logical CPUs, available <M>`.
  Which of the two refusal sites fires depends on the interleaving — **the
  substring is the assertion**, not which site produced it.
- `[Placement] Admitted job=... host=... cpu=... pending_cpu=... available_cpu=...`
  for the winner, and for the loser either
  `Host mac-lab-1 skipped: Insufficient host resources: CPU: ...` (validation) or
  `[Placement] Capacity claim refused for job <id> on host <id>: CPU: required <N>
  logical CPUs, available <M>` (claim)
- exactly one row in the ledger while the winner is in flight.

**This is the regression.** If both jobs complete, two VMs were created for
capacity that only covered one, and the host's `total_available` will have gone
negative — read it before you clean up:

```bash
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/overview/$HOST_ID/resources" \
  | jq '.total_available.logical_cpu_count'
```

**If not**

- Both refused: your requests were bigger than what one host can ever take.
  Lower N and try F_CPU−1; the pair must each fit alone and not together.
- Refusal names VMs rather than CPUs: a `MAX_VMS_PER_HOST` is in force — see F6
  for setting it from the settings service, then re-run.
- The loser's error is something else entirely: capture the whole job JSON; that
  is a finding.

### E3. A name already spoken for is refused, and its charge is not left behind

**Proves** the cluster-wide name guard, and that a refused claim leaves nothing
in the ledger.

Run this **before** the cleanup that removes the D5 VM — it needs that VM still
registered.

```bash
res   # empty
OUT=$(create_vm qa-plc-smoke 1 1024); echo "$OUT"    # the exact name D5 created
job "${OUT##* }"; res
```

**Expect** the job to fail with an error naming the conflict —
`VM name "qa-plc-smoke" is already in use by owner root` — rather than a CPU
shortage, and `res` to be **empty** afterwards: a claim that is refused is given
back, it does not stack. This is also the case that proves the guard is
cluster-wide rather than per-host: the name lives in the ledger, not on the host.

### E4. Reading is free: ten pre-flights change nothing

**Proves** the distinction between "would fit" and "is mine" — the requirement
check is a pure read.

```bash
res | wc -l                                   # write the number down
for i in $(seq 10); do
  curl -sS -o /dev/null -X POST "$ORCH/v1/orchestrator/machines/check" \
    -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d @- <<JSON
{ "owner": "root", "host_id": "$HOST_ID", "machine_name": "qa-plc-check-$i",
  "requirements": { "cpu": $F_CPU, "memory": 1024 } }
JSON
done
res | wc -l                                   # must be the same number
docker logs --since 2m devops-orchestrator 2>&1 | grep -c 'Admitted job'
```

**Expect** identical row counts before and after, and the same `Admitted` count
as before the loop (zero if the ledger was empty). `host_id` pins the check to
your host so the verdict is unambiguous; `machine_name` additionally exercises
the name guard on the read path, which must also stay free of side effects.

The body is the **check** shape, not the create shape: `requirements` (numbers,
not strings) or `catalog_id` — never both.

### E5. Capacity comes back when the job finishes — and is visible while it runs

```bash
OUT=$(create_vm qa-plc-e5 1 1024); echo "$OUT"; JOB=${OUT##* }
res                       # one row for that job
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/overview/$HOST_ID/resources" \
  | jq '{pending_cpu, pending_memory}'
job "$JOB"                # wait for completed
sleep 5; res              # the row is gone
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/overview/$HOST_ID/resources" \
  | jq '{pending_cpu, pending_memory}'
docker logs devops-orchestrator 2>&1 | grep 'Released job' | tail -3
```

**Expect** `pending_cpu` to read **1** while the create is in flight and to be
absent (or `0`) once it is done — this endpoint reports the figure placement will
subtract, which is the larger of the ledger and what the host reports for itself,
so a reservation is visible before the VM it pays for exists anywhere. Then
`[Placement] Released job=<id> outcome=...` and the ledger back to its baseline
count. If the row lingers, note how long you waited: the lease is the backstop,
not the mechanism.

### E6. The explicit-host path counts too

**Proves** bypassing selection does not bypass the arithmetic.

```bash
res   # empty
curl -sS -o /tmp/qa-e6.json -w '%{http_code}\n' -X POST \
  "$ORCH/v1/orchestrator/hosts/$HOST_ID/machines/async" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d @- <<JSON
{ "name": "qa-plc-e6", "owner": "root", "architecture": "$ARCH",
  "catalog_manifest": { "catalog_id": "$CATALOG_ID", "version": "$VERSION",
    "architecture": "$ARCH", "connection": "$CAT_CON",
    "specs": { "cpu": "$(( F_CPU + 1 ))", "memory": "1024" } } }
JSON
job $(jq -r .id /tmp/qa-e6.json); res
```

**Expect** the job to fail with the CPU shortage and no row left behind. An
explicit-host create that is admitted with more CPUs than the host has is a
finding.

### E7. The host's own gate, and the ratio that re-opens it

The orchestrator's ledger stops creates it selects for. The host can enforce the
same arithmetic on its side too — which is what catches a create submitted
straight to the host, bypassing selection entirely. It is off by default, so an
upgrade changes nothing for deployments that oversubscribe on purpose.

```bash
curl -fsS -X PUT "$ORCH/v1/orchestrator/hosts/$HOST_ID/settings/values/VM_CPU_ADMISSION_ENABLED" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"true"}'
curl -fsS -X POST "$ORCH/v1/orchestrator/settings/sync" -H "Authorization: Bearer $TOK" \
  -H 'Content-Type: application/json' -d "{\"target\":\"host:$HOST_ID\"}"
curl -fsS -H "Authorization: Bearer $TOK_HOST" "$HOST/v1/settings/values" \
  | jq '.effective[] | select(.key=="VM_CPU_ADMISSION_ENABLED") | {effective,source}'
```

**Expect** the sync to report the host `applied` (not `skipped`, not `error`), and
the host to read `effective: "true"`. If the host still says `false`, the push did
not land — check `q 'select host_id,status,last_error from settings_sync_states'`.

Now bypass the orchestrator completely and ask the host directly for more CPU than
it has:

```bash
host_create() { # host_create <name> <cpu>   — straight to the host, no selection, no ledger
  local name=$1 cpu=$2
  curl -sS -o /tmp/qa-$name.json -w '%{http_code}\n' -X POST "$HOST/v1/machines/async" \
    -H "Authorization: Bearer $TOK_HOST" -H 'Content-Type: application/json' -d @- <<JSON
{ "name": "$name", "owner": "root", "architecture": "$ARCH",
  "catalog_manifest": { "catalog_id": "$CATALOG_ID", "version": "$VERSION",
    "architecture": "$ARCH", "connection": "$CAT_CON",
    "specs": { "cpu": "$cpu", "memory": "1024" } },
  "start_on_create": false }
JSON
  job $(jq -r .id /tmp/qa-$name.json)
}

host_create qa-plc-e7-refused $(( F_CPU + 1 ))
host_create qa-plc-e7-absurd  $(( F_CPU * 4 ))
```

**Expect** `202` from both POSTs (the gate runs inside the job), then both jobs
`failed` with an error containing `cpu admission refused: required <N> logical
CPUs, available <M>`, and in the host's window:

```
[VmCapacity] Create rejected op=... required=<N> available=<M> cpus usable=... in_use=... pending=... ratio=1
```

The `absurd` one is the case that must never pass the gate. The `+1` one is the
boundary: the host's pool is `(logical_cpus − SYSTEM_RESERVED_CPU) × ratio` minus
what *it* counts as in use, which can sit slightly above the F_CPU the orchestrator
publishes. If `F_CPU + 1` is admitted, that is not the bug — copy the numbers from
its `Create admitted` line into the results table and note the boundary. Only the
`absurd` refusal is required here; the exact arithmetic is E2 and E6's job on the
orchestrator side.

Then the same call at a size that fits, to see the gate let it through:

```bash
host_create qa-plc-e7-ok 1
```

```
[VmCapacity] Create admitted op=... cpus=1/<usable> memory=1024/<usable-mem> ...
```

Finally the ratio knob, which is there for operators who *want* oversubscription:

```bash
curl -fsS -X PUT "$ORCH/v1/orchestrator/hosts/$HOST_ID/settings/values/VM_CPU_OVERCOMMIT_RATIO" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"2.0"}'
curl -fsS -X POST "$ORCH/v1/orchestrator/settings/sync" -H "Authorization: Bearer $TOK" \
  -H 'Content-Type: application/json' -d "{\"target\":\"host:$HOST_ID\"}"
host_create qa-plc-e7-ratio $(( F_CPU + 1 ))
```

**Expect** the size that was just refused to now be admitted, with `ratio=2` in
the `[VmCapacity]` line and `usable` roughly doubled. A gate that refuses at ratio
2.0 what it refused at 1.0 is not scaling what it claims to scale.

Delete the VMs this case created (`qa-plc-e7-ok`, and `qa-plc-e7-ratio` if it was
admitted — the refused ones created nothing), then turn both keys off (value
`false` / delete them, then sync): leaving the gate on will interfere with the
F-cases.

### E8. Not covered by this stack: hopping to the next candidate

The acceptance list has a case this stack cannot run: two 2-CPU creates admitted on
host A, then a 9-CPU request that must be **refused A and accepted by the next
candidate host**. That needs a second mac — the `host` module does not exist in a
Linux container, so there is no second candidate to hop to here.

If you do have two macs, join both (D1–D4 twice, two `DEV_HOST_NAME`s) and run the
sequence verbatim; what to watch for:

- the ledger shows the two 2-CPU rows on A and Σ `cpu` = 4 there;
- the 9-CPU create's log shows `Host A skipped: Insufficient host resources: CPU:
  required 9 logical CPUs, available M`, then `[Placement] Admitted job=...
  host=<B>` — the refusal moves on, it does not fail the create;
- no charge is left on A for that job: `res` shows one row, on B.

On one mac, mark this row in the results table as *needs a second host* rather than
passing it on the strength of E2.

---

Every claim in this part has a single anchor: one boot log line.

```bash
docker logs devops-orchestrator 2>&1 | grep 'Capacity reservations enabled'
```

**Expect** `[Placement] Capacity reservations enabled (node=orchestrator-local, ttl=120m)`
— the node id from `developer/config/orchestrator.yaml`, the TTL at its default.
If this line is absent, placement is not enforcing and nothing in Part E meant
anything.

### F1. The hardware endpoint says who the replica is

```bash
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/config/hardware" \
  | jq '{orchestrator_node_id, machine_id, enabled_modules, sql_database_type}'
```

**Expect**

- `orchestrator_node_id` = `orchestrator-local` (the pin),
- `machine_id` present and non-empty — on Docker it is usually the container's
  hostname (a short id), because a container cannot always read the platform
  UUID. **Write it down**: it is the key for F4, and it changes when the
  container is recreated, so re-read it after every `docker compose up`.
- `enabled_modules` contains `placement` and `sql_database`,
- `sql_database_type` = `postgres`.

### F2. A host reports neither

```bash
curl -fsS -H "Authorization: Bearer $TOK_HOST" "$HOST/v1/config/hardware" \
  | jq '{orchestrator_node_id, machine_id, enabled_modules}'
```

**Expect** both identity fields **absent** (not empty strings — omitted), and no
`placement` in its module list: a host does not admit creates, and `host`/`cache`
exist only on darwin.

### F3. The module is reported only when it is enforcing

```bash
curl -fsS -X PUT "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RESERVATION_ENABLED" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"false"}'
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/config/hardware" | jq '.enabled_modules'
res; create_vm qa-plc-f3 1 1024; res      # the two counts must be equal
```

**Expect** `placement` gone from the module list while the override is stored, and
the ledger unchanged by that create: the switch is read per request and per
dispatch, so no restart is involved on either side.

Then remove it and confirm both halves of the recovery:

```bash
curl -fsS -X DELETE "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RESERVATION_ENABLED" \
  -H "Authorization: Bearer $TOK"
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/config/hardware" | jq '.enabled_modules'
res; create_vm qa-plc-f3b 1 1024; res     # now the second count is one higher
docker logs --since 2m devops-orchestrator 2>&1 | grep 'Admitted job' | tail -2
```

**Expect** `placement` back, and charging resumed. No restart needed for this
either — but note for the record whether `docker restart devops-orchestrator`
changes anything about the F1 anchor line; it should come back identical.

### F4. A per-replica value wins over the shared one — and only for its own machine

```bash
export MID=$(curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/config/hardware" | jq -r .machine_id)

curl -fsS -X PUT "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RESERVATION_TTL_MINUTES" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"30"}'
curl -fsS -X PUT "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RESERVATION_TTL_MINUTES?node=$MID" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"15"}'
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/settings/values" \
  | jq '[.values[] | select(.key=="PLACEMENT_RESERVATION_TTL_MINUTES") | {scope,value}]'
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/settings/values" \
  | jq '.effective[] | select(.key=="PLACEMENT_RESERVATION_TTL_MINUTES")
        | {key, node_value, orchestrator_value, effective, source, shadowed_by}'
```

**Expect** two stored rows — one with `scope` `orchestrator`, one with
`scope` `node:<machine-id>` — and one effective entry whose `effective` is `15`,
whose `source` is `node_db`, and whose `shadowed_by` marks the shared `30` as
hidden. That pair is what the UI needs to explain why editing the shared value
changed nothing. Then restart and confirm the anchor line:

```bash
docker restart devops-orchestrator
docker logs --since 2m devops-orchestrator 2>&1 | grep 'Capacity reservations enabled'
```

**Expect** `ttl=15m`. The TTL and the sweep interval are read once at boot, which
is why the settings API marks them `requires_restart` — confirm that too:

```bash
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/settings/definitions" \
  | jq '.definitions[] | select(.key|startswith("PLACEMENT")) | {key, default_value, applies_to, requires_restart}'
```

**Expect** `PLACEMENT_RESERVATION_TTL_MINUTES` and
`PLACEMENT_RECONCILE_INTERVAL_SECONDS` with `requires_restart: true`,
`PLACEMENT_RESERVATION_ENABLED` with `false`, the two
`VM_CPU_*` keys `applies_to: host`, the rest `applies_to: orchestrator`, and the
defaults `120` / `30` / `false` / `1`.

Delete both overrides when done:

```bash
curl -fsS -X DELETE "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RESERVATION_TTL_MINUTES?node=$MID" -H "Authorization: Bearer $TOK"
curl -fsS -X DELETE "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RESERVATION_TTL_MINUTES" -H "Authorization: Bearer $TOK"
```

### F5. Renaming the replica takes its rows with it

The interesting one: an operator renames a replica through the UI, and nothing
may be left belonging to the retired name.

```bash
# one reservation and one owned job in flight
create_vm qa-plc-f5 1 1024
q "select job_id,node_id from resource_reservations"
q "select id,owner_node,state from jobs where owner_node <> '' order by created_at desc limit 3"

curl -fsS -X PUT "$ORCH/v1/orchestrator/settings/values/ORCHESTRATOR_NODE_ID?node=$MID" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"orchestrator-berlin"}'
```

**Expect**

```bash
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/config/hardware" | jq '.orchestrator_node_id'
# -> "orchestrator-berlin"

q "select distinct node_id from resource_reservations"
# -> orchestrator-berlin only; the old name is gone

q "select distinct owner_node from jobs where owner_node <> ''"
# -> orchestrator-berlin, no rows left under the previous name

docker logs --since 3m devops-orchestrator 2>&1 | grep -E 'Re-attributed|Retired node identity'
# -> [Placement] Re-attributed N reservation(s) from node "orchestrator-local" to "orchestrator-berlin"
# -> [Database] Retired node identity "orchestrator-local" -> "orchestrator-berlin" across M job(s)
```

The `jobs` check is the durable one: a create that finishes before the PUT leaves
no reservation behind, and then the ledger query is legitimately empty — say so in
the notes rather than counting an empty result as a pass, and re-run with a larger
memory (`create_vm qa-plc-f5 1 8192`) to stretch the pull if you want the ledger
re-attribution seen live. The `Re-attributed N reservation(s)` line with `N = 0` is
the honest record of that timing.

A half-finished rename is recoverable by design: **re-save the same value**
(`orchestrator-berlin`) and the two updates run again, and both are idempotent.
If a re-save reports the rows did not follow, that is a real finding — capture
the message and `docker logs devops-orchestrator 2>&1 | tail -40`.

Then delete the override and note what happens:

```bash
curl -fsS -X DELETE "$ORCH/v1/orchestrator/settings/values/ORCHESTRATOR_NODE_ID?node=$MID" -H "Authorization: Bearer $TOK"
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/config/hardware" | jq '.orchestrator_node_id'
docker restart devops-orchestrator
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/config/hardware" | jq '.orchestrator_node_id'
```

**Expect** the in-process name to fall back to a derived identity (the machine id
or hostname) immediately, and to return to the config-file pin
`orchestrator-local` after the restart. The gap between those two is **known and
expected**: the fallback derives from the environment, and this pin lives in the
config file, which the derivation cannot see. Record both values — if the first
and second are the same, that is also fine (and simpler); what must not happen is
a name change without the rows following it (checked above).

### F6. A host-only key is refused on a replica's scope

```bash
curl -sS -o /tmp/qa-f6.json -w '%{http_code}\n' \
  -X PUT "$ORCH/v1/orchestrator/settings/values/VM_CPU_ADMISSION_ENABLED?node=$MID" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"true"}'
cat /tmp/qa-f6.json
```

**Expect** `400` with `setting VM_CPU_ADMISSION_ENABLED applies to hosts only`.
Such a row would be stored, read by nobody, and look like it had taken effect.

Also confirm the reverse — the identity has exactly one home:

```bash
curl -sS -o /tmp/qa-f6b.json -w '%{http_code}\n' \
  -X PUT "$ORCH/v1/orchestrator/settings/values/ORCHESTRATOR_NODE_ID" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"shared-name"}'
cat /tmp/qa-f6b.json
```

**Expect** `400` reading
`setting ORCHESTRATOR_NODE_ID is per-replica: write it to scope node:<machine-id>; this machine's id is "<MID>"`
— it must name the scope to use **and this machine's id**. An operator told only
"wrong scope" will retry somewhere else that is also wrong.

### F7. Two machines may not answer to one name

```bash
curl -sS -o /tmp/qa-f7a.json -w '%{http_code}\n' \
  -X PUT "$ORCH/v1/orchestrator/settings/values/ORCHESTRATOR_NODE_ID?node=BB-BB-BB-BB" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"collision"}'

curl -sS -o /tmp/qa-f7b.json -w '%{http_code}\n' \
  -X PUT "$ORCH/v1/orchestrator/settings/values/ORCHESTRATOR_NODE_ID?node=$MID" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"  collision  "}'
cat /tmp/qa-f7a.json /tmp/qa-f7b.json
```

**Expect** the first `200`, the second `400` reading
`identity "collision" is already used by node BB-BB-BB-BB; identities must be unique per machine`
— it must **name the machine that already holds it**, because "another replica
answers to this name" is only actionable if you can tell which one. The
surrounding spaces must not smuggle it past the check. Then the self-exemption:
re-saving the same value under the machine that already holds it is not a
collision with yourself, and a form that re-POSTs itself must keep working.

```bash
curl -sS -o /tmp/qa-f7c.json -w '%{http_code}\n' \
  -X PUT "$ORCH/v1/orchestrator/settings/values/ORCHESTRATOR_NODE_ID?node=BB-BB-BB-BB" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"collision"}'
```

**Expect** `200`.

Clean up:

```bash
curl -fsS -X DELETE "$ORCH/v1/orchestrator/settings/values/ORCHESTRATOR_NODE_ID?node=BB-BB-BB-BB" -H "Authorization: Bearer $TOK"
```

### F8. Hosts never receive a replica's rows

The worst failure this feature could ship with: one replica's identity or tuning
broadcast to every host in the fleet. The host bundle is built from an allow-list
of host scopes, so it cannot happen — check it anyway.

```bash
curl -fsS -X PUT "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RECONCILE_INTERVAL_SECONDS?node=$MID" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"7"}'
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/hosts/$HOST_ID/settings/values" \
  | jq '.bundle | keys | map(select(startswith("PLACEMENT")))'
```

**Expect** `[]` — no `PLACEMENT_*` key in the bundle the host is going to receive
(`.bundle` is exactly what the next push will write there). And the orchestrator
still reads its own value:

```bash
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/settings/values" \
  | jq '.effective[] | select(.key=="PLACEMENT_RECONCILE_INTERVAL_SECONDS") | .effective'
```

**Expect** `7`. Delete the override afterwards.

---

## Part G — failure modes

### G1. A create interrupted by a crash is reclaimed by the lease

**Proves** the lease is the backstop when no release ever comes, and that the
TTL override is what lets you test it in minutes.

```bash
curl -fsS -X PUT "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RESERVATION_TTL_MINUTES" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"1"}'
curl -fsS -X PUT "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RECONCILE_INTERVAL_SECONDS" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"5"}'
docker restart devops-orchestrator
docker logs --since 2m devops-orchestrator 2>&1 | grep 'Capacity reservations enabled'   # ttl=1m

create_vm qa-plc-g1 1 1024
res                                                   # row present
docker restart devops-orchestrator                    # the release never comes
res                                                   # row still there (orphan)
sleep 90; res                                         # reclaimed
```

**Expect** the orphaned row to disappear within about a TTL plus a sweep, with a
sweeper line rather than a hook line doing it:

```bash
docker logs --since 5m devops-orchestrator 2>&1 | grep -E 'Expired|Reconciled|Released'
```

Expect `[Placement] Expired N reservation(s) past their lease` and/or
`[Placement] Reconciled N orphan reservation(s)`, and **no**
`[Placement] Released job=<that id>` — the sweeper took it, not the completion
hook. Which of the two fires depends on whether the job row is still around and
non-terminal.

**This is the safety net for the whole feature**: a replica that dies mid-create
must not strand capacity for an hour. Restore the defaults when done (delete both
overrides, restart).

### G2. Recovery on boot touches this replica's work only

**Proves** a restart does not sweep another replica's running jobs. With one
replica on this stack, verify the shape of it rather than the separation:

```bash
q "select id,owner_node,state from jobs where state in ('running','pending')"
docker restart devops-orchestrator
sleep 10
q "select id,owner_node,state,error from jobs where state in ('running','pending')"
```

**Expect** jobs owned by this replica's identity (current or a name it used
before) marked failed with `Service crashed or was restarted`; jobs with an empty
`owner_node` adopted and failed too; nothing else touched. Note what you see for
the identity used *before* the F5 rename — a row under the retired name must
still be treated as this replica's own work.

### G3. Disabling placement returns the pre-feature behaviour

```bash
curl -fsS -X PUT "$ORCH/v1/orchestrator/settings/values/PLACEMENT_RESERVATION_ENABLED" \
  -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' -d '{"value":"false"}'
docker restart devops-orchestrator
create_vm qa-plc-g3 $(( F_CPU )) 1024        # the size that E2 refused
res                                           # no row: nothing is claiming
docker logs --since 2m devops-orchestrator 2>&1 | grep Placement
```

**Expect** no `[Placement]` claim lines (`Reconciler not started (reservations
disabled)` is acceptable), no ledger row, and the create accepted — the documented
rollback, which is what makes the feature safe to ship on by default. Delete the
override and restart to return.

### G4. Optional: no ledger, no create (fail closed)

The guarantee under test: if the reservation store cannot be reached, a create is
**not** admitted on trust — it fails with "Cannot verify host resources right
now, please retry" (503) instead of falling back to the old guess-and-hope path.

```bash
docker stop devops-postgres
create_vm qa-plc-g4 1 1024
docker logs --since 2m devops-orchestrator 2>&1 | grep -E 'claim unavailable|Placement'
docker start devops-postgres
sleep 10; make dev-local-verify
```

**Expect** a `[Placement] Capacity claim unavailable for job <id> on host <id>: ...`
line and no `Admitted` line for that job.

**Read this before you run it.** On this stack Postgres backs everything, so the
job row itself may fail to be written before placement is ever consulted — in that
case the create fails for a different reason and the case proves nothing. **Only
the `claim unavailable` line counts as a pass**; a generic failure is not one. If
you cannot get the line, say so in the results rather than ticking it, and note
what the job failed with. Restart the orchestrator afterwards
(`docker restart devops-orchestrator`) so it drops its poisoned pool.

---

## Cleanup

```bash
# VMs created by this runbook (the orchestrator's view of them; note the capital
# ID/Name keys this endpoint uses)
curl -fsS -H "Authorization: Bearer $TOK" "$ORCH/v1/orchestrator/machines" \
  | jq -r '.[] | select(.Name|startswith("qa-plc-")) | .ID' \
  | while read -r id; do curl -fsS -X DELETE "$ORCH/v1/orchestrator/machines/$id" -H "Authorization: Bearer $TOK" >/dev/null; done
prlctl list -a | grep qa-plc-            # and remove any strays in Parallels

# Leftovers you should now have none of
q 'select job_id,host_id,node_id,vm_name from resource_reservations'
q 'select scope,key,value from setting_values order by scope,key'
q 'select host_id,status,last_error from settings_sync_states'   # drift rows from E7/F8

# The stack
make dev-local-down          # keeps data
make dev-local-reset         # empties developer/data, including the catalog fixture

# Your /etc/hosts line from B3
sudo sed -i '' '/[[:space:]]catalog$/d' /etc/hosts
```

Leave `developer/config/keys/dev.keys` in place — regenerating it logs everyone
out and makes stored catalog-manager credentials unreadable.

---

## Results

| # | Case | Pass | Notes / actual output |
|---|---|---|---|
| A1 | stack healthy | ☐ | |
| A2 | databases + `resource_reservations` | ☐ | |
| B1–B3 | credentials, `catalog` resolves from both sides | ☐ | |
| C1–C3 | catalog VM published | ☐ | |
| D1–D4 | host joined, baseline F_CPU = ____ | ☐ | |
| D5 | one create works end to end | ☐ | |
| E1 | two that fit share the host (Σ cpu = 2) | ☐ | |
| **E2** | **concurrent over-size pair: one admitted, one refused naming the CPU shortage** | ☐ | |
| E3 | duplicate name refused, charge not left behind | ☐ | |
| E4 | 10 pre-flights, ledger unchanged | ☐ | |
| E5 | released on completion; `pending_cpu` while in flight | ☐ | |
| E6 | explicit-host path counts | ☐ | |
| E7 | host gate refuses the absurd size; ratio re-opens it | ☐ | record the boundary numbers |
| E8 | next-candidate hop | ☐ | needs a second mac — see the case |
| F1 | hardware endpoint: node id, machine id, modules | ☐ | |
| F2 | host reports neither identity field | ☐ | |
| F3 | `placement` follows enforcement | ☐ | |
| F4 | node layer wins; `requires_restart` flags | ☐ | |
| **F5** | **rename moves reservations and job ownership** | ☐ | |
| F6 | host key refused on node scope; identity refused in shared scope | ☐ | |
| F7 | identity collision refused, names the holder | ☐ | |
| F8 | node rows never reach a host bundle | ☐ | |
| G1 | orphaned lease reclaimed | ☐ | |
| G2 | boot recovery scope | ☐ | |
| G3 | flag off = pre-feature behaviour | ☐ | |
| G4 | (optional) store unreachable ⇒ create refused, not admitted | ☐ | often inconclusive on one database — see the case |

**Verdict:** ☐ feature works ☐ findings filed (link: ______)

---

## Appendix — where to look when something is unclear

**Log anchors** (`docker logs devops-orchestrator 2>&1 | grep Placement`):

| Line | Means |
|---|---|
| `Capacity reservations enabled (node=..., ttl=...m)` | enforcing, with this identity and lease. The anchor for Part F |
| `Reconciler not started (reservations disabled)` | the rollback lever is down |
| `SQL database unavailable, capacity reservations disabled` | no SQL handle — the legacy posture. Should be impossible on this stack |
| `Admitted job=... host=... cpu=... pending_cpu=... available_cpu=...` | a claim was taken |
| `Capacity claim refused for job <id> on host <id>: CPU: required N logical CPUs, available M` | the arithmetic refused it |
| `Capacity claim unavailable for job <id> on host <id>: ...` | the store could not be reached — fail closed, create refused with 503 |
| `Released job=... outcome=...` | capacity came back through the job hook |
| `Expired N reservation(s) past their lease` | the sweeper reclaimed a lease nobody released |
| `Reconciled N orphan reservation(s)` | the sweeper reclaimed claims whose job is terminal or gone |
| `Capacity release for job <id> failed (lease will reclaim): ...` | the release errored; the lease is now the safety net |
| `Re-attributed N reservation(s) from node "a" to "b"` | rename moved the ledger |
| `Retired node identity "a" -> "b" across N job(s)` | rename moved job ownership |
| `Recovered and failed ongoing jobs after restart` | boot recovery ran (G2) |
| `No node identity, skipping ongoing job recovery` | an unidentifiable replica — it recovers nothing, deliberately |

**Tables** (`q '...'`, database `devops_orchestrator`):

| Table | Read it to answer |
|---|---|
| `resource_reservations` | who is holding capacity, on which host, under which node id, until when |
| `placement_guards` | per-host lock rows; a stuck seq is not a bug, the value is irrelevant |
| `jobs` (`owner_node`) | which replica claimed a job |
| `setting_values` (`scope`,`key`,`value`) | every override, including the `node:` ones |
| `catalog_manifests` | the fixture exists, with its pack file, size and type |
| `settings_sync_states` (`host_id`,`status`,`last_error`) | whether a settings push reached the host |
| `job_links` | orchestrator job ↔ host job |

**Endpoints**

| Node | Path | For |
|---|---|---|
| 5081 | `GET /api/v1/config/hardware` | identity, module list, SQL engine |
| 5081 | `GET /api/v1/orchestrator/overview/{id}/resources` | `total_available`, `pending_cpu`, `pending_memory` |
| 5081 | `GET /api/v1/orchestrator/hosts`, `/hosts/{id}` | host list, one host |
| 5081 | `POST /api/v1/machines/async` | the create under test |
| 5081 | `POST /api/v1/orchestrator/hosts/{id}/machines/async` | explicit-host create |
| 5081 | `POST /api/v1/orchestrator/machines/check` | pre-flight (must not claim) |
| 5081 | `GET /api/v1/jobs/{id}` | job state, message, error |
| 5081 | `GET /api/v1/settings/values`, `/settings/definitions` | effective view, catalog |
| 5081 | `PUT/DELETE /api/v1/orchestrator/settings/values/{key}[?node=<machine-id>]` | orchestrator layer / one replica's layer |
| 5081 | `GET /api/v1/orchestrator/hosts/{id}/settings/values` | what that host will hold after the next push |
