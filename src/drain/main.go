// Package drain holds the node's drain state (task 07): the small piece of
// shared truth that lets an operator take a node out of service, let running
// jobs finish up to DRAIN_TIMEOUT, replace the binary and bring it back
// without the load balancer or the orchestrator treating it as unhealthy.
//
// It is deliberately dependency-free (state, marker, callbacks): the health
// probe, the reload endpoints, the job manager, the shutdown path and the
// startup wiring each consult or extend it without importing one another.
package drain

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// StateActive is reported by the probe and the endpoints when serving.
	StateActive = "active"
	// StateDraining is reported while the node is out of admission.
	StateDraining = "draining"
	// ProbeDraining is the health probe status string while draining; the
	// orchestrator maps it to the host-level "draining" state.
	ProbeDraining = "DRAINING"
	// ProbeOK is the healthy probe status.
	ProbeOK = "OK"

	markerFileName = "drain.marker"
)

var (
	draining    atomic.Bool
	startedAt   atomic.Int64 // unix seconds, 0 when active
	reasonValue atomic.Value // string
	runningJobs atomic.Value // func() int

	hooksMu sync.Mutex
	hooks   []func(draining bool)

	// timeoutOverrideSeconds lets the drain endpoint carry a per-drain
	// timeout ("timeout_seconds") without the package importing config;
	// 0 means "use the caller's configured default".
	timeoutOverrideSeconds atomic.Int64
)

// IsDraining is the one-bit truth every gate reads.
func IsDraining() bool {
	return draining.Load()
}

// Status returns the endpoint-facing state: StateDraining or StateActive.
func Status() string {
	if draining.Load() {
		return StateDraining
	}

	return StateActive
}

// ProbeStatus returns the health-probe status string: "DRAINING" keeps the
// node reachable (HTTP 200) while telling orchestrators not to admit work.
func ProbeStatus() string {
	if draining.Load() {
		return ProbeDraining
	}

	return ProbeOK
}

// Begin puts the node into drain mode. It is idempotent: the second call
// returns false to say "already draining" and keeps the original start time.
// reason is operator-facing only ("endpoint", "signal", ...).
func Begin(reason string) bool {
	if draining.Swap(true) {
		return false
	}

	startedAt.Store(time.Now().Unix())
	reasonValue.Store(reason)

	notifyHooks(true)

	return true
}

// End leaves drain mode (undrain). Returns true when a drain was actually
// lifted.
func End() bool {
	if !draining.Swap(false) {
		return false
	}

	startedAt.Store(0)
	reasonValue.Store("")
	timeoutOverrideSeconds.Store(0)

	notifyHooks(false)

	return true
}

// StartedAt reports when the current drain began (zero time when active).
func StartedAt() time.Time {
	seconds := startedAt.Load()
	if seconds == 0 {
		return time.Time{}
	}

	return time.Unix(seconds, 0)
}

// SetRunningJobsCounter injects the counter the drain endpoints and the
// shutdown grace period use (startup wires it to the job manager; the
// package itself must not import the database layers).
func SetRunningJobsCounter(counter func() int) {
	if counter == nil {
		return
	}
	runningJobs.Store(counter)
}

// RunningJobs reports the jobs still in flight on this node; 0 when no
// counter is wired.
func RunningJobs() int {
	if stored := runningJobs.Load(); stored != nil {
		if counter, ok := stored.(func() int); ok {
			return counter()
		}
	}

	return 0
}

// SetTimeoutOverride pins the grace window for the current drain
// (timeout_seconds from the endpoint body); a non-positive argument clears
// the override.
func SetTimeoutOverride(seconds int) {
	if seconds < 0 {
		seconds = 0
	}
	timeoutOverrideSeconds.Store(int64(seconds))
}

// EffectiveTimeout answers "how long may running jobs still finish": the
// per-drain override when set, otherwise the caller-supplied configured
// default (config.Get().DrainTimeout()).
func EffectiveTimeout(fallback time.Duration) time.Duration {
	if seconds := timeoutOverrideSeconds.Load(); seconds > 0 {
		return time.Duration(seconds) * time.Second
	}

	return fallback
}

// RegisterHook subscribes to state transitions (true = entered draining,
// false = left draining). Hooks run synchronously in the caller of
// Begin/End and must not block; startup uses them to pause the stale-job
// watcher and to persist the drain marker.
func RegisterHook(hook func(draining bool)) {
	if hook == nil {
		return
	}

	hooksMu.Lock()
	defer hooksMu.Unlock()
	hooks = append(hooks, hook)
}

func notifyHooks(state bool) {
	hooksMu.Lock()
	subscribers := make([]func(bool), len(hooks))
	copy(subscribers, hooks)
	hooksMu.Unlock()

	for _, hook := range subscribers {
		hook(state)
	}
}

// --- restart marker ---------------------------------------------------------
//
// A plain crash and a planned upgrade must not blur together in the job
// history: jobs failed by the startup recovery say so with the right reason.
// Begin writes a marker into the database folder; the startup recovery
// consumes it once and chooses "interrupted by drain" for that pass.

// WriteMarker records that the current stop is a planned drain.
func WriteMarker(folder string) error {
	if folder == "" {
		return nil
	}

	if err := os.MkdirAll(folder, 0o750); err != nil {
		return err
	}

	return os.WriteFile(markerPath(folder), []byte(time.Now().UTC().Format(time.RFC3339)), 0o600)
}

// ConsumeMarker reports — once — whether the process stopped during a drain.
func ConsumeMarker(folder string) bool {
	if folder == "" {
		return false
	}

	path := markerPath(folder)
	if _, err := os.Stat(path); err != nil {
		return false
	}

	_ = os.Remove(path)

	return true
}

func markerPath(folder string) string {
	return filepath.Join(folder, markerFileName)
}
