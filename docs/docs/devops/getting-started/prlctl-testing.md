---
layout: page
title: Getting Started
subtitle: Testing against prlctl
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

# Testing against prlctl

Parallels Desktop is only ever spoken to through its command line. `prlctl` and
`prlsrvctl` are the whole interface: the service builds an argv, runs the
binary, and reads stdout back as JSON or as a sentence. That makes almost every
integration bug a contract bug — a flag spelled differently, a JSON key renamed,
a message rephrased out from under a parser — and it is why this area has a
dedicated test tier rather than a pile of mocks.

There are two tiers, both in `src/integration_test/prlctl/`, both behind build
tags so that `make test` never spawns a hypervisor:

| Tier | Build tag | Against | Runs on |
|---|---|---|---|
| Fake CLI | `prlctl_integration` | the real service, a fake `prlctl` | anywhere |
| Real CLI | `prlctl_real` | the real service, the real `prlctl` | macOS with Parallels Desktop |

The first tier is the one to run, and to extend. The second one exists to keep
the first honest.

## The fake CLI tier

`src/testsupport/fakeprlctl` is a working implementation of the parts of the two
binaries the service uses. It is not a stub that returns canned strings: it keeps
a JSON model of a host — VMs, states, snapshots, per-guest addresses — and
answers commands from it, so `prlctl set … --memsize 8192` followed by
`prlctl list --json` behaves like the tool.

```bash
make test-prlctl         # the whole suite, ~1 minute
make test-prlctl-race    # the same under the race detector
make test-prlctl-v       # verbose
```

The tests run the service as it runs in production: the same command
construction, the same `FindPath` resolution, the same JSON decoders, the same
event monitor, the same debounce and IP workers. What is faked is only the
hypervisor answering at the other end.

### How the fake gets on PATH

The fake is the test binary itself, re-executed. `fakeprlctl.Install` writes
small `prlctl`, `prlsrvctl`, `sudo`, `curl` and `wget` shims into a sandbox
directory and prepends it to `PATH`; each shim execs the test binary with
`PRLCTL_FAKE_ROLE` set to the role it was installed for, and the suite's
`TestMain` calls `fakeprlctl.Dispatch()` as its first statement, so a process
started by a shim answers as the CLI and never reaches the test runner.

Every call is appended to a JSON-lines log, which is what the assertions read:

```go
env.RequireArgv(t, "prlctl", "set", id, "--memsize", "8192")  // exact argv, already happened
env.RequireCall(t, "prlctl", "set", id)                       // same command, flags not pinned
env.WaitForCall(t, 5*time.Second, "prlctl", "stop", id)       // prefix, on a worker or after an event
env.ForbidCall(t, 2*time.Second, "prlctl", "delete", id)      // must not happen in the window
```

### Writing a test in this tier

Start from `pdenv.Boot`, which installs the fake, points the service at it, and
hands you an `Env` with a live API server and a websocket client:

```go
//go:build prlctl_integration

package prlctl_test

func TestStop_RunsTheCommandAndAnnouncesIt(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	go func() {
		_ = env.Service.StopVm(env.Ctx, fakeprlctl.UbuntuID, parallelsdesktop.DesiredStateFlags{})
	}()

	env.RequireArgv(t, "prlctl", "stop", fakeprlctl.UbuntuID)

	// The hypervisor is the one that reports the new state, exactly as it does
	// on a real host, so the test queues it rather than asserting it.
	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "stopped")
	message := stream.Await(t, 15*time.Second, "VM_STATE_CHANGED", func(m models.EventMessage) bool {
		return m.Message == "VM_STATE_CHANGED"
	})

	cached := cachedVm(t, env, fakeprlctl.UbuntuID)
	if cached.State != "stopped" {
		t.Errorf("the cache still says %q after the event", cached.State)
	}
	_ = message
}
```

Three things the suite depends on, and that break silently when ignored:

- **Drive state through the fake *and* the event.** The service's cache is
  authoritative for most guards, and it is only patched by the event stream.
  `env.SetState(t, id, "running")` does both and waits for the cache to agree.
  Setting only the fake's state leaves the service looking at a stopped VM.
