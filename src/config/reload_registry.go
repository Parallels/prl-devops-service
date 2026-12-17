package config

// Live-reload classification of every configuration key (task 05, built
// from the S2 inventory in .ai-agents/features/tls-keychain-and-live-reload/
// experiments.md). Tier decides what a reload does with a changed key:
//
//	TierHot           — safe now: readers re-resolve via GetKey per use, or a
//	                    subscriber re-applies the value during Commit.
//	TierSoftRestart   — visible in the swapped snapshot immediately, but the
//	                    subsystem caches it at startup; takes effect when the
//	                    soft restart (task 06) re-runs the modules.
//	TierProcessRestart— reported as needs_process_restart; the value is in the
//	                    snapshot but only a fresh process honours it, or
//	                    changing it would corrupt state (encrypted rows, node
//	                    identity).
//
// reload_registry_test.go fails if any key defined in ../constants is
// missing here — the table can never silently drift (plan OQ6).

import (
	"fmt"
	"strings"
	"sync"

	"github.com/Parallels/prl-devops-service/constants"
)

// ReloadTier classifies how a changed key becomes effective.
type ReloadTier int

const (
	TierHot ReloadTier = iota
	TierSoftRestart
	TierProcessRestart
)

func (t ReloadTier) String() string {
	switch t {
	case TierHot:
		return "hot"
	case TierSoftRestart:
		return "soft_restart"
	case TierProcessRestart:
		return "process_restart"
	default:
		return "unknown"
	}
}

// reloadEntry is the Prepare/Commit pair for one key.
//   - validate is the Prepare phase: rejects a bad candidate value before
//     anything is swapped (abort the whole reload, old config stays).
//   - apply is the Commit phase for keys whose consumers cache the value at
//     startup (the S2 subscriber list); nil means readers re-resolve.
//   - reason explains TierProcessRestart entries in the API response.
type reloadEntry struct {
	tier     ReloadTier
	validate func(value string) error
	apply    func(oldValue, newValue string) error
	reason   string
}

