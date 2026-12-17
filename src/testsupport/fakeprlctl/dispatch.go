package fakeprlctl

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Dispatch runs the fake when this process was started by one of the shims.
// A consumer calls it as the very first statement of its TestMain:
//
//	func TestMain(m *testing.M) {
//		fakeprlctl.Dispatch()
//		os.Exit(m.Run())
//	}
//
// When the fake role is set this never returns — it executes the command and
// exits with the fake's exit code. Otherwise it returns immediately and the
// caller carries on running tests.
func Dispatch() {
	role := os.Getenv(EnvRole)
	if role == "" {
		return
	}
	os.Exit(run(role, os.Args[1:]))
}

// run is the fake's main: record the call, then hand over to the role handler.
func run(role string, args []string) int {
	argv := append([]string{role}, args...)
	recordCall(role, argv)

	switch role {
	case "prlctl":
		return runPrlctl(argv)
	case "prlsrvctl":
		return runSrvctl(argv)
	default:
		fmt.Fprintf(os.Stderr, "fakeprlctl: unknown role %q\n", role)
		return 2
	}
}

// recordCall appends this invocation to the call log. One small O_APPEND write
// keeps concurrent processes from interleaving partial lines.
func recordCall(role string, argv []string) {
	path := os.Getenv(EnvCalls)
	if path == "" {
		return
	}
	if err := os.MkdirAll(dirOf(path), 0o755); err != nil {
		return
	}
	cwd, _ := os.Getwd()
	line, err := json.Marshal(Call{
		Role: role,
		User: os.Getenv(EnvUser),
		Argv: argv,
		Cwd:  cwd,
		At:   time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

// ReadCalls returns every recorded invocation in order.
func ReadCalls(path string) ([]Call, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var calls []Call
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var call Call
		if err := json.Unmarshal([]byte(line), &call); err != nil {
			return nil, fmt.Errorf("fakeprlctl: corrupt call log line %q: %w", line, err)
		}
		call.Ordinal = len(calls)
		calls = append(calls, call)
	}
	return calls, nil
}

// ClearCalls truncates the call log.
func ClearCalls(path string) error {
	if path == "" {
		return nil
	}
	return os.Truncate(path, 0)
}

// currentTime is the fake's only clock; kept as a var so a test can freeze the
// timestamps it stamps into the event queue.
var currentTime = time.Now

func dirOf(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[:i]
	}
	if i := strings.LastIndex(path, `\`); i >= 0 {
		return path[:i]
	}
	return "."
}

func outFormat(v interface{}) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("{\"fakeprlctl_error\":%q}", err.Error())
	}
	return string(raw)
}
