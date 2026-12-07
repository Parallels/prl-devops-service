package database

// Spike S3 — "do jobs survive a service restart?"
// (.ai-agents/features/tls-keychain-and-live-reload/experiments.md).
//
// Three things are pinned here, and nothing else:
//
//  1. A job is only ever its row in the `jobs` table (data/models/job.go):
//     the job manager has no in-process registry, so closing the pool and
//     reopening the same file is a faithful simulation of the process dying
//     and coming back. Phase 1 asserts the row comes back unchanged.
//  2. What the boot housekeeping does on the way back up. startup/main.go
//     calls RecoverOngoingJobsForNode(helpers.NodeIDAliases()) in SQL mode;
//     that flips this replica's pending/running rows to failed with
//     "Service crashed or was restarted", keeping progress and steps — so a
//     restart is recover-as-failed, never resume. It is also silent: no
//     timeout handler, therefore no JOB_UPDATED event and no placement
//     release (placement/sweeper.go documents that gap).
//  3. The stale-job watcher is the net for a job whose owner node never comes
//     back: DetectStaleJobs reaps it once it has been quiet for
//     config.DbGhostJobTimeoutMinutes (default
//     constants.DefaultGhostJobTimeoutMinutes) and fires the registered
//     timeout handler — the only one of the two paths that says anything.
//
// The clock goes through the task-15 `nowFn` seam, so the stale window is
// exercised without a single sleep.

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data/models"
)

// spikeRestartError is the error text recoverOngoingJobs writes (jobs.go:332).
const spikeRestartError = "Service crashed or was restarted"

// openSpikeDB opens — or reopens — the file-backed sqlite at path. Every call
// is a separate process from the service's point of view: a new connection, a
// new GormDatabase, nothing carried across in memory.
func openSpikeDB(t *testing.T, path string) *GormDatabase {
	t.Helper()

	ctx := basecontext.NewBaseContext()
	conn, err := NewDatabaseConnection(ctx, DatabaseConfig{Type: "sqlite", Path: path})
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if err := conn.AutoMigrate(allGormModels()...); err != nil {
		t.Fatalf("automigrate %s: %v", path, err)
	}
	t.Cleanup(func() { Close(ctx, conn) })

	return NewGormDatabase(ctx, conn)
}

// readSpikeJob reads the stored row back through the domain method, not raw
// SQL: what the API and the UI see after a restart is what this asserts.
func readSpikeJob(t *testing.T, g *GormDatabase, id string) models.Job {
	t.Helper()

	job, err := g.GetJob(basecontext.NewBaseContext(), id)
	if err != nil {
		t.Fatalf("get job %s: %v", id, err)
	}

	return *job
}