// reloadRegistry keys on the environment-variable NAME (the same string
// GetKey uses), never the constant name, so lookups are direct.
var reloadRegistry = map[string]reloadEntry{
	// ---- Tier 1: hot readers / subscribers ---------------------------------
	constants.LOG_LEVEL_ENV_VAR:                                       {tier: TierHot, validate: oneOf("debug", "info", "warn", "error"), apply: applyLogLevel},
	constants.TLS_DISABLE_VALIDATION_ENV_VAR:                          {tier: TierHot, validate: parseBoolValue},
	constants.TLS_CERT_RELOAD_INTERVAL_ENV_VAR:                        {tier: TierHot, validate: positiveIntValue},
	constants.CONFIG_RELOAD_INTERVAL_SECONDS_ENV_VAR:                  {tier: TierHot, validate: nonNegativeIntValue},
	constants.DRAIN_TIMEOUT_ENV_VAR:                                   {tier: TierHot, validate: positiveIntValue},
	constants.TLS_CERTIFICATE_FILE_ENV_VAR:                            {tier: TierHot, validate: notEmptyValue},
	constants.TLS_PRIVATE_KEY_FILE_ENV_VAR:                            {tier: TierHot, validate: notEmptyValue},
	constants.TLS_KEYCHAIN_ENV_VAR:                                    {tier: TierHot},
	constants.TLS_KEYCHAIN_IDENTITY_LABEL_ENV_VAR:                     {tier: TierHot},
	constants.TLS_KEYCHAIN_IDENTITY_SHA1_ENV_VAR:                      {tier: TierHot},
	constants.TLS_KEYCHAIN_ISSUER_CN_ENV_VAR:                          {tier: TierHot},
	constants.DISABLE_CATALOG_CACHING_ENV_VAR:                         {tier: TierHot, validate: parseBoolValue},
	constants.CATALOG_CACHE_FOLDER_ENV_VAR:                            {tier: TierHot},
	constants.CATALOG_CACHE_KEEP_FREE_DISK_SPACE_ENV_VAR:              {tier: TierHot, validate: notEmptyValue},
	constants.CATALOG_CACHE_MAX_SIZE_ENV_VAR:                          {tier: TierHot, validate: notEmptyValue},
	constants.CATALOG_CACHE_ALLOW_CACHE_ABOVE_FREE_DISK_SPACE_ENV_VAR: {tier: TierHot, validate: parseBoolValue},
	constants.CATALOG_ENABLE_PROVIDER_CREDENTIALS_OBFUSCATION_ENV_VAR: {tier: TierHot, validate: parseBoolValue},
	constants.ENABLE_PACKER_PLUGIN_ENV_VAR:                            {tier: TierHot, validate: parseBoolValue},
	constants.ENABLE_VAGRANT_PLUGIN_ENV_VAR:                           {tier: TierHot, validate: parseBoolValue},
	constants.SYSTEM_RESERVED_CPU_ENV_VAR:                             {tier: TierHot, validate: nonNegativeIntValue},
	constants.SYSTEM_RESERVED_MEMORY_ENV_VAR:                          {tier: TierHot, validate: nonNegativeIntValue},
	constants.SYSTEM_RESERVED_DISK_ENV_VAR:                            {tier: TierHot, validate: nonNegativeIntValue},
	constants.MAX_VMS_PER_HOST_ENV_VAR:                                {tier: TierHot, validate: nonNegativeIntValue},
	constants.MAX_VMS_PER_HOST_MODE_ENV_VAR:                           {tier: TierHot},
	constants.DISABLE_CATALOG_PROVIDER_STREAMING_ENV_VAR:              {tier: TierHot, validate: parseBoolValue},
	constants.ENABLE_CANARY_ENV_VAR:                                   {tier: TierHot, validate: parseBoolValue},
	constants.ENABLE_BETA_ENV_VAR:                                     {tier: TierHot, validate: parseBoolValue},
	constants.ENABLE_INSECURE_KEY_SSH_ENV_VAR:                         {tier: TierHot, validate: parseBoolValue},
	constants.BASE_URL_ENV_VAR:                                        {tier: TierHot},
	constants.SOURCE_ENV_VAR:                                          {tier: TierHot},
	constants.ORCHESTRATOR_PUBLIC_URL:                                 {tier: TierHot},
	constants.DISABLE_URL_VALIDATION_ENV_VAR:                          {tier: TierHot, validate: parseBoolValue},
	constants.URL_WHITELIST_ENV_VAR:                                   {tier: TierHot},
	constants.GhostJobTimeoutMinutesEnvVar:                            {tier: TierHot, validate: positiveIntValue},
	constants.PlacementReservationEnabledEnvVar:                       {tier: TierHot, validate: parseBoolValue},
	constants.PlacementReservationTTLEnvVar:                           {tier: TierHot, validate: positiveIntValue},
	constants.VMCPUAdmissionEnabledEnvVar:                             {tier: TierHot, validate: parseBoolValue},
	constants.VMCPUOvercommitRatioEnvVar:                              {tier: TierHot, validate: notEmptyValue},
	constants.CatalogLocalMaxUploadMBEnvVar:                           {tier: TierHot, validate: positiveIntValue},
	// no callers found in S2; classified so the completeness test stays honest
	constants.CATALOG_COMPRESS_VM_ENV_VAR:       {tier: TierHot, validate: parseBoolValue},
	constants.CATALOG_COMPRESS_VM_RATIO_ENV_VAR: {tier: TierHot, validate: notEmptyValue},

	// ---- Tier 1 with subscribers (S2 cached-startup offenders) --------------
	// S2 listed these under Tier 2 by cache analysis, but the offender table's
	// fix ("subscriber re-calls processEnvironmentVariables") makes them hot;
	// the subscriber wiring (startup/reload_subscribers.go) attaches apply().
	constants.JWT_SIGN_ALGORITHM_ENV_VAR:                     {tier: TierHot, validate: oneOf("HS256", "HS384", "HS512", "RS256", "RS384", "RS512")},
	constants.JWT_HMACS_SECRET_ENV_VAR:                       {tier: TierHot},
	constants.JWT_PRIVATE_KEY_ENV_VAR:                        {tier: TierHot},
	constants.JWT_DURATION_ENV_VAR:                           {tier: TierHot, validate: parseDurationValue},
	constants.SECURITY_PASSWORD_MIN_PASSWORD_LENGTH_ENV_VAR:  {tier: TierHot, validate: positiveIntValue},
	constants.SECURITY_PASSWORD_MAX_PASSWORD_LENGTH_ENV_VAR:  {tier: TierHot, validate: positiveIntValue},
	constants.SECURITY_PASSWORD_REQUIRE_LOWERCASE_ENV_VAR:    {tier: TierHot, validate: parseBoolValue},
	constants.SECURITY_PASSWORD_REQUIRE_UPPERCASE_ENV_VAR:    {tier: TierHot, validate: parseBoolValue},
	constants.SECURITY_PASSWORD_REQUIRE_NUMBER_ENV_VAR:       {tier: TierHot, validate: parseBoolValue},
	constants.SECURITY_PASSWORD_REQUIRE_SPECIAL_CHAR_ENV_VAR: {tier: TierHot, validate: parseBoolValue},
	constants.SECURITY_PASSWORD_SALT_PASSWORD_ENV_VAR: {
		tier:     TierHot,
		validate: parseBoolValue,
		reason:   "changing the salt invalidates existing password hashes",
	},
	constants.BRUTE_FORCE_MAX_LOGIN_ATTEMPTS_ENV_VAR: {tier: TierHot, validate: positiveIntValue},
	constants.BRUTE_FORCE_LOCKOUT_DURATION_ENV_VAR:   {tier: TierHot},
	constants.BRUTE_FORCE_INCREMENTAL_WAIT_ENV_VAR:   {tier: TierHot, validate: parseBoolValue},

	// ---- Tier 2: soft restart (46 per S2) -----------------------------------
	constants.API_PORT_ENV_VAR:                                 {tier: TierSoftRestart, validate: positiveIntValue},
	constants.API_PREFIX_ENV_VAR:                               {tier: TierSoftRestart},
	constants.TLS_ENABLED_ENV_VAR:                              {tier: TierSoftRestart, validate: parseBoolValue},
	constants.TLS_PORT_ENV_VAR:                                 {tier: TierSoftRestart, validate: positiveIntValue},
	constants.TLS_CERTIFICATE_ENV_VAR:                          {tier: TierSoftRestart},
	constants.TLS_PRIVATE_KEY_ENV_VAR:                          {tier: TierSoftRestart},
	constants.TLS_CERTIFICATE_SOURCE_ENV_VAR:                   {tier: TierSoftRestart, validate: oneOf("env", "file", "keychain")},
	constants.DISABLE_HTTP_WHEN_TLS_ENV_VAR:                    {tier: TierSoftRestart, validate: parseBoolValue},
	constants.ROOT_PASSWORD_ENV_VAR:                            {tier: TierSoftRestart},
	constants.MODE_ENV_VAR:                                     {tier: TierSoftRestart},
	constants.USE_ORCHESTRATOR_RESOURCES_ENV_VAR:               {tier: TierSoftRestart, validate: parseBoolValue},
	constants.ORCHESTRATOR_PULL_FREQUENCY_SECONDS_ENV_VAR:      {tier: TierSoftRestart, validate: positiveIntValue},
	constants.DATABASE_NUMBER_BACKUP_FILES_ENV_VAR:             {tier: TierSoftRestart, validate: nonNegativeIntValue},
	constants.DATABASE_BACKUP_INTERVAL_ENV_VAR:                 {tier: TierSoftRestart, validate: positiveIntValue},
	constants.DATABASE_SAVE_INTERVAL_ENV_VAR:                   {tier: TierSoftRestart, validate: positiveIntValue},
	constants.DB_AUTO_MIGRATE_ENV_VAR:                          {tier: TierSoftRestart, validate: parseBoolValue},
	constants.MIGRATE_DRY_RUN_ENV_VAR:                          {tier: TierSoftRestart, validate: parseBoolValue},
	constants.CORS_ALLOWED_HEADERS_ENV_VAR:                     {tier: TierSoftRestart},
	constants.CORS_ALLOWED_METHODS_ENV_VAR:                     {tier: TierSoftRestart},
	constants.CORS_ALLOWED_ORIGINS_ENV_VAR:                     {tier: TierSoftRestart},
	constants.ENABLE_CORS_ENV_VAR:                              {tier: TierSoftRestart, validate: parseBoolValue},
	constants.SYSTEM_AUTO_RECOVER_DATABASE_ENV_VAR:             {tier: TierSoftRestart, validate: parseBoolValue},
	constants.DISABLE_REVERSE_PROXY_ENV_VAR:                    {tier: TierSoftRestart, validate: parseBoolValue},
	constants.REVERSE_PROXY_PORT_ENV_VAR:                       {tier: TierSoftRestart},
	constants.REVERSE_PROXY_HOST_ENV_VAR:                       {tier: TierSoftRestart},
	constants.DISABLE_VM_CACHE_REFRESH_ENV_VAR:                 {tier: TierSoftRestart, validate: parseBoolValue},
	constants.VM_CACHE_REFRESH_INTERVAL_SECONDS_ENV_VAR:        {tier: TierSoftRestart, validate: positiveIntValue},
	constants.ORCHESTRATOR_VM_REFETCH_INTERVAL_SECONDS_ENV_VAR: {tier: TierSoftRestart, validate: positiveIntValue},
	constants.ENABLED_MODULES_ENV_VAR:                          {tier: TierSoftRestart},
	constants.AmplitudeApiKeyEnvVar:                            {tier: TierSoftRestart},
	constants.TelemetryInstallIdEnvVar:                         {tier: TierSoftRestart},
	constants.PlacementReconcileIntervalEnvVar:                 {tier: TierSoftRestart, validate: positiveIntValue},
	constants.CatalogLocalHTTPEnabledEnvVar:                    {tier: TierSoftRestart, validate: parseBoolValue},
	constants.CatalogLocalPathEnvVar:                           {tier: TierSoftRestart},

	// ---- Tier 3: process restart ------------------------------------------------
	constants.ENCRYPTION_SECURITY_KEY_ENV_VAR:  {tier: TierProcessRestart, reason: "rotating it orphans rows encrypted with the old key"},
	constants.ENCRYPTION_AUTO_KEY_ENV_VAR:      {tier: TierProcessRestart, reason: "read once when the database connection opens, to decide whether a local credentials key is generated"},
	constants.DATABASE_FOLDER_ENV_VAR:          {tier: TierProcessRestart, reason: "database paths are fixed at process start"},
	constants.DB_TYPE_ENV_VAR:                  {tier: TierProcessRestart, reason: "the database engine is chosen at startup"},
	constants.DB_PATH_ENV_VAR:                  {tier: TierProcessRestart, reason: "database paths are fixed at process start"},
	constants.DB_DSN_ENV_VAR:                   {tier: TierProcessRestart, reason: "the database connection is opened at startup"},
	constants.LOG_TO_FILE_ENV_VAR:              {tier: TierProcessRestart, reason: "the log file handle is opened once at startup"},
	constants.PRL_DEVOPS_LOG_TO_FILE_ENV_VAR:   {tier: TierProcessRestart, reason: "the log file handle is opened once at startup"},
	constants.LOG_FILE_PATH_ENV_VAR:            {tier: TierProcessRestart, reason: "the log file handle is opened once at startup"},
	constants.PRL_DEVOPS_LOG_FILE_PATH_ENV_VAR: {tier: TierProcessRestart, reason: "the log file handle is opened once at startup"},
	constants.OrchestratorNodeIDEnvVar:         {tier: TierProcessRestart, reason: "node identity is process-wide (would fork brain)"},
	constants.CURRENT_USER_ENV_VAR:             {tier: TierProcessRestart, reason: "process identity, resolved once"},
	constants.HMAC_SECRET_ENV_VAR:              {tier: TierProcessRestart, reason: "unused key; classified for completeness"},
	constants.TOKEN_DURATION_MINUTES_ENV_VAR:   {tier: TierProcessRestart, reason: "unused key; classified for completeness"},
	constants.VIRTUAL_MACHINES_FOLDER_ENV_VAR:  {tier: TierProcessRestart, reason: "unused key; classified for completeness"},
}

