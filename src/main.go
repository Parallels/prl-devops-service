package main

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/cmd"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	datainterfaces "github.com/Parallels/prl-devops-service/data/interfaces"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	eventemitter "github.com/Parallels/prl-devops-service/serviceprovider/eventEmitter"
	"github.com/Parallels/prl-devops-service/telemetry"
)

//	@title			Parallels Desktop DevOps Service
//	@version		1.2.0
//	@description	Parallels Desktop DevOps Service
//	@termsOfService	http://swagger.io/terms/

//	@contact.name	Parallels Desktop DevOps Support
//	@contact.url	https://forum.parallels.com/
//	@contact.email	carlos.lapao@parallels.com

//	@license.name				Apache 2.0
//	@license.url				http://www.apache.org/licenses/LICENSE-2.0.html
//	@BasePath					/api
//	@securityDefinitions.apikey	ApiKeyAuth
//	@description				Type the api key in the input below.
//	@in							header
//	@name						X-Api-Key

// @securityDefinitions.apikey	BearerAuth
// @description				Type "Bearer" followed by a space and JWT token.
// @in							header
// @name						Authorization
func main() {
	cfg := config.Get()
	loaded := cfg.Load()
	if !loaded {
		fmt.Println("Failed to load configuration")
	}

	// catching all of the exceptions
	defer func() {
		// Saving the database before exiting
		if err := recover(); err != nil {
			sp := serviceprovider.Get()
			if sp != nil {
				db := sp.JsonDatabase
				if db != nil {
					ctx := basecontext.NewRootBaseContext()
					_ = db.SaveNow(ctx)
					_ = db.SaveAs(ctx, fmt.Sprintf("data.json.%s.panic", strings.ReplaceAll(time.Now().Format("20060102150405"), "-", "_")))
				}
			}
			fmt.Fprintf(os.Stderr, "Exception: %v\n", err)
			os.Exit(1)
		}
	}()
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)

	ctx := basecontext.NewRootBaseContext()

	go func() {
		<-c
		cfg := config.Get()
		if cfg.IsBetaEnabled() {
			ctx.LogInfof("[Core] Beta Feature Enabled")
		}
		if cfg.IsCanaryEnabled() {
			ctx.LogInfof("[Core] Canary Feature Enabled")
		}
		if cfg.GetRunningCommand() == constants.API_COMMAND || cfg.GetRunningCommand() == "" {
			sp := serviceprovider.Get()
			if sp != nil {
				db := sp.JsonDatabase
				if db != nil {
					// #421 task 18: cleanup works on the ACTIVE surface — the
					// legacy handle is nil in SQL mode (SaveNow no-ops there,
					// Disconnect closes the pool).
					cleanup(ctx, db)
					retries := 0
					maxRetries := 10
					for {
						retries++
						if !db.IsConnected() || retries > maxRetries {
							break
						}
						ctx.LogInfof("[Core] Waiting for database to disconnect...")
						time.Sleep(5 * time.Second)
					}
				}
			}
		}
		os.Exit(0)
	}()

	go func() {
		for {
			select {
			case <-c:
				ctx.LogInfof("[Core] Exiting")
				return
			default:
				// Call home every 30 minutes
				time.Sleep(30 * time.Minute)
				ctx.LogInfof("[Core] Sending heartbeat")
				telemetry.SendHeartbeat()
			}
		}
	}()

	cmd.Process()
}

func cleanup(ctx basecontext.ApiContext, db datainterfaces.DatabaseService) {
	telemetry.StopApiStatsReporter(ctx)
	if emitter := eventemitter.Get(); emitter != nil && emitter.IsRunning() {
		ctx.LogInfof("[Core] Shutting down EventEmitter service")
		emitter.Shutdown()
	}

	if db != nil {
		ctx.LogInfof("[Core] Saving database")
		if err := db.SaveNow(ctx); err != nil {
			ctx.LogErrorf("[Core] Error saving database: %v", err)
		} else {
			ctx.LogInfof("[Core] Database saved")
		}
		_ = db.Disconnect(ctx)
	}
}