// TestRestartSpike_BootRecoveryAfterSimulatedRestart walks one seeded job
// table through a restart: seed → drop the connection → reopen → the two
// recovery paths startup relies on.
func TestRestartSpike_BootRecoveryAfterSimulatedRestart(t *testing.T) {
	// The ghost-job window is read from config on every DetectStaleJobs call;
	// pin it so the stale phase cannot be moved by the machine's environment.
	t.Setenv(constants.GhostJobTimeoutMinutesEnvVar, "5")

	steps := []models.JobStep{
		{Name: "clone", Weight: 1, State: constants.JobStateCompleted},
		{Name: "sysprep", Weight: 1, State: constants.JobStateRunning},
	}

	cases := []struct {
		id        string
		ownerNode string
		seedState constants.JobState
		seedError string
		progress  int

		// afterReopen is what the row must read as the moment it comes back:
		// the seed state, untouched — proof that state lives in the row and
		// that nothing in a fresh process knows the job was mid-flight.
		afterReopen constants.JobState
		// afterBoot is the state after RecoverOngoingJobsForNode(node-a).
		afterBoot constants.JobState
		// afterStale is the state after one DetectStaleJobs pass past the window.
		afterStale constants.JobState
		// bootError is non-empty for the rows boot recovery is expected to
		// mark; everything else must keep the error it was seeded with.
		bootError string
	}{
		{
			id: "own-running", ownerNode: "node-a", seedState: constants.JobStateRunning, progress: 40,
			afterReopen: constants.JobStateRunning, afterBoot: constants.JobStateFailed,
			afterStale: constants.JobStateFailed, bootError: spikeRestartError,
		},
		{
			id: "own-pending", ownerNode: "node-a", seedState: constants.JobStatePending,
			afterReopen: constants.JobStatePending, afterBoot: constants.JobStateFailed,
			afterStale: constants.JobStateFailed, bootError: spikeRestartError,
		},
		{
			// A row stamped with an identity this replica used before is still
			// its own work — helpers.NodeIDAliases() is what startup passes.
			id: "own-former-name", ownerNode: "node-a-old", seedState: constants.JobStateRunning, progress: 10,
			afterReopen: constants.JobStateRunning, afterBoot: constants.JobStateFailed,
			afterStale: constants.JobStateFailed, bootError: spikeRestartError,
		},
		{
			// Predates the owner_node field: nobody's is everybody's, so boot
			// recovery adopts it rather than leaving it running forever.
			id: "ownerless", seedState: constants.JobStateRunning, progress: 5,
			afterReopen: constants.JobStateRunning, afterBoot: constants.JobStateFailed,
			afterStale: constants.JobStateFailed, bootError: spikeRestartError,
		},
		{
			// Another replica is running this one right now. Boot recovery
			// must not touch it; only the watcher may, and only once it goes
			// quiet for the whole window — this is the "owner node never comes
			// back" case the drain feature has to survive.
			id: "other-node", ownerNode: "node-b", seedState: constants.JobStateRunning, progress: 60,
			afterReopen: constants.JobStateRunning, afterBoot: constants.JobStateRunning,
			afterStale: constants.JobStateFailed,
		},
		{
			id: "own-done", ownerNode: "node-a", seedState: constants.JobStateCompleted, progress: 100,
			afterReopen: constants.JobStateCompleted, afterBoot: constants.JobStateCompleted,
			afterStale: constants.JobStateCompleted,
		},
		{
			id: "own-failed", ownerNode: "node-a", seedState: constants.JobStateFailed,
			seedError: "host said no", progress: 70,
			afterReopen: constants.JobStateFailed, afterBoot: constants.JobStateFailed,
			afterStale: constants.JobStateFailed,
		},
	}

	root := basecontext.NewBaseContext()
	path := filepath.Join(t.TempDir(), "prl-devops.db")

	live := openSpikeDB(t, path)
	for _, c := range cases {
		if _, err := live.CreateJob(root, models.Job{
			ID: c.id, Owner: "alice", OwnerNode: c.ownerNode, State: c.seedState, Error: c.seedError,
			JobType: "vm.create", JobOperation: "create", Progress: c.progress, Steps: steps,
		}); err != nil {
			t.Fatalf("seed %s: %v", c.id, err)
		}
	}
	// What the dying process leaves behind, including the progress and steps
	// the job manager writes through UpdateJobProgressAndSteps.
	leftBehind := make(map[string]models.Job, len(cases))
	for _, c := range cases {
		leftBehind[c.id] = readSpikeJob(t, live, c.id)
	}

	// The crash: the pool goes away with the goroutines that were doing the work.
	if err := live.Disconnect(root); err != nil {
		t.Fatalf("simulated crash: %v", err)
	}
	restarted := openSpikeDB(t, path)

	// Phase 1 — durability. A fresh process reads exactly what the dead one
	// wrote: mid-flight jobs are still "running" at this instant, which is the
	// whole reason a boot-time sweep has to exist.
	for _, c := range cases {
		got, want := readSpikeJob(t, restarted, c.id), leftBehind[c.id]
		if got.State != c.afterReopen || got.OwnerNode != want.OwnerNode ||
			got.Progress != want.Progress || got.Error != want.Error ||
			got.CreatedAt != want.CreatedAt || got.Steps == nil || len(got.Steps) != len(want.Steps) {
			t.Errorf("after reopen %s: got %+v, want %+v", c.id, got, want)
		}
	}

	// Phase 2 — the startup call (startup/main.go:189-195), verbatim shape:
	// this replica's identity plus its aliases.
	var timeouts []models.Job
	restarted.SetJobTimeoutHandler(func(j models.Job) { timeouts = append(timeouts, j) })

	restarted.RecoverOngoingJobsForNode(root, []string{"node-a", "node-a-old"})

	for _, c := range cases {
		got := readSpikeJob(t, restarted, c.id)
		if got.State != c.afterBoot {
			t.Errorf("after boot recovery %s: state %q, want %q", c.id, got.State, c.afterBoot)
		}
		if c.bootError != "" {
			if got.Error != c.bootError {
				t.Errorf("after boot recovery %s: error %q, want %q", c.id, got.Error, c.bootError)
			}
			if got.Message != "" {
				t.Errorf("after boot recovery %s: message %q must stay untouched (job manager only)", c.id, got.Message)
			}
		} else if got.Error != c.seedError {
			t.Errorf("after boot recovery %s: error %q was rewritten, want %q", c.id, got.Error, c.seedError)
		}
		// Progress is kept: the row remains a record of how far it got, even
		// though nothing can pick the work up again.
		if got.Progress != c.progress {
			t.Errorf("after boot recovery %s: progress %d, want %d", c.id, got.Progress, c.progress)
		}
	}
	// Boot recovery is a plain bulk UPDATE: no timeout handler, so no
	// JOB_UPDATED event and no placement terminal hook — the UI and the
	// reservation ledger find out some other way (refetch / placement sweeper).
	if len(timeouts) != 0 {
		t.Errorf("boot recovery must be silent, fired for %+v", timeouts)
	}

	// Phase 3 — the node that never comes back. Push the clock one full
	// ghost-job window past the last progress update and run what the watcher
	// runs on each tick (database/jobs_watcher.go).
	window := time.Duration(constants.DefaultGhostJobTimeoutMinutes) * time.Minute
	restarted.nowFn = func() time.Time { return time.Now().Add(window + time.Minute) }
	restarted.DetectStaleJobs(root)

	for _, c := range cases {
		got := readSpikeJob(t, restarted, c.id)
		if got.State != c.afterStale {
			t.Errorf("after stale sweep %s: state %q, want %q", c.id, got.State, c.afterStale)
		}
		if c.afterStale == constants.JobStateFailed && c.afterBoot != constants.JobStateFailed &&
			!strings.HasPrefix(got.Error, "Job timed out after 5 minutes without a progress update.") {
			t.Errorf("after stale sweep %s: error %q, want the ghost-job timeout reason", c.id, got.Error)
		}
	}
	if len(timeouts) != 1 || timeouts[0].ID != "other-node" || timeouts[0].State != constants.JobStateFailed {
		t.Errorf("stale sweep must notify exactly once for the orphaned row, fired for %+v", timeouts)
	}

	// Second pass: the watcher must not re-notify rows already terminal.
	restarted.DetectStaleJobs(root)
	if len(timeouts) != 1 {
		t.Errorf("stale sweep re-fired on terminal rows: %+v", timeouts)
	}
}

