package tlsprovider

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/common"
)

// Reloader re-checks the certificate source on a timer and swaps the holder
// atomically when a new, valid certificate appears. Change detection for the
// file source is a stat + SHA-256 poll of the cert/key pair (decision D7:
// no fsnotify), which is rename-over safe — exactly how certbot and
// Kubernetes renew certificates.
//
// Failure policy (goal G5): a bad candidate — corrupt, expired, key
// mismatch, or the Let's Encrypt window where cert and key are written as
// two separate writes — never replaces the working certificate. The first
// failing poll is tolerated silently (transient), the same failure
// repeating is logged once per distinct message.
type Reloader struct {
	provider        CertificateProvider
	holder          *Holder
	interval        time.Duration
	certificateFile ConfigValueFunc
	privateKeyFile  ConfigValueFunc

	mu             sync.Mutex
	lastPairHash   string
	lastReloadAt   time.Time
	lastReloadErr  string
	failureMessage string
	failureStreak  int
	loggedFailure  string
	warnedExpiry   map[string]bool

	cancel  context.CancelFunc
	done    chan struct{}
	started bool
}

// NewReloader wires a reloader to a provider/holder pair. certificateFile
// and privateKeyFile (file source only) resolve the paths used for the
// change-detection hash.
func NewReloader(provider CertificateProvider, holder *Holder, interval time.Duration, certificateFile, privateKeyFile ConfigValueFunc) *Reloader {
	return &Reloader{
		provider:        provider,
		holder:          holder,
		interval:        interval,
		certificateFile: certificateFile,
		privateKeyFile:  privateKeyFile,
		warnedExpiry:    make(map[string]bool),
	}
}

// Start launches the poll loop. interval <= 0 disables the timer (manual
// Reload via SIGHUP/endpoint still works).
func (r *Reloader) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.started || r.interval <= 0 {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.done = make(chan struct{})
	r.started = true

	go func() {
		defer close(r.done)
		for {
			// Re-read the interval every cycle: TLS_CERT_RELOAD_INTERVAL is
			// Tier 1 — a subscriber calls SetInterval on live reload (task 05).
			wait := r.currentInterval()
			if wait <= 0 {
				wait = time.Minute
			}

			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				if _, err := r.Reload(basecontext.NewBaseContext()); err != nil {
					// noteFailure already logged with the right level.
					_ = err
				}
			}
			timer.Stop()
		}
	}()
}

func (r *Reloader) currentInterval() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.interval
}

// SetInterval changes the poll cadence of a running reloader (live config
// reload of TLS_CERT_RELOAD_INTERVAL); effective from the next cycle.
func (r *Reloader) SetInterval(interval time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.interval = interval
}

// Stop terminates the poll loop and waits for the goroutine to exit
// (goroutine-leak free on shutdown).
func (r *Reloader) Stop() {
	r.mu.Lock()
	running := r.started
	cancel := r.cancel
	done := r.done
	r.started = false
	r.mu.Unlock()

	if !running {
		return
	}
	cancel()
	<-done
}

// Reload runs one reload cycle and reports whether the served certificate
// changed. The previous certificate keeps serving on any failure.
func (r *Reloader) Reload(ctx basecontext.ApiContext) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.lastReloadAt = time.Now()

	// Change detection: only the file source has on-disk state to poll.
	// env re-reads config values and keychain re-lists identities on every
	// Load (renewal over time, plan Q7), so they always attempt a load.
	// The hash is committed on success only: a broken pair (the certbot
	// window) keeps being retried until it validates.
	changed := true
	pendingHash := ""
	if r.provider.Name() == SourceFile && r.certificateFile != nil && r.privateKeyFile != nil {
		hash, err := r.pairHash()
		switch {
		case err != nil:
			// Files unreadable right now: fall through to Load so the
			// failure is classified (and tolerated) like any other.
			changed = true
		case hash == r.lastPairHash:
			changed = false
		default:
			pendingHash = hash
		}
	}
	if !changed {
		return false, nil
	}

	candidate, info, err := r.provider.Load(ctx)
	if err == nil {
		err = Validate(candidate, r.holder.Current(), time.Now(), false)
	}
	if err != nil {
		r.noteFailure(err)
		r.lastReloadErr = err.Error()
		return false, err
	}

	if pendingHash != "" {
		r.lastPairHash = pendingHash
	}
	r.noteSuccess()
	r.lastReloadErr = ""

	swapped := false
	if !sameCertificate(r.holder.Current(), candidate) {
		r.holder.Swap(candidate, info)
		swapped = true
		common.Logger.Info("TLS certificate reloaded from source '%s' (subject=%s, serial=%s, notAfter=%s)",
			info.Source, info.Subject, info.Serial, info.NotAfter.Format(time.RFC3339))
	}

	r.warnExpiry(info)

	return swapped, nil
}

