package config

// FileReloader: live config reload from prldevops_config.yaml (task 05).
//
// Change detection is stat+SHA-256 of the file on a poll (no fsnotify —
// decision D7): rename-over deploys (certbot-style, Ansible, Kubernetes
// ConfigMap mounts) are seen because the file is read by name every tick.
//
// Apply discipline (the whole point of task 05):
//   - Prepare: parse the candidate, classify every changed key, run its
//     validator. Any error aborts the WHOLE reload: the previous snapshot
//     stays published, nothing is applied.
//   - Commit: one atomic pointer swap publishes the new snapshot, then the
//     per-key subscribers re-apply the hot-cached values. Subscriber
//     failures are reported per key but never half-swap the snapshot.
//   - The report never carries values — only keys and tiers — so secrets in
//     the diff cannot leak into logs or the API response (org rule).

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"

	"gopkg.in/yaml.v3"
)

// AppliedKey is one key the reload acted on.
type AppliedKey struct {
	Key  string
	Tier ReloadTier
}

// NeedsRestartKey is a changed key that only a process restart honours.
type NeedsRestartKey struct {
	Key    string
	Reason string
}

// ReloadReport is the outcome of one reload (or dry run).
type ReloadReport struct {
	Applied             []AppliedKey
	SoftRestarted       []string
	NeedsProcessRestart []NeedsRestartKey
	Errors              []string
	Changed             bool
}

// FileReloader polls the config file and applies validated changes.
type FileReloader struct {
	cfg      *Config
	interval func() time.Duration

	mu              sync.Mutex
	lastHash        []byte
	lastReloadAt    time.Time
	lastReloadError string
	cancel          chan struct{}
	done            chan struct{}
	started         bool
}

// NewFileReloader wires a reloader over a Config instance.
func NewFileReloader(cfg *Config) *FileReloader {
	return &FileReloader{
		cfg:      cfg,
		interval: func() time.Duration { return cfg.ConfigReloadInterval() },
	}
}

// ConfigReloadInterval reads CONFIG_RELOAD_INTERVAL_SECONDS (default 5).
func (c *Config) ConfigReloadInterval() time.Duration {
	seconds := c.GetIntKey(constants.CONFIG_RELOAD_INTERVAL_SECONDS_ENV_VAR)
	if c.GetKey(constants.CONFIG_RELOAD_INTERVAL_SECONDS_ENV_VAR) == "" {
		seconds = constants.DEFAULT_CONFIG_RELOAD_INTERVAL_SECONDS
	}
	if seconds <= 0 {
		return 0
	}

	return time.Duration(seconds) * time.Second
}

var (
	globalReloader     *FileReloader
	globalReloaderOnce sync.Mutex
)

// StartFileReloader starts the process-wide poller (idempotent). A
// non-positive CONFIG_RELOAD_INTERVAL_SECONDS disables the timer; explicit
// Reload calls (SIGHUP, the admin endpoint) still work.
func StartFileReloader() *FileReloader {
	globalReloaderOnce.Lock()
	defer globalReloaderOnce.Unlock()

	if globalReloader == nil {
		globalReloader = NewFileReloader(Get())
	}
	globalReloader.Start()

	return globalReloader
}

// GetFileReloader returns the process-wide reloader, creating it unstarted.
func GetFileReloader() *FileReloader {
	globalReloaderOnce.Lock()
	defer globalReloaderOnce.Unlock()

	if globalReloader == nil {
		globalReloader = NewFileReloader(Get())
	}

	return globalReloader
}

// StopFileReloader stops the poller (tests, shutdown).
func StopFileReloader() {
	globalReloaderOnce.Lock()
	reloader := globalReloader
	globalReloaderOnce.Unlock()

	if reloader != nil {
		reloader.Stop()
	}
}

func (r *FileReloader) Start() {
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return
	}
	r.started = true
	r.cancel = make(chan struct{})
	r.done = make(chan struct{})
	cancel := r.cancel
	done := r.done
	r.mu.Unlock()

	go r.loop(cancel, done)
}

func (r *FileReloader) Stop() {
	r.mu.Lock()
	if !r.started {
		r.mu.Unlock()
		return
	}
	r.started = false
	cancel := r.cancel
	done := r.done
	r.mu.Unlock()

	close(cancel)
	<-done
}

func (r *FileReloader) loop(cancel, done chan struct{}) {
	defer close(done)

	for {
		wait := r.interval()
		if wait <= 0 {
			wait = time.Minute
		}

		timer := time.NewTimer(wait)
		select {
		case <-cancel:
			timer.Stop()
			return
		case <-timer.C:
			if _, err := r.Reload(basecontext.NewBaseContext(), false); err != nil {
				r.ctxLog().LogWarnf("config reload skipped: %s", err.Error())
			}
		}
		timer.Stop()
	}
}

