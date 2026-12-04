// Package credentialkey resolves the private key that encrypts credentials stored in the database
// (catalog manager credentials, orchestrator host authentication, reverse proxy TLS private keys).
//
// The key is ENCRYPTION_PRIVATE_KEY. The one exception is a host-only node, the prlctl service run on its own
// to expose a Mac's VMs: it has a single local SQLite database and an installer that never sets a key, so it
// generates one the first time it needs it and keeps it beside its data (0600, never overwritten). That keeps
// credentials out of the database file, its backups and any copy of it; it does not protect against someone
// who can read the machine, because the key lives there too.
//
// Nothing else may do this. An orchestrator can run as several replicas, on PostgreSQL, in pods whose
// filesystem does not survive a restart; a key generated per node would silently make every stored credential
// unreadable. Those deployments must set ENCRYPTION_PRIVATE_KEY, and ENCRYPTION_AUTO_KEY=false turns the
// exception off everywhere.
package credentialkey

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/security"
)

// FileName is the generated key's file name inside the node's data folder.
const FileName = "credentials.key"

// Source says where the key in use came from.
type Source string

const (
	SourceNone     Source = "none"
	SourceExplicit Source = "ENCRYPTION_PRIVATE_KEY"
	SourceLocal    Source = "local-file"
)

var (
	mu       sync.Mutex
	cacheKey string // path the cached key was loaded from
	cached   string
)

// Key returns the decoded private key to encrypt and decrypt stored credentials with, or "" when there is none
// (callers then store credentials unencrypted, as earlier versions did).
func Key() string {
	k, _, _ := Resolve()
	return k
}

// Resolve returns the key, where it came from and, for a local key, the file it lives in. If the local key
// cannot be read or created the key is empty and callers store credentials unencrypted, as with no key at all.
func Resolve() (key string, source Source, path string) {
	cfg := config.Get()
	if cfg == nil {
		return "", SourceNone, ""
	}
	if k := cfg.EncryptionPrivateKey(); k != "" {
		return k, SourceExplicit, ""
	}
	if !localKeyAllowed(cfg) {
		return "", SourceNone, ""
	}

	path = filepath.Join(dataFolder(cfg), FileName)
	mu.Lock()
	defer mu.Unlock()
	if cacheKey == path && cached != "" {
		return cached, SourceLocal, path
	}
	k, err := loadOrCreate(path)
	if err != nil {
		return "", SourceNone, path
	}
	cacheKey, cached = path, k
	return k, SourceLocal, path
}

// LocalKeyAllowed reports whether this node may generate its own key.
func LocalKeyAllowed() bool { return localKeyAllowed(config.Get()) }

func localKeyAllowed(cfg *config.Config) bool {
	if cfg == nil || !cfg.EncryptionAutoKey() {
		return false
	}
	// Not cfg.IsCatalogManager(): on macOS a host always has that module switched on (see GetEnabledModules),
	// so a plain host does store catalog manager credentials, and is exactly who needs this.
	if !cfg.IsHost() || cfg.IsOrchestrator() || cfg.IsCatalog() {
		return false
	}
	t := strings.ToLower(strings.TrimSpace(cfg.DatabaseType()))
	return t == "" || t == "sqlite"
}

// dataFolder mirrors database.DefaultDataFolder, which this package cannot import (database imports it).
// A test in the external test package keeps the two equal.
func dataFolder(cfg *config.Config) string {
	if folder := cfg.DatabaseFolder(); folder != "" {
		return folder
	}
	if os.Getuid() == 0 {
		return constants.ServiceDefaultDirectory
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".parallels-devops")
	}
	return constants.ServiceDefaultDirectory
}

// loadOrCreate reads the key file, creating it first if it does not exist. Creation is race-safe and never
// replaces an existing file: the key is written to a private temp file and hard-linked into place, which fails
// if another process got there first, in which case that one wins and is read.
func loadOrCreate(path string) (string, error) {
	if b, err := os.ReadFile(filepath.Clean(path)); err == nil {
		if k := strings.TrimSpace(string(b)); k != "" {
			return string(b), nil
		}
		return "", fmt.Errorf("credential key file %s is empty", path)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	pem, err := security.GenPrivateRsaKeyPEM(2048)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".credentials.key.*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.WriteString(pem); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Link(tmpName, path); err != nil {
		if b, readErr := os.ReadFile(filepath.Clean(path)); readErr == nil && strings.TrimSpace(string(b)) != "" {
			return string(b), nil // another process created it first
		}
		return "", err
	}
	return pem, nil
}

// reset clears the cache; for tests.
func reset() {
	mu.Lock()
	defer mu.Unlock()
	cacheKey, cached = "", ""
}
