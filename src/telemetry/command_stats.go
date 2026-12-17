package telemetry

import (
	"path/filepath"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/helpers"
)

// Command statistics: duration and failures of the external tools the service
// drives (prlctl and friends), aggregated like API calls.
//
// Privacy: observations carry the whole command line, which includes VM names,
// ids, paths and, through "sudo -u", user names. Only the tool name and the
// subcommand are read, and only when they appear in the fixed lists below;
// everything else (arguments, output, error text) is dropped locally.

const maxCommandStatKeys = 500

// Command outcomes.
const (
	CommandOutcomeOk      = "ok"
	CommandOutcomeError   = "error"
	CommandOutcomeTimeout = "timeout"
)

// ErrorKindNotInstalled is reported when the tool binary cannot be found.
const ErrorKindNotInstalled = "not_installed"

var commandSubcommands = map[string]map[string]bool{
	"prlctl": setOf("list", "start", "stop", "pause", "resume", "suspend", "restart", "reset",
		"delete", "clone", "register", "unregister", "set", "snapshot", "snapshot-list",
		"snapshot-delete", "snapshot-switch", "exec", "capture", "status", "create", "info",
		"enter", "send-key-event", "problem-report", "encrypt", "decrypt", "installtools",
		"mount", "umount", "backup", "restore", "convert", "move", "reset-uptime", "console",
		"change-passwd", "capture-screen", "stats"),
	"prlsrvctl": setOf("info", "set", "install-license", "deferred-license", "user", "net", "usb",
		"shutdown", "start", "web-portal", "privilege", "problem-report", "statistics", "license"),
	"prl_disk_tool": setOf("compact", "merge", "resize", "convert", "info", "check", "split"),
	"packer":        setOf("build", "init", "validate", "plugins", "version", "fmt", "inspect"),
	"git":           setOf("clone", "pull", "fetch", "checkout", "status", "rev-parse", "ls-remote", "init", "log"),
}

func setOf(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, i := range items {
		m[i] = true
	}
	return m
}

type commandStatKey struct {
	Tool       string
	Subcommand string
	Outcome    string
	Kind       string
	ExitCode   int
}

var commandStats = newStatsAggregator(maxCommandStatKeys, func(k commandStatKey) commandStatKey {
	return commandStatKey{Tool: k.Tool, Subcommand: overflowRoute, Outcome: k.Outcome, Kind: k.Kind}
})

// parseTool extracts the tool and subcommand from a command line, looking
// through "sudo [-u user]" wrappers. ok is false for tools not in the list.
func parseTool(cmd helpers.Command) (tool, sub string, ok bool) {
	name := filepath.Base(cmd.Command)
	args := cmd.Args

	if name == "sudo" {
		i := 0
		for i < len(args) {
			if args[i] == "-u" { // skip the user name
				i += 2
				continue
			}
			if strings.HasPrefix(args[i], "-") {
				i++
				continue
			}
			break
		}
		if i >= len(args) {
			return "", "", false
		}
		name = filepath.Base(args[i])
		args = args[i+1:]
	}

	subs, known := commandSubcommands[name]
	if !known {
		return "", "", false
	}

	sub = "other"
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if subs[a] {
			sub = a
		}
		break
	}
	return name, sub, true
}

func commandErrorKind(obs helpers.CommandObservation) string {
	msg := strings.ToLower(obs.Err.Error())
	if strings.Contains(msg, "executable file not found") || strings.Contains(msg, "no such file or directory") && obs.ExitCode == -1 {
		return ErrorKindNotInstalled
	}
	_, kind := ClassifyApiError(500, msg)
	return kind
}

// ObserveCommand is the helpers.CommandObserver that feeds command stats.
func ObserveCommand(obs helpers.CommandObservation) {
	tool, sub, ok := parseTool(obs.Command)
	if !ok {
		return
	}

	key := commandStatKey{Tool: tool, Subcommand: sub, Outcome: CommandOutcomeOk, Kind: ErrorKindNone}
	switch {
	case obs.TimedOut:
		key.Outcome, key.Kind, key.ExitCode = CommandOutcomeTimeout, ErrorKindTimeout, obs.ExitCode
	case obs.Err != nil:
		key.Outcome, key.Kind, key.ExitCode = CommandOutcomeError, commandErrorKind(obs), obs.ExitCode
	}
	commandStats.record(key, obs.Duration)
}

// FlushCommandStats sends the command aggregate collected since the last flush.
func FlushCommandStats(ctx basecontext.ApiContext) {
	svc := Get()
	if !svc.EnableTelemetry {
		return
	}

	for _, snap := range commandStats.drain() {
		properties := map[string]interface{}{
			"tool":           snap.key.Tool,
			"subcommand":     snap.key.Subcommand,
			"outcome":        snap.key.Outcome,
			"error_kind":     snap.key.Kind,
			"exit_code":      snap.key.ExitCode,
			"count":          snap.count,
			"avg_ms":         snap.avgMs,
			"p50_ms":         snap.p50Ms,
			"p95_ms":         snap.p95Ms,
			"max_ms":         snap.maxMs,
			"window_seconds": snap.windowSeconds,
		}
		svc.TrackEvent(NewTelemetryItem(ctx, EventCommandStats, properties, nil))
	}
}
