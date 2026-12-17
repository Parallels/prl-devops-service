package constants

const AmplitudeApiKeyEnvVar = "AMPLITUDE_API_KEY"

// TelemetryInstallIdEnvVar pins the anonymous telemetry identity of a deployment.
// It must be a random UUID and is hashed before it is sent. Set it where the machine
// id is not stable, such as pods that can move between nodes, so every replica and
// every redeploy reports as the same user.
const TelemetryInstallIdEnvVar = "TELEMETRY_INSTALL_ID"

var AmplitudeApiKey = ""
