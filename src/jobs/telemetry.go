package jobs

import (
	"time"

	"github.com/Parallels/prl-devops-service/constants"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/telemetry"
)

// Job telemetry is anonymous by construction: one event per finished job with
// durations, counts and labels from closed vocabularies. Job ids, owners,
// record names, messages and error text are never sent. Job type, operation and
// step names can come from callers (the generic jobs endpoint accepts free
// text), so each is checked against a fixed list and reported as "other"
// otherwise.

var (
	telemetryJobTypes = map[string]bool{"catalog": true, "machines": true, "orchestrator": true}
	telemetryJobOps   = map[string]bool{"push": true, "pull": true, "create": true, "deploy": true}

	telemetryJobSteps = map[string]bool{
		constants.ActionValidatingRequest: true, constants.ActionCheckingLocalCatalog: true,
		constants.ActionCheckingRemoteCatalog: true, constants.ActionDownloadingManifest: true,
		constants.ActionCreatingDestinationFolder: true, constants.ActionDownloadingPackFile: true,
		constants.ActionCachingPackFile: true, constants.ActionCopyingFromCache: true,
		constants.ActionDecompressingPackFile: true, constants.ActionCleaningStructure: true,
		constants.ActionRegisteringMachine: true, constants.ActionRenamingMachine: true,
		constants.ActionStartingMachine: true, constants.ActionUploadingPackFile: true,
		constants.ActionInitialize: true, constants.ActionDecompressor: true,
		constants.ActionDownloader: true, constants.ActionUploader: true, constants.ActionCleaningUp: true,
		constants.ActionPullValidateStage: true, constants.ActionPullCheckCacheStage: true,
		constants.ActionPullCacheStage: true, constants.ActionPullRegisterVm: true,
		constants.ActionPullRenameVm: true, constants.ActionPullStartVm: true,
		constants.ActionPushValidateStage: true, constants.ActionPushCompressStage: true,
		constants.ActionPushCheckRemoteStage: true, constants.ActionPushUploadPackStage: true,
		constants.ActionPushUploadMetaStage: true, constants.ActionPushRegisterStage: true,
	}
)

func allowedOrOther(allowed map[string]bool, v string) string {
	if allowed[v] {
		return v
	}
	return "other"
}

// buildJobTelemetry derives the anonymous properties of a finished job.
func buildJobTelemetry(job *data_models.Job, succeeded bool) map[string]interface{} {
	props := map[string]interface{}{
		"job_type":            allowedOrOther(telemetryJobTypes, job.JobType),
		"job_operation":       allowedOrOther(telemetryJobOps, job.JobOperation),
		"success":             succeeded,
		"is_orchestrator_job": job.IsOrchestratorJob,
	}

	if created, err := time.Parse(time.RFC3339Nano, job.CreatedAt); err == nil {
		props["duration_ms"] = time.Since(created).Milliseconds()
	}

	completed, failed := 0, 0
	failedStep := ""
	for _, step := range job.Steps {
		switch step.State {
		case constants.JobStateCompleted:
			completed++
		case constants.JobStateFailed:
			failed++
			if failedStep == "" {
				failedStep = allowedOrOther(telemetryJobSteps, step.Name)
			}
		}
	}
	props["steps_total"] = len(job.Steps)
	props["steps_completed"] = completed
	props["steps_failed"] = failed

	if !succeeded {
		// Same closed error vocabulary as API errors; the text is classified
		// locally and discarded.
		_, kind := telemetry.ClassifyApiError(500, job.Error)
		props["error_kind"] = kind
		if failedStep != "" {
			props["failed_step"] = failedStep
		}
	}
	return props
}

// trackJobTelemetry reports a finished job. It never blocks or fails the job.
func (jms *JobManagerService) trackJobTelemetry(job *data_models.Job, succeeded bool) {
	if job == nil || !telemetry.Get().EnableTelemetry {
		return
	}
	props := buildJobTelemetry(job, succeeded)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				jms.apiCtx.LogWarnf("[Jobs] Telemetry panicked: %v", r)
			}
		}()
		telemetry.TrackEvent(telemetry.NewTelemetryItem(jms.apiCtx, telemetry.EventJob, props, nil))
	}()
}