// lookupEntry resolves a registry entry case-insensitively: table keys are
// the canonical constant values while Environment keys arrive as written.
func lookupEntry(key string) (reloadEntry, bool) {
	reloadMu.RLock()
	defer reloadMu.RUnlock()

	if entry, found := reloadRegistry[key]; found {
		return entry, true
	}
	if entry, found := reloadRegistry[strings.ToUpper(key)]; found {
		return entry, true
	}
	if entry, found := reloadRegistry[strings.ToLower(key)]; found {
		return entry, true
	}

	return reloadEntry{}, false
}

// LookupReload reports a key's tier; unclassified (free-form) keys are hot
// no-ops — they arrive through Environment like everything else and readers
// re-resolve them.
func LookupReload(key string) (ReloadTier, bool) {
	entry, found := lookupEntry(key)
	if !found {
		return TierHot, false
	}

	return entry.tier, true
}

// ReloadEntry is the registry view of one key.
type ReloadEntry struct {
	Tier   ReloadTier
	Reason string
}

// LookupReloadEntry returns the full entry for a key (ok=false for
// unclassified free-form keys).
func LookupReloadEntry(key string) (ReloadEntry, bool) {
	entry, found := lookupEntry(key)
	if !found {
		return ReloadEntry{}, false
	}

	return ReloadEntry{Tier: entry.tier, Reason: entry.reason}, true
}