// Check loads and validates the candidate without swapping or touching the
// status — the dry_run of POST /config/tools/reload.
func (r *Reloader) Check(ctx basecontext.ApiContext) (CertInfo, error) {
	candidate, info, err := r.provider.Load(ctx)
	if err != nil {
		return CertInfo{}, err
	}
	if err := Validate(candidate, r.holder.Current(), time.Now(), false); err != nil {
		return CertInfo{}, err
	}
	return info, nil
}

// Status is the non-secret snapshot served by GET /v1/config/tls.
type Status struct {
	Source          string     `json:"source"`
	Subject         string     `json:"subject"`
	Issuer          string     `json:"issuer"`
	Serial          string     `json:"serial"`
	NotBefore       time.Time  `json:"not_before"`
	NotAfter        time.Time  `json:"not_after"`
	DaysLeft        int        `json:"days_left"`
	LastReloadAt    *time.Time `json:"last_reload_at,omitempty"`
	LastReloadError string     `json:"last_reload_error,omitempty"`
}

// Status returns the current certificate state plus reload diagnostics.
func (r *Reloader) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()

	status := Status{LastReloadError: r.lastReloadErr}
	if !r.lastReloadAt.IsZero() {
		copy := r.lastReloadAt
		status.LastReloadAt = &copy
	}
	if info := r.holder.Info(); info != nil {
		status.Source = info.Source
		status.Subject = info.Subject
		status.Issuer = info.Issuer
		status.Serial = info.Serial
		status.NotBefore = info.NotBefore
		status.NotAfter = info.NotAfter
		days := int(time.Until(info.NotAfter).Hours() / 24)
		if days < 0 {
			days = 0
		}
		status.DaysLeft = days
	}
	return status
}

// FailureStreak exposes the consecutive-failure counter for tests.
func (r *Reloader) FailureStreak() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failureStreak
}

// pairHash is the SHA-256 over both files: the pair changes if either file
// changes, and a half-written pair hashes (and fails validation) differently
// from a consistent one.
func (r *Reloader) pairHash() (string, error) {
	certPath := r.certificateFile()
	keyPath := r.privateKeyFile()
	if certPath == "" || keyPath == "" {
		return "", fmt.Errorf("file source paths not configured")
	}

	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return "", err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return "", err
	}

	sum := sha256.New()
	sum.Write(certPEM)
	sum.Write([]byte{0})
	sum.Write(keyPEM)
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// noteFailure implements the transient rule: the first failing poll (or a
// new message) is a warning; only the same failure repeating is logged at
// error level, and once per distinct message.
func (r *Reloader) noteFailure(err error) {
	message := err.Error()
	if message != r.failureMessage {
		r.failureMessage = message
		r.failureStreak = 1
		common.Logger.Warn("TLS reload kept the previous certificate (transient?): %s", message)
		return
	}

	r.failureStreak++
	if r.failureStreak >= 2 && r.loggedFailure != message {
		r.loggedFailure = message
		common.Logger.Error("TLS reload kept the previous certificate (repeated): %s", message)
	}
}

func (r *Reloader) noteSuccess() {
	r.failureStreak = 0
	r.failureMessage = ""
	r.loggedFailure = ""
}

// warnExpiry logs at 30, 14, 7 and 1 days before NotAfter, once per
// threshold per process (per certificate serial).
var expiryWarnThresholds = []int{30, 14, 7, 1}

func (r *Reloader) warnExpiry(info CertInfo) {
	days := int(time.Until(info.NotAfter).Hours() / 24)
	for _, threshold := range expiryWarnThresholds {
		if days > threshold {
			continue
		}
		key := fmt.Sprintf("%s|%d", info.Serial, threshold)
		if r.warnedExpiry[key] {
			continue
		}
		r.warnedExpiry[key] = true
		if days < 0 {
			common.Logger.Warn("TLS certificate (subject=%s, serial=%s) EXPIRED on %s", info.Subject, info.Serial, info.NotAfter)
			continue
		}
		common.Logger.Warn("TLS certificate (subject=%s, serial=%s) expires in %d day(s) on %s",
			info.Subject, info.Serial, days, info.NotAfter)
	}
}

func sameCertificate(current, candidate *tls.Certificate) bool {
	if current == nil || candidate == nil {
		return false
	}

	currentLeaf, err1 := leafCertificate(current)
	candidateLeaf, err2 := leafCertificate(candidate)
	if err1 != nil || err2 != nil {
		return false
	}

	return currentLeaf.SerialNumber.Cmp(candidateLeaf.SerialNumber) == 0 &&
		currentLeaf.NotAfter.Equal(candidateLeaf.NotAfter) &&
		bytesEqualDER(currentLeaf.Raw, candidateLeaf.Raw)
}

func bytesEqualDER(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
