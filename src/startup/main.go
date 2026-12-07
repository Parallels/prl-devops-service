package startup

import (
	"encoding/base64"
	"os"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data/models"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/drain"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/install"
	"github.com/Parallels/prl-devops-service/jobs"
	"github.com/Parallels/prl-devops-service/jobs/tracker"
	"github.com/Parallels/prl-devops-service/logs"
	"github.com/Parallels/prl-devops-service/orchestrator"
	"github.com/Parallels/prl-devops-service/reverse_proxy"
	bruteforceguard "github.com/Parallels/prl-devops-service/security/brute_force_guard"
	"github.com/Parallels/prl-devops-service/security/jwt"
	"github.com/Parallels/prl-devops-service/security/password"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	diskspace "github.com/Parallels/prl-devops-service/serviceprovider/diskSpace"
	eventemitter "github.com/Parallels/prl-devops-service/serviceprovider/eventEmitter"
	"github.com/Parallels/prl-devops-service/serviceprovider/health"
	providerlogs "github.com/Parallels/prl-devops-service/serviceprovider/logs"
	"github.com/Parallels/prl-devops-service/serviceprovider/stats"
	"github.com/Parallels/prl-devops-service/serviceprovider/system"
	"github.com/Parallels/prl-devops-service/settings"
	"github.com/Parallels/prl-devops-service/startup/migrations"
	"github.com/Parallels/prl-devops-service/telemetry"
	cryptorand "github.com/cjlapao/common-go-cryptorand"
)

const (
	ORCHESTRATOR_KEY_NAME = "orchestrator_key"
)

func Init(ctx basecontext.ApiContext) {
	cfg := config.New(ctx)
	cfg.Load()

	logs.SetupFileLogger(constants.DEFAULT_LOG_FILE_NAME, ctx)

	_ = tracker.NewProgressService(ctx)

	password.New(ctx)
	jwt.New(ctx)
	bruteforceguard.New(ctx)

	// Task 05: hot-reload subscribers for the startup-cached security
	// options; the file poller itself starts with the HTTP listener.
	wireConfigReloadSubscribers(ctx)
}

