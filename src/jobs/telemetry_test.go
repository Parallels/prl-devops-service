package jobs

import (
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/constants"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/stretchr/testify/assert"
)

func TestBuildJobTelemetry_Failure(t *testing.T) {
	job := &data_models.Job{
		ID:           "secret-job-id",
		Owner:        "secret-owner",
		JobType:      "catalog",
		JobOperation: "pull",
		Error:        "dial tcp 10.0.0.5: connection refused for vm my-secret-vm",
		CreatedAt:    time.Now().Add(-3 * time.Second).UTC().Format(time.RFC3339Nano),
		Steps: []data_models.JobStep{
			{Name: constants.ActionDownloadingPackFile, State: constants.JobStateFailed},
			{Name: constants.ActionValidatingRequest, State: constants.JobStateCompleted},
		},
	}
	props := buildJobTelemetry(job, false)

	assert.Equal(t, "catalog", props["job_type"])
	assert.Equal(t, "pull", props["job_operation"])
	assert.Equal(t, false, props["success"])
	assert.Equal(t, "host_unreachable", props["error_kind"])
	assert.Equal(t, constants.ActionDownloadingPackFile, props["failed_step"])
	assert.Equal(t, 2, props["steps_total"])
	assert.Equal(t, 1, props["steps_completed"])
	assert.Equal(t, 1, props["steps_failed"])
	assert.GreaterOrEqual(t, props["duration_ms"].(int64), int64(3000))

	for _, v := range props {
		if str, ok := v.(string); ok {
			assert.NotContains(t, str, "secret")
			assert.NotContains(t, str, "10.0.0.5")
		}
	}
}

func TestBuildJobTelemetry_UnknownLabelsBecomeOther(t *testing.T) {
	job := &data_models.Job{
		JobType:      "my-customer-name",
		JobOperation: "do-thing-for-acme",
		Steps:        []data_models.JobStep{{Name: "Uploading acme.pvm", State: constants.JobStateFailed}},
	}
	props := buildJobTelemetry(job, false)
	assert.Equal(t, "other", props["job_type"])
	assert.Equal(t, "other", props["job_operation"])
	assert.Equal(t, "other", props["failed_step"])
	assert.NotContains(t, props, "duration_ms", "no parsable created_at")
}

func TestBuildJobTelemetry_SuccessHasNoErrorFields(t *testing.T) {
	props := buildJobTelemetry(&data_models.Job{JobType: "machines", JobOperation: "create"}, true)
	assert.Equal(t, true, props["success"])
	assert.NotContains(t, props, "error_kind")
	assert.NotContains(t, props, "failed_step")
}