func (r *FileReloader) ctxLog() basecontext.ApiContext {
	return r.cfg.ctx
}

// currentHash reads the file and returns its content SHA-256 (nil, nil when
// there is no readable file yet: a not-yet-existing config file is not a
// reload error at poll time).
func (r *FileReloader) currentHash() ([]byte, error) {
	filename := r.cfg.GetFilename()
	if filename == "" {
		return nil, nil
	}

	content, err := os.ReadFile(filename)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	sum := sha256.Sum256(content)

	return sum[:], nil
}

// Reload re-reads the config file and applies validated changes. When dry
// run, everything up to (not including) the swap runs and is reported.
func (r *FileReloader) Reload(ctx basecontext.ApiContext, dryRun bool) (*ReloadReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	filename := r.cfg.GetFilename()
	if filename == "" {
		return nil, fmt.Errorf("no configuration file was loaded; nothing to reload")
	}

	content, err := os.ReadFile(filename)
	if err != nil {
		r.lastReloadError = err.Error()
		return nil, fmt.Errorf("reading configuration file: %w", err)
	}

	sum := sha256.Sum256(content)
	if !dryRun && r.lastHash != nil && string(r.lastHash) == string(sum[:]) {
		return &ReloadReport{}, nil
	}

	candidate, err := parseConfigContent(content, r.fileFormatOf(filename))
	if err != nil {
		recordErr := fmt.Errorf("parsing configuration file: %w", err)
		r.lastReloadError = recordErr.Error()
		return nil, recordErr
	}

	report, prepareErr := r.prepare(candidate)
	if prepareErr != nil {
		r.lastReloadError = prepareErr.Error()
		return report, prepareErr
	}
	if len(report.Errors) > 0 {
		// Values were vetted and rejected: the old snapshot stays.
		joined := strings.Join(report.Errors, "; ")
		r.lastReloadError = joined
		return report, fmt.Errorf("config validation failed: %s", joined)
	}

	if dryRun {
		return report, nil
	}

	oldEnvironment := copyMap(r.cfg.current().Environment)
	r.commit(ctx, oldEnvironment, candidate, report)
	r.lastHash = sum[:]
	r.lastReloadAt = time.Now()
	r.lastReloadError = ""

	if report.Changed {
		keys := make([]string, 0, len(report.Applied))
		for _, applied := range report.Applied {
			keys = append(keys, applied.Key)
		}
		r.ctxLog().LogInfof("configuration reloaded from %s (keys: %s)", filename, strings.Join(keys, ", "))
	}

	return report, nil
}

// prepare is the veto phase: classify + validate every changed key, no side
// effects. Values are never included in messages for secret-looking keys.
func (r *FileReloader) prepare(candidate *ConfigFile) (*ReloadReport, error) {
	report := &ReloadReport{}
	current := r.cfg.current()

	for _, key := range changedKeys(current.Environment, candidate.Environment) {
		value := lookupFold(candidate.Environment, key)
		entry, classified := entryFor(key)
		if classified && entry.validate != nil {
			if err := entry.validate(value); err != nil {
				report.Errors = append(report.Errors, redactForKey(key, err.Error()))
			}
		}

		tier := entry.tier
		report.Applied = append(report.Applied, AppliedKey{Key: key, Tier: tier})
		switch tier {
		case TierSoftRestart:
			report.SoftRestarted = append(report.SoftRestarted, key)
		case TierProcessRestart:
			reason := entry.reason
			if reason == "" {
				reason = "value is consumed at process start"
			}
			report.NeedsProcessRestart = append(report.NeedsProcessRestart, NeedsRestartKey{Key: key, Reason: reason})
		}
		report.Changed = true
	}

	if reverseProxyChanged(current.ReverseProxy, candidate.ReverseProxy) {
		report.Applied = append(report.Applied, AppliedKey{Key: "reverse_proxy", Tier: TierSoftRestart})
		report.SoftRestarted = append(report.SoftRestarted, "reverse_proxy")
		report.Changed = true
	}

	sort.Slice(report.Applied, func(i, j int) bool { return report.Applied[i].Key < report.Applied[j].Key })

	return report, nil
}