// AttachSubscriber lets wiring outside the config package (startup) attach
// a Commit-phase subscriber to an already-classified key (nil detaches).
// It refuses unclassified keys: a typo in wiring must fail loudly, not
// silently do nothing on reload.
func AttachSubscriber(envVar string, apply func(oldValue, newValue string) error) error {
	reloadMu.Lock()
	defer reloadMu.Unlock()

	canonical, entry, found := canonicalKeyLocked(envVar)
	if !found {
		return fmt.Errorf("config key %s is not classified in the reload registry", envVar)
	}

	entry.apply = apply
	reloadRegistry[canonical] = entry

	return nil
}

// reloadMu guards subscriber attachment (rare, at wiring time) against
// concurrent reload reads.
var reloadMu sync.RWMutex

// canonicalKeyLocked resolves a key to its table spelling. Caller holds
// reloadMu.
func canonicalKeyLocked(key string) (string, reloadEntry, bool) {
	if entry, found := reloadRegistry[key]; found {
		return key, entry, true
	}
	if upper := strings.ToUpper(key); upper != key {
		if entry, found := reloadRegistry[upper]; found {
			return upper, entry, true
		}
	}
	if lower := strings.ToLower(key); lower != key && lower != strings.ToUpper(key) {
		if entry, found := reloadRegistry[lower]; found {
			return lower, entry, true
		}
	}

	return "", reloadEntry{}, false
}

// entryFor resolves the entry for a changed key (case-insensitive).
func entryFor(key string) (reloadEntry, bool) {
	return lookupEntry(key)
}

// applyLogLevel re-applies the logger level after LOG_LEVEL changes (S2:
// LogLevel is re-callable, no restart needed).
func applyLogLevel(_, _ string) error {
	Get().LogLevel(false)
	return nil
}