func Start(ctx basecontext.ApiContext) {
	cfg := config.Get()
	schemaMigrations := make([]migrations.Migration, 0)
	schemaMigrations = append(schemaMigrations, migrations.Version0_6_0{})
	schemaMigrations = append(schemaMigrations, migrations.AddApiKeyOwnClaims{})

	system := system.SystemService{}
	if system.GetOperatingSystem() != "macos" {
		serviceprovider.InitCatalogServices(ctx)
	} else {
		serviceprovider.InitServices(ctx)
	}

	// initializing telemetry with default context
	_ = telemetry.New(ctx)

	// Keep HOST_MODE in sync with actual Parallels Desktop availability.
	// We check both directions so that a freshly deployed agent that just had
	// PD installed (and may not have included "host" in ENABLED_MODULES, or
	// where PD was not ready at the previous boot) gets the module enabled
	// automatically. A single availability snapshot is not trusted when it
	// says "unavailable" while the PD binaries are on disk — at boot the VM
	// service or the license activation may still be in flight, so the probe
	// is re-run a bounded number of times before the module decision. A
	// runtime watcher also recovers PD that becomes available long after
	// startup by enabling the module and exiting cleanly so the KeepAlive
	// service unit restarts the process with host-mode routes registered.
	if system.GetOperatingSystem() == "macos" || system.GetOperatingSystem() == "darwin" {
		provider := serviceprovider.Get()
		persistModules := func() { install.PersistEnabledModules(ctx) }
		syncHostModuleWithParallelsDesktop(ctx, cfg, provider, pdBootRecheckAttempts, pdBootRecheckDelay, persistModules)
		go watchHostModuleRecovery(ctx, cfg, provider, pdAvailabilityWatchInterval, persistModules, func() {
			ctx.LogWarnf("Restarting service so host-mode routes are registered")
			os.Exit(0)
		})
	}

	ctx.LogInfof("Enabled Modules: %v", cfg.GetEnabledModules())

	telemetry.TrackEvent(telemetry.NewTelemetryItem(ctx, telemetry.EventStartApi, nil, nil))

	// Initialize EventEmitter service (for API, Orchestrator, and Host modes)
	if cfg.IsApi() || cfg.IsOrchestrator() || cfg.IsHost() {
		emitter := eventemitter.NewEventEmitter(ctx)
		if diag := emitter.Initialize(); diag.HasErrors() {
			ctx.LogErrorf("Failed to initialize EventEmitter: %v", diag.GetErrors())
		} else {
			// Register handlers
			health.NewHealthService(emitter)
			eventemitter.NewSystemHandler(emitter)

			// Start Stats Service
			statsService := stats.NewStatsService(emitter)
			go statsService.Run(ctx, 5*time.Second)

			// Start Log Service
			logService := providerlogs.NewLogService(emitter)
			go logService.Run(ctx)
		}
	}

	// Initialize DiskSpace Service (for Host and Orchestrator modes)
	if cfg.IsHost() || cfg.IsOrchestrator() {
		ds := diskspace.New(ctx)
		provider := serviceprovider.Get()
		if provider.ParallelsDesktopService != nil {
			ds.SetParallelsHomePathProvider(provider.ParallelsDesktopService.GetUserHome)
		}
		ds.Start()
	}

	// Legacy data migration (PBI #424): legacy JSON store → GORM schema,
	// once, idempotent, marker-gated. SQL mode only (post-#421 flip: the
	// escape hatch has no SQL handle to migrate into). Gate: DB_AUTO_MIGRATE
	// (#420). Exit policy mirrors #418 task 05 (src/main.go precedent): the
	// API command cannot serve half-migrated data — everything else warns
	// and continues (rollback already happened inside the migrator).
	// Placed BEFORE seeding (matrix round 3): the migration must land the
	// frozen legacy rows first so SeedId/SeedDefault* reconcile on top of
	// them instead of colliding (duplicate config singleton; T9 username
	// clash), and so RecoverOngoingJobs below sees migrated jobs. AD-4's
	// schema-loop ordering is untouched (that loop is legacy-mode-only).
	if svc := serviceprovider.Get(); svc != nil && svc.Legacy() == nil {
		if am, amErr := config.Get().DatabaseAutoMigrate(); amErr != nil {
			ctx.LogWarnf("Legacy data migration skipped — DB_AUTO_MIGRATE invalid: %v", amErr)
		} else if !am {
			ctx.LogInfof("Legacy data migration skipped — DB_AUTO_MIGRATE is disabled")
		} else {
			if err := runLegacyDataMigration(ctx); err != nil {
				ctx.LogErrorf("Legacy data migration failed (all changes rolled back): %v", err)
				if config.Get().GetRunningCommand() == constants.API_COMMAND {
					os.Exit(1) // sole os.Exit in this path; grep-audited like #418's
				}
			}
		}
	}

	// Seeding defaults
	ctx.LogInfof("Seeding defaults")
	if err := SeedDefaults(); err != nil {
		panic(err)
	}

	// Central settings service (DB-backed overrides beating env/flag/file,
	// applied live through the config override resolver). Non-fatal by
	// design: legacy JSON mode has no SQL handle — log and stay inert.
	if _, err := settings.InitService(ctx); err != nil {
		ctx.LogWarnf("Settings service unavailable, feature inert: %v", err)
	} else if cfg.IsOrchestrator() {
		settings.StartSyncEngine(ctx)
	}

	// Replica identity, before anything can stamp a row with it or recover one by
	// it: helpers caches the identity on first use, and the housekeeping below
	// matches running jobs on it. Orchestrator only — a host has no replicas and
	// nothing attributes work to it by node.
	if cfg.IsOrchestrator() {
		installNodeIdentity(ctx, func() (string, error) { return system.GetUniqueId(ctx) })
	}

	// Startup data housekeeping (engine-neutral: GetDatabaseService routes
	// to whichever backend S3 selected).
	if dbService, err := serviceprovider.GetDatabaseService(ctx); err == nil {
		// #421 D-8/OQ-421-4 (SQL mode only): the legacy engine ran
		// RecoverOngoingJobs and the ghost-job ticker INSIDE Connect
		// (data/main.go:117/:615); the SQL engine has no such side effects,
		// so startup owns both — Recover always-on per the plan decision
		// (flagged for PO in the PR), watcher via a LOCAL interface
		// assertion (R-1 keeps DatabaseService closed).
		if serviceprovider.Get().Legacy() == nil {
			// Task 07: a stop made while drained was planned (upgrade), not a
			// crash — the marker decides the reason the recovered jobs carry.
			drainInterrupted := drain.ConsumeMarker(cfg.DatabaseFolder())

			// Node-scoped where the backend can scope it: replicas share this
			// database, and failing every running job at boot would kill the
			// other replica's in-flight work — including the VM creates whose
			// capacity reservations it holds. Same local-assertion shape as the
			// watcher below (R-1 keeps DatabaseService closed).
			if rn, ok := dbService.(interface {
				RecoverOngoingJobsForNode(basecontext.ApiContext, []string)
			}); ok {
				if wr, okReason := dbService.(interface {
					RecoverOngoingJobsForNodeWithReason(basecontext.ApiContext, []string, string)
				}); okReason && drainInterrupted {
					wr.RecoverOngoingJobsForNodeWithReason(ctx, helpers.NodeIDAliases(), "Interrupted by drain")
				} else {
					rn.RecoverOngoingJobsForNode(ctx, helpers.NodeIDAliases())
				}
			} else {
				dbService.RecoverOngoingJobs(ctx)
			}
			if sw, ok := dbService.(interface{ StartStaleJobWatcher(basecontext.ApiContext) }); ok {
				sw.StartStaleJobWatcher(ctx)
			}
			// Drain endpoints/counter/watcher-pause (task 07).
			wireDrain(ctx, dbService)

			// A rename of this replica through the settings service takes effect
			// now instead of at next boot, and its rows follow it. Only meaningful
			// where a node identity exists at all.
			if cfg.IsOrchestrator() {
				renamer, _ := dbService.(jobOwnerRenamer)
				registerIdentityRenameHook(ctx, renamer)
			}
		}
		if err := dbService.DeleteExpiredEnrollmentTokens(ctx); err != nil {
			ctx.LogWarnf("Could not purge expired enrollment tokens: %v", err)
		}
	}

	// Legacy schema migrators are file-store-only (AD-4). SQL mode: the
	// schema belongs to AutoMigrate + #424; SchemaVersion stays consistent
	// through the schema_metadata row (task 08).
	if serviceprovider.Get().Legacy() != nil {
		ctx.LogInfof("Applying migrations")
		for _, migration := range schemaMigrations {
			if err := migration.Apply(); err != nil {
				ctx.LogErrorf("Error applying migration: %v", err)
			}
		}
	} else {
		ctx.LogInfof("SQL mode: legacy schema migrations skipped (AutoMigrate/#424 own the schema)")
	}

	// lets import any reverse proxy configuration hosts we have into the db and remove them from the config
	// this is to allow any misconfiguration to be corrected and to import old configurations
	// rpConfig := cfg.GetReverseProxyConfig()
	// if rpConfig != nil {
	// 	for _, host := range rpConfig.Hosts {
	// 		if host != nil {
	// 			if dbService, err := serviceprovider.GetDatabaseService(ctx); err == nil {
	// 				if _, err := dbService.GetReverseProxyHost(ctx, host.Host); err != nil {
	// 					if errors.GetSystemErrorCode(err) == 404 {
	// 						dbHost := models.ReverseProxyHost{
	// 							ID:   helpers.GenerateId(),
	// 							Host: host.Host,
	// 						}

	// 						_, _ = dbService.CreateReverseProxyHost(ctx, host)
	// 					}
	// 				}
	// 			}
	// 		}
	// 	}
	// }

	if cfg.IsOrchestrator() {
		ctx := basecontext.NewRootBaseContext()
		ctx.LogInfof("Starting Orchestrator Background Service")
		ctx.LogInfof("[Orchestrator] Public URL: %s", cfg.OrchestratorPublicUrl())
		ctx.LogInfof("[Orchestrator] API Port: %s, TLS: %v", cfg.ApiPort(), cfg.TlsEnabled())
		ctx.LogInfof("[Orchestrator] Catalog Enabled: %v", cfg.IsCatalog())

		canUseOwnResources := false
		if system.GetOperatingSystem() == "linux" {
			canUseOwnResources = false
		} else if system.GetOperatingSystem() == "windows" {
			canUseOwnResources = false
		} else if system.GetOperatingSystem() == "macos" || system.GetOperatingSystem() == "darwin" {
			canUseOwnResources = true
		}

		// Checking if we need to add the current host to the orchestrator hosts
		if cfg.UseOrchestratorResources() && canUseOwnResources {
			if dbService, err := serviceprovider.GetDatabaseService(ctx); err == nil {
				createdKey := false
				// Find the local host by description or IsLocal flag — URL matching via
				// GetOrchestratorHost is unreliable here because the stored host includes
				// PathPrefix in GetHost() while cfg.Localhost() does not.
				var localhost *models.OrchestratorHost
				if allHosts, hErr := dbService.GetOrchestratorHosts(ctx, ""); hErr == nil {
					for i := range allHosts {
						if allHosts[i].IsLocal || allHosts[i].Description == constants.LOCAL_ORCHESTRATOR_DESCRIPTION {
							localhost = &allHosts[i]
							break
						}
					}
				}
				apiKey, err := dbService.GetApiKey(ctx, ORCHESTRATOR_KEY_NAME)
				if err != nil {
					if errors.GetSystemErrorCode(err) != 404 {
						ctx.LogErrorf("Error getting orchestrator key: %v", err)
						panic(err)
					}
				}
				secret, err := cryptorand.GetAlphaNumericRandomString(32)
				if err != nil {
					ctx.LogErrorf("Error generating secret: %v", err)
					panic(err)
				}

				if apiKey == nil {
					_, err := dbService.CreateApiKey(ctx, models.ApiKey{
						Key:    ORCHESTRATOR_KEY_NAME,
						Name:   ORCHESTRATOR_KEY_NAME,
						Secret: secret,
					})
					if err != nil {
						if errors.GetSystemErrorCode(err) != 404 {
							ctx.LogErrorf("Error creating orchestrator key: %v", err)
							panic(err)
						}
					}
					createdKey = true
				}

				if localhost == nil {
					ctx.LogInfof("Creating local orchestrator host")
					_, _ = dbService.CreateOrchestratorHost(ctx, models.OrchestratorHost{
						ID:          helpers.GenerateId(),
						Enabled:     true,
						IsLocal:     true,
						Host:        "localhost",
						Description: constants.LOCAL_ORCHESTRATOR_DESCRIPTION,
						Tags:        []string{"localhost", "local"},
						PathPrefix:  cfg.ApiPrefix(),
						Schema:      "http",
						Port:        cfg.ApiPort(),
						Authentication: &models.OrchestratorHostAuthentication{
							ApiKey: base64.StdEncoding.EncodeToString([]byte(ORCHESTRATOR_KEY_NAME + ":" + secret)),
						},
					})
				} else {
					// Ensure existing local host has the correct flags, regardless of how it was created
					localhost.Enabled = true
					localhost.IsLocal = true
					if createdKey {
						secret, err := cryptorand.GetAlphaNumericRandomString(32)
						if err != nil {
							ctx.LogErrorf("Error generating secret: %v", err)
							panic(err)
						}

						localhost.Authentication = &models.OrchestratorHostAuthentication{
							ApiKey: base64.StdEncoding.EncodeToString([]byte(ORCHESTRATOR_KEY_NAME + ":" + secret)),
						}
					}
					_, _ = dbService.UpdateOrchestratorHost(
						ctx,
						localhost,
					)
				}
			}
		} else {
			// checking if we need to remove the current host from the orchestrator hosts
			if dbService, err := serviceprovider.GetDatabaseService(ctx); err == nil {
				if allHosts, hErr := dbService.GetOrchestratorHosts(ctx, ""); hErr == nil {
					for _, h := range allHosts {
						if h.IsLocal || h.Description == constants.LOCAL_ORCHESTRATOR_DESCRIPTION {
							ctx.LogInfof("Removing local orchestrator host")
							_ = dbService.DeleteOrchestratorHost(ctx, h.ID)
							break
						}
					}
				}
				apiKey, _ := dbService.GetApiKey(ctx, ORCHESTRATOR_KEY_NAME)
				if apiKey != nil {
					ctx.LogInfof("Removing local orchestrator key")
					_ = dbService.DeleteApiKey(ctx, apiKey.ID)
				}
			}
		}
		orchestratorBackgroundService := orchestrator.NewOrchestratorService(ctx)
		go orchestratorBackgroundService.Start(true)
	}
	if cfg.IsReverseProxyEnabled() {
		ctx.LogInfof("Starting Reverse Proxy Service")
		reverseProxyService := reverse_proxy.New(ctx)
		go func() {
			if err := reverseProxyService.Start(); err != nil {
				ctx.LogErrorf("Error starting reverse proxy service: %v", err)
			}
		}()
	}

	ctx.LogInfof("Starting Job Manager Service")
	jobManagerService := jobs.New(ctx)

	// Wire up the NotificationService → JobManager callbacks.
	// We use the combined OnUpdateJobProgressAndSteps callback so that progress
	// and the step snapshot are written to the DB in a single operation, which
	// prevents the race condition where a separate UpdateJobProgress read could
	// see stale (empty) steps that were written by a concurrent UpdateJobSteps.
	if ns := tracker.GetProgressService(); ns != nil {
		ns.OnUpdateJobProgressAndSteps = func(jobId string, percent int, state string, steps []data_models.JobStep) {
			jobManagerService.UpdateJobProgressAndSteps(jobId, percent, constants.JobState(state), steps)
		}
		// Keep the legacy callbacks as fallbacks (called only when OnUpdateJobProgressAndSteps is nil)
		ns.OnUpdateJobSteps = func(jobId string, steps []data_models.JobStep) {
			jobManagerService.UpdateJobSteps(jobId, steps)
		}
		ns.OnUpdateJobProgress = func(jobId string, percent int, status string) {
			jobManagerService.UpdateJobProgress(jobId, percent, constants.JobState(status))
		}
		ns.OnUpdateJobMessage = func(jobId string, message string) {
			jobManagerService.UpdateJobMessage(jobId, message)
		}
		ns.OnUpdateJobResultRecord = func(jobId string, recordId string, recordName string, recordType string, recordLinkId string) {
			jobManagerService.UpdateJobResultRecord(jobId, recordId, recordName, recordType, recordLinkId)
		}
		ns.OnInitJob = func(jobId string) {
			jobManagerService.InitJob(jobId)
		}
	}

	go func() {
		if err := jobManagerService.Start(); err != nil {
			ctx.LogErrorf("Error starting job manager service: %v", err)
		}
	}()

	// loading snapshots from parallels desktop if the host module is enabled
	// and parallels desktop is available, we will be doing this in a go routine
	// so that the api can start faster and the snapshots will be loaded in
	// the background we will get rid of the function to save memory
	go func() {
		if cfg.IsHost() {
			provider := serviceprovider.Get()
			if provider.ParallelsDesktopService != nil {
				ctx.LogInfof("Loading snapshots from Parallels Desktop")
				provider.ParallelsDesktopService.InitSnapshotTreeInDB(ctx)
			}
		}
	}()
}

func Restart() {
	listener.Restart()
}
