package jobs

import (
	"testing"

	"github.com/Parallels/prl-devops-service/drain"
	"github.com/stretchr/testify/require"
)

// The admission gate (task 07): while the node drains, both creation funnels
// refuse with the sentinel the controllers map to 503 + Retry-After — before
// any database touch, so the refusal does not depend on connectivity.

func TestCreateNewJob_RefusedWhileDraining(t *testing.T) {
	drain.Begin("test")
	defer drain.End()

	jms := &JobManagerService{} // db intentionally nil: the gate must fire first

	_, err := jms.CreateNewJob("owner", "machines", "create", "action")
	require.ErrorIs(t, err, ErrDraining)
}

func TestCreateOrchestratorJob_RefusedWhileDraining(t *testing.T) {
	drain.Begin("test")
	defer drain.End()

	jms := &JobManagerService{}

	_, err := jms.CreateOrchestratorJob("owner", "orchestrator", "create", "action", "ext-1")
	require.ErrorIs(t, err, ErrDraining)
}
