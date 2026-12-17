package telemetry

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/database"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/Parallels/prl-devops-service/serviceprovider/system"
	"gorm.io/gorm"
)

// Where the identity behind user_id came from. It is sent as install_id_source
// so unreliable identities can be filtered out of unique-user counts.
const (
	// InstallSourceConfigured is TELEMETRY_INSTALL_ID. Stable across redeploys
	// and shared by every replica, so it is the one to set in Kubernetes.
	InstallSourceConfigured = "configured"
	// InstallSourceMachine is the platform machine id. Stable on a Mac or a
	// VM; never used inside Kubernetes, where it is the node's id.
	InstallSourceMachine = "machine"
	// InstallSourceDatabase is a random id stored in the service database the
	// first time it is needed. Every replica using that database shares it.
	InstallSourceDatabase = "database"
	// InstallSourceEphemeral means no id was available, so a random one is
	// used for this process only. It overcounts users and should be filtered.
	InstallSourceEphemeral = "ephemeral"
)

const instanceHashDomain = "pd-instance"

var (
	ephemeralOnce sync.Once
	ephemeralId   string

	instanceOnce sync.Once
	instanceId   string

	invalidInstallIdWarned atomic.Bool
	storeWarned            atomic.Bool

	storedIdMu sync.Mutex
	storedId   string
)

// loadStoredInstallId reads the id from the database or creates it. It is a
// variable so tests can replace it.
var loadStoredInstallId = func(ctx basecontext.ApiContext) (string, error) {
	db, err := serviceprovider.GetSQLDatabase(ctx)
	if err != nil {
		return "", err
	}
	return loadOrCreateInstallId(db)
}

// databaseInstallId returns the stored install id. Only a successful read is
// remembered, so an event sent before the database is open does not fix the
// process on a throwaway id for good.
func databaseInstallId(ctx basecontext.ApiContext) (string, bool) {
	storedIdMu.Lock()
	defer storedIdMu.Unlock()

	if storedId != "" {
		return storedId, true
	}

	id, err := loadStoredInstallId(ctx)
	if err != nil {
		// Legacy JSON mode and non-API commands have no SQL database; that is
		// expected and quiet. A database that is there but cannot be read, for
		// example a missing table with DB_AUTO_MIGRATE off, is worth saying once.
		if !errors.Is(err, database.ErrDatabaseUnreachable) && storeWarned.CompareAndSwap(false, true) {
			ctx.LogWarnf("[Telemetry] Could not read the stored install id, using a temporary one: %v", err)
		}
		return "", false
	}

	storedId = id
	return id, true
}

const telemetryIdentityRowID = 1

// loadOrCreateInstallId returns the stored install id, creating it if there is
// none. The insert does nothing when the row exists, and the primary key makes
// replicas that start together agree on a single row; everyone then reads it back.
func loadOrCreateInstallId(db *gorm.DB) (string, error) {
	if err := db.Exec(
		"INSERT INTO telemetry_identity (id, install_id, created_at) VALUES (?, ?, ?) ON CONFLICT (id) DO NOTHING",
		telemetryIdentityRowID, newRandomUUID(), time.Now().UTC().Format(time.RFC3339),
	).Error; err != nil {
		return "", err
	}

	var id string
	if err := db.Raw("SELECT install_id FROM telemetry_identity WHERE id = ?", telemetryIdentityRowID).Scan(&id).Error; err != nil {
		return "", err
	}

	id = strings.ToLower(strings.TrimSpace(id))
	if !clientIdPattern.MatchString(id) {
		return "", errors.New("the stored install id is not a valid UUID")
	}
	return id, nil
}

func resetInstallIdentityCache() {
	storedIdMu.Lock()
	storedId = ""
	storedIdMu.Unlock()
}

// resolveInstallIdentity returns the raw id that user_id and the device id are
// hashed from, and where it came from. Order:
//
//  1. TELEMETRY_INSTALL_ID, an optional override.
//  2. The machine id, except in Kubernetes where it is the node's id (a pod that
//     moves gets a new one and pods on a node share one). Existing installs keep
//     the id they have.
//  3. A random id stored in the database, shared by every replica.
//  4. A random id for this process, when none of the above is available.
//
// A missing machine id used to be replaced by a fixed string, which put every
// such deployment under one user.
func resolveInstallIdentity(ctx basecontext.ApiContext) (string, string) {
	if id, ok := configuredInstallId(ctx); ok {
		return id, InstallSourceConfigured
	}

	if !inKubernetes() {
		if hid, err := system.Get().GetUniqueId(ctx); err == nil {
			if hid = strings.TrimSpace(strings.ReplaceAll(hid, "\"", "")); hid != "" {
				return hid, InstallSourceMachine
			}
		}
	}

	if id, ok := databaseInstallId(ctx); ok {
		return id, InstallSourceDatabase
	}

	return randomIdForProcess(), InstallSourceEphemeral
}

// inKubernetes reports whether the process runs in a pod. Kubernetes sets
// KUBERNETES_SERVICE_HOST in every pod, so nothing has to be configured.
// It is a variable so tests can change it.
var inKubernetes = func() bool {
	return os.Getenv("KUBERNETES_SERVICE_HOST") != ""
}

// configuredInstallId reads TELEMETRY_INSTALL_ID. It has to be a random UUID:
// the hash is not salted, so a guessable value such as a cluster name could be
// reversed by trying candidates.
func configuredInstallId(ctx basecontext.ApiContext) (string, bool) {
	value := ""
	if cfg := config.Get(); cfg != nil {
		value = cfg.GetKey(constants.TelemetryInstallIdEnvVar)
	}
	if value == "" {
		value = os.Getenv(constants.TelemetryInstallIdEnvVar)
	}

	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "", false
	}
	if !clientIdPattern.MatchString(value) {
		if invalidInstallIdWarned.CompareAndSwap(false, true) {
			ctx.LogWarnf("%s is ignored: it must be a random UUID", constants.TelemetryInstallIdEnvVar)
		}
		return "", false
	}

	return value, true
}

// InstanceId identifies this process. It is random, so it says nothing about
// the host, and it is the same for every event the process sends. Counting
// the distinct instance ids of one user_id over a window gives the number of
// running replicas; a restart is a new instance.
func InstanceId() string {
	instanceOnce.Do(func() {
		instanceId = sha256Hex(instanceHashDomain + ":" + newRandomUUID())
	})
	return instanceId
}

func randomIdForProcess() string {
	ephemeralOnce.Do(func() {
		ephemeralId = newRandomUUID()
	})
	return ephemeralId
}

func newRandomUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand does not fail on the platforms we run on. Without it
		// the id still has to be unique, and it never leaves as anything but a hash.
		return fmt.Sprintf("fallback-%d", os.Getpid())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