// TestRestartSpike_ClusterWideRecoveryIsIndiscriminate pins the difference
// between the two recovery entry points, because the drain feature has to pick
// one: the unscoped RecoverOngoingJobs — startup's fallback for a backend that
// cannot scope, and what the legacy engine's Connect still does
// (data/main.go:671) — takes every replica's in-flight work down with it.
func TestRestartSpike_ClusterWideRecoveryIsIndiscriminate(t *testing.T) {
	root := basecontext.NewBaseContext()
	path := filepath.Join(t.TempDir(), "prl-devops.db")

	seed := []models.Job{
		{ID: "mine", OwnerNode: "node-a", State: constants.JobStateRunning, Progress: 30},
		{ID: "theirs", OwnerNode: "node-b", State: constants.JobStateRunning, Progress: 55},
		{ID: "theirs-pending", OwnerNode: "node-b", State: constants.JobStatePending},
		{ID: "theirs-done", OwnerNode: "node-b", State: constants.JobStateCompleted, Progress: 100},
	}
	live := openSpikeDB(t, path)
	for _, j := range seed {
		if _, err := live.CreateJob(root, j); err != nil {
			t.Fatalf("seed %s: %v", j.ID, err)
		}
	}
	if err := live.Disconnect(root); err != nil {
		t.Fatalf("simulated crash: %v", err)
	}
	restarted := openSpikeDB(t, path)

	restarted.RecoverOngoingJobs(root)

	for _, c := range []struct {
		id   string
		want constants.JobState
	}{
		{"mine", constants.JobStateFailed},
		{"theirs", constants.JobStateFailed},         // collateral damage, by design
		{"theirs-pending", constants.JobStateFailed}, // and again for pending
		{"theirs-done", constants.JobStateCompleted}, // terminal rows are never touched
	} {
		if got := readSpikeJob(t, restarted, c.id); got.State != c.want {
			t.Errorf("RecoverOngoingJobs %s: state %q, want %q", c.id, got.State, c.want)
		}
	}
	if got := readSpikeJob(t, restarted, "theirs"); got.Error != spikeRestartError || got.Progress != 55 {
		t.Errorf("RecoverOngoingJobs marks but does not erase progress: %+v", got)
	}
}