// commit publishes the snapshot and runs hot subscribers (the two-step
// Prepare/Commit from the task card).
func (r *FileReloader) commit(ctx basecontext.ApiContext, oldEnvironment map[string]string, candidate *ConfigFile, report *ReloadReport) {
	r.cfg.publish(candidate)

	for _, applied := range report.Applied {
		if applied.Tier != TierHot {
			continue
		}
		entry, classified := entryFor(applied.Key)
		if !classified || entry.apply == nil {
			continue
		}

		oldValue := lookupFold(oldEnvironment, applied.Key)
		newValue := lookupFold(candidate.Environment, applied.Key)
		if err := entry.apply(oldValue, newValue); err != nil {
			report.Errors = append(report.Errors,
				fmt.Sprintf("subscriber for %s failed: %s", applied.Key, redactForKey(applied.Key, err.Error())))
		}
	}
}

func copyMap(env map[string]string) map[string]string {
	out := make(map[string]string, len(env))
	for key, value := range env {
		out[key] = value
	}

	return out
}

// publish is the atomic swap behind Get().
func (c *Config) publish(candidate *ConfigFile) {
	if candidate.Environment == nil {
		candidate.Environment = make(map[string]string)
	}

	c.loadMu.Lock()
	c.config.Store(candidate)
	c.isLoaded = true
	c.loadMu.Unlock()
}

// Status reports the last reload outcome for the admin surface.
type ReloadStatus struct {
	LastReloadAt    time.Time
	LastReloadError string
}

func (r *FileReloader) Status() ReloadStatus {
	r.mu.Lock()
	defer r.mu.Unlock()

	return ReloadStatus{LastReloadAt: r.lastReloadAt, LastReloadError: r.lastReloadError}
}

func (r *FileReloader) fileFormatOf(filename string) string {
	if strings.HasSuffix(strings.ToLower(filename), ".json") {
		return "json"
	}
	if strings.HasSuffix(strings.ToLower(filename), ".yml") {
		return "yaml"
	}
	if strings.HasSuffix(strings.ToLower(filename), ".yaml") {
		return "yaml"
	}

	return ""
}

// parseConfigContent parses a candidate file; invalid content is an error
// and the caller keeps the old config.
func parseConfigContent(content []byte, format string) (*ConfigFile, error) {
	var file ConfigFile

	var err error
	if format == "json" {
		err = json.Unmarshal(content, &file)
	} else {
		err = yaml.Unmarshal(content, &file)
	}
	if err != nil {
		return nil, err
	}

	return &file, nil
}

// changedKeys lists keys whose effective (case-insensitive) values differ.
func changedKeys(oldEnv, newEnv map[string]string) []string {
	normalizedOld := foldMap(oldEnv)
	normalizedNew := foldMap(newEnv)

	seen := map[string]bool{}
	changed := []string{}

	for key, value := range normalizedNew {
		seen[key] = true
		if oldValue, ok := normalizedOld[key]; !ok || oldValue != value {
			changed = append(changed, canonicalKey(key, oldEnv, newEnv))
		}
	}
	for key := range normalizedOld {
		if !seen[key] {
			changed = append(changed, canonicalKey(key, oldEnv, newEnv))
		}
	}
	sort.Strings(changed)

	return changed
}

func canonicalKey(lower string, oldEnv, newEnv map[string]string) string {
	for key := range newEnv {
		if strings.ToLower(key) == lower {
			return key
		}
	}
	for key := range oldEnv {
		if strings.ToLower(key) == lower {
			return key
		}
	}

	return lower
}

func foldMap(env map[string]string) map[string]string {
	folded := make(map[string]string, len(env))
	for key, value := range env {
		folded[strings.ToLower(key)] = value
	}

	return folded
}

func lookupFold(env map[string]string, key string) string {
	if value, ok := env[key]; ok {
		return value
	}
	for mapKey, value := range env {
		if strings.EqualFold(mapKey, key) {
			return value
		}
	}

	return ""
}

func reverseProxyChanged(oldRP, newRP *ReverseProxyConfig) bool {
	if oldRP == nil && newRP == nil {
		return false
	}
	if oldRP == nil || newRP == nil {
		return true
	}

	oldBytes, oldErr := yaml.Marshal(oldRP)
	newBytes, newErr := yaml.Marshal(newRP)
	if oldErr != nil || newErr != nil {
		return true
	}

	return string(oldBytes) != string(newBytes)
}

// secretKeyMarkers: any key whose name hints at material gets its value
// scrubbed from messages (belt to the report's key-only design).
var secretKeyMarkers = []string{"SECRET", "PASSWORD", "PRIVATE_KEY", "DSN", "TOKEN", "CERTIFICATE"}

func redactForKey(key, message string) string {
	upperKey := strings.ToUpper(key)
	for _, marker := range secretKeyMarkers {
		if strings.Contains(upperKey, marker) {
			return fmt.Sprintf("%s: value rejected (details redacted: key may hold a secret)", key)
		}
	}

	return fmt.Sprintf("%s: %s", key, message)
}
