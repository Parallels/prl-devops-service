package models

import "time"

// TlsReloadRequest is the optional body of POST /v1/config/tools/reload.
// Scope "tls" (and the empty default in this phase) reloads the served
// certificate; "config"/"all" widen to the config tiers in the follow-up
// phase and are rejected until then.
type TlsReloadRequest struct {
	Scope  string `json:"scope,omitempty" example:"tls"`
	DryRun bool   `json:"dry_run,omitempty"`
}

// AppliedKey names one setting that a reload applied immediately.
type AppliedKey struct {
	Key  string `json:"key" example:"tls.certificate"`
	Tier string `json:"tier" example:"1"`
}

// NeedsProcessRestart names a setting that cannot be applied in-process.
type NeedsProcessRestart struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// ConfigReloadResponse is the response of POST /v1/config/tools/reload.
// Secrets are never echoed: applied names keys only.
type ConfigReloadResponse struct {
	Applied             []AppliedKey          `json:"applied"`
	SoftRestarted       []string              `json:"soft_restarted"`
	NeedsProcessRestart []NeedsProcessRestart `json:"needs_process_restart"`
	Tls                 *TlsCertificateStatus `json:"tls,omitempty"`
	Errors              []string              `json:"errors"`
}

// TlsCertificateStatus is the non-secret description of the served
// certificate exposed by GET /v1/config/tls. It never contains key
// material (org rule).
type TlsCertificateStatus struct {
	Source          string     `json:"source" example:"file"`
	Subject         string     `json:"subject" example:"host.example.com"`
	Issuer          string     `json:"issuer" example:"Example CA"`
	Serial          string     `json:"serial" example:"1234567890"`
	NotBefore       time.Time  `json:"not_before"`
	NotAfter        time.Time  `json:"not_after"`
	DaysLeft        int        `json:"days_left" example:"42"`
	LastReloadAt    *time.Time `json:"last_reload_at,omitempty"`
	LastReloadError string     `json:"last_reload_error,omitempty"`
}
