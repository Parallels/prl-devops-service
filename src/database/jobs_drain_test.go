package database

import (
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/stretchr/testify/require"
)

// The planned-stop flavour of recovery (task 07): the same sweep, a
// different story in the job history.

func TestSQLJobs_RecoverByNodeWithReason(t *testing.T) {
	g := newSQLDB(t)
	root := tplRootCtx()

	for _, j := range []models.Job{
		{ID: "dr-a1", OwnerNode: "node-a", State: constants.JobStateRunning},
		{ID: "dr-b1", OwnerNode: "node-b", State: constants.JobStateRunning},
	} {
		if _, err := g.CreateJob(root, j); err != nil {
			t.Fatal(err)
		}
	}

	g.RecoverOngoingJobsForNodeWithReason(root, []string{"node-a"}, "Interrupted by drain")

	jobs, err := g.GetJobs(root)
	require.NoError(t, err)

	byId := map[string]models.Job{}
	for _, j := range jobs {
		byId[j.ID] = j
	}

	require.Equal(t, constants.JobStateFailed, byId["dr-a1"].State)
	require.Contains(t, byId["dr-a1"].Error, "Interrupted by drain")
	require.Equal(t, constants.JobStateRunning, byId["dr-b1"].State, "other node untouched")

	// Empty reason falls back to the crash wording, not a blank error.
	if _, err := g.CreateJob(root, models.Job{ID: "dr-a2", OwnerNode: "node-a", State: constants.JobStatePending}); err != nil {
		t.Fatal(err)
	}
	g.RecoverOngoingJobsForNodeWithReason(root, []string{"node-a"}, "")

	jobs, err = g.GetJobs(root)
	require.NoError(t, err)
	for _, j := range jobs {
		if j.ID == "dr-a2" {
			require.Equal(t, constants.JobStateFailed, j.State)
			require.Contains(t, j.Error, "crashed or was restarted")
		}
	}
}
