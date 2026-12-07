package drain

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func resetState(t *testing.T) {
	t.Helper()

	End()
	SetTimeoutOverride(0)
}

func TestDrainStateMachine(t *testing.T) {
	resetState(t)
	defer resetState(t)

	require.Equal(t, StateActive, Status())
	require.Equal(t, ProbeOK, ProbeStatus())
	require.False(t, IsDraining())
	require.True(t, StartedAt().IsZero())

	require.True(t, Begin("endpoint"), "first Begin enters drain")
	require.Equal(t, StateDraining, Status())
	require.Equal(t, ProbeDraining, ProbeStatus())
	require.True(t, IsDraining())
	require.False(t, StartedAt().IsZero())

	started := StartedAt()
	time.Sleep(1100 * time.Millisecond) // startedAt has second resolution

	require.False(t, Begin("again"), "second Begin is a no-op")
	require.Equal(t, started.Unix(), StartedAt().Unix(), "original start time kept")

	require.True(t, End())
	require.Equal(t, StateActive, Status())
	require.Equal(t, ProbeOK, ProbeStatus())
	require.False(t, End(), "second End is a no-op")
}

func TestEffectiveTimeout(t *testing.T) {
	resetState(t)
	defer resetState(t)

	fallback := 5 * time.Minute
	require.Equal(t, fallback, EffectiveTimeout(fallback), "no override falls back")

	SetTimeoutOverride(30)
	require.Equal(t, 30*time.Second, EffectiveTimeout(fallback))

	SetTimeoutOverride(-1)
	require.Equal(t, fallback, EffectiveTimeout(fallback), "negative clears")
}

func TestHooksFireOnTransitions(t *testing.T) {
	resetState(t)
	defer resetState(t)

	var seen []bool
	RegisterHook(func(draining bool) { seen = append(seen, draining) })

	Begin("test")
	Begin("test") // no hook: state unchanged
	End()

	require.Equal(t, []bool{true, false}, seen)
}

func TestRunningJobsCounter(t *testing.T) {
	resetState(t)
	defer resetState(t)

	require.Equal(t, 0, RunningJobs(), "no counter wired")

	SetRunningJobsCounter(func() int { return 3 })
	require.Equal(t, 3, RunningJobs())
}

func TestMarkerRoundTrip(t *testing.T) {
	folder := t.TempDir()

	require.False(t, ConsumeMarker(folder), "no marker yet")
	// Consume must not create either.
	_, err := os.Stat(filepath.Join(folder, markerFileName))
	require.True(t, os.IsNotExist(err))

	require.NoError(t, WriteMarker(folder))
	require.True(t, ConsumeMarker(folder), "planned stop reported once")
	require.False(t, ConsumeMarker(folder), "consumed")

	// The empty folder is the "nowhere to persist" case: neither call may
	// create a stray file or report a marker out of thin air.
	require.NoError(t, WriteMarker(""))
	require.False(t, ConsumeMarker(""))
}