- **Clear the call log before the action, not after.** A worker may have issued
  the call you are waiting for as part of start-up; clearing after the trigger
  erases the evidence and the test times out looking for a call that already
  happened.
- **One boot at a time.** The service is a singleton that spawns goroutines and
  PTY children, and the fake's identity comes from process environment. The
  suite does not use `t.Parallel()`; `pdenv.Boot` stops the previous service in
  its cleanup.

Useful switches: `pdenv.WithoutCli()` (pretend Parallels is not installed),
`pdenv.AsRoot()`, `pdenv.WithAPI()`, `pdenv.WithoutBackgroundWorkers()` (no
event monitor, no debounce worker), `pdenv.WithState(...)` (a hand-built host
instead of the seeded one). Set `PDENV_LOGS=1` to see the service's own log for a
run — nearly always faster than guessing why a background assertion failed.

### What the fake promises about the real tool

The fake encodes the contract the service relies on. When Parallels changes it,
the real tier says so, and the fake has to be updated to match:

- `prlctl --version` prints `26.2.2 (57373)`.
- The bulk `prlctl list -a -i --json` does **not** carry `Home`, which is why the
  service fetches a single VM to learn where its bundle lives.
- `prlctl snapshot-list <id> --json` keys entries by a **braced** uuid while the
  `parent` pointer is a plain one — the shape `unflattenVMSnapshots` needs.
- Creating a snapshot answers with a sentence, `The snapshot with id {…} has been
  successfully created.`, and the id has to be read out of it.
- `prlsrvctl info --license --json` prefixes the payload with
  `This feature is not available in this edition of Parallels Desktop.` on
  unlicensed hosts.
- `prlctl monitor-events --json` is one event per line, on a PTY, filtered to the
  account that owns the VM.
- `prlsrvctl user list --json` is the registry the service consults to answer
  "where does this user keep its machines". On boot the harness registers the
  account running the test in it, because a machine that has never heard of its
  own user cannot report a VM home for it — and the capacity snapshot needs one.

Two behaviours are worth knowing before writing an IP test: the resolved address
is deliberately kept when a live listing reports an empty one for a running VM
(`preserveResolvedIp`), and a resolved address only rewrites an
`NetworkInformation.IPAddresses` entry that already exists — it never creates
one.

## The real CLI tier

This tier asks the question the fake cannot: is what the fake believes actually
true? It runs the same service against the real binaries on a Mac and asserts the
shape of the payloads the service parses.

```bash
make test-prlctl-real
```

It skips itself on anything that is not macOS, and on a Mac without Parallels
Desktop, so a silent skip is normal — check the skip reason rather than the
green.

Everything is read-only. Two tests change state and are behind a second switch,
which additionally requires you to name a VM the suite owns:

```bash
PRLCTL_INTEGRATION_WRITE=1 PRLCTL_IT_VM=devops-it-my-vm make test-prlctl-real
```

A VM whose name does not begin with `devops-it-` is refused outright.

To refresh the fixtures the fake is built from, capture the real output:

```bash
make capture-prlctl-fixtures   # writes src/testsupport/fakeprlctl/testdata/real/
```

Commit nothing from that directory by itself: the files are evidence, and the
fake changes with them, in the same commit, with the assertions that pin the
difference.

## Running the service against the fake by hand

The fake is also a standalone binary, which is how you reproduce a customer's
`prlctl` interaction, or demo a host without Parallels:

```bash
make fake-prlctl-install
eval "$(src/.gotmp/fakeprlctl)"       # prints and exports the fake's environment
prlctl list --json                    # the fake answers
cat "$PRLCTL_FAKE_CALLS"              # every invocation, in order
```

`-user` chooses whose VMs the fake reports, `-state` installs a hand-written host
instead of the seeded inventory, and `-dir` reuses a sandbox between shells.

## Two things this tier found that are not test bugs

- The `/machines*` endpoints are only registered on macOS: the `host` module is
  stripped from the enabled list on every other platform. Tests for them skip
  here and run on the Mac, which is why the suite reports them as skipped rather
  than passing.
- `GET /config/parallels-desktop/license` is registered without a claim
  requirement, so an unauthenticated caller gets the licence serial. It is
  documented in a skipped test rather than fixed here, because the fix is an
  authorisation change and belongs in its own review.
