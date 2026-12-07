package models

// DrainRequest is the optional body of POST /v1/config/tools/drain: pin the
// grace window for this drain instead of the configured DRAIN_TIMEOUT.
type DrainRequest struct {
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// DrainResponse is the body of POST /v1/config/tools/drain and /undrain
// (task 07). running_jobs is the count of jobs still in flight on this node
// at the moment of the call; omitted on undrain where it carries no meaning.
type DrainResponse struct {
	State       string `json:"state"`
	RunningJobs int    `json:"running_jobs,omitempty"`
}
