package startup

// Drain wiring (task 07). The drain package holds the state; startup wires
// the two things it cannot reach on its own without an import cycle: the
// running-jobs counter (database-backed) and the stale-job watcher pause
// (so a drained node's legitimately slow jobs are not reaped while the
// operator replaces the binary).

import (
	"sync"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data/interfaces"
	"github.com/Parallels/prl-devops-service/drain"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/serviceprovider"
)

// staleJobWatcher is the local-assertion shape startup already uses for the
// watcher (R-1 keeps DatabaseService closed).
type staleJobWatcher interface {
	StartStaleJobWatcher(basecontext.ApiContext)
	StopStaleJobWatcher()
}

var drainWiringOnce sync.Once

func wireDrain(ctx basecontext.ApiContext, dbService interfaces.DatabaseService) {
	drainWiringOnce.Do(func() {
		drain.SetRunningJobsCounter(func() int {
			db, err := serviceprovider.GetDatabaseService(ctx)
			if err != nil {
				return 0
			}
			jobs, err := db.GetJobs(ctx)
			if err != nil {
				return 0
			}

			owned := map[string]bool{}
			for _, id := range helpers.NodeIDAliases() {
				owned[id] = true
			}

			running := 0
			for _, job := range jobs {
				switch job.State {
				case constants.JobStateCompleted, constants.JobStateFailed, constants.JobStateSkipped:
					continue
				}
				// Ownerless rows (legacy) count too: they are this node's to
				// finish until somebody else claims them.
				if job.OwnerNode == "" || owned[job.OwnerNode] {
					running++
				}
			}

			return running
		})

		watcher, ok := dbService.(staleJobWatcher)
		if !ok {
			return
		}

		drain.RegisterHook(func(draining bool) {
			if draining {
				// The operator is taking this node out for an upgrade: stop
				// reaping stale jobs (the running ones are legitimately slow,
				// not ghosts) and mark the stop as planned so startup
				// recovery reports "interrupted by drain" rather than crash.
				watcher.StopStaleJobWatcher()
				if err := drain.WriteMarker(config.Get().DatabaseFolder()); err != nil {
					ctx.LogErrorf("[Drain] could not write drain marker: %v", err)
				}
				return
			}

			// Undrain: the node goes back to full service, so the watcher
			// resumes and the planned-stop marker is withdrawn (the stop is
			// no longer planned — a crash from now on reads as a crash).
			_ = drain.ConsumeMarker(config.Get().DatabaseFolder())
			watcher.StartStaleJobWatcher(ctx)
		})
	})
}
