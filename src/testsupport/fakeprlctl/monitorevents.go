package fakeprlctl

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/models"
)

// queuedEvent is one NDJSON line of the monitor-events queue. It carries an
// extra "user" key the service ignores: a real `prlctl monitor-events` runs as
// one account and only ever reports that account's VMs, so the fake filters on
// it the same way.
type queuedEvent struct {
	models.ParallelsServiceEvent
	User string `json:"user,omitempty"`
}

// EnvTailIdle caps how long a monitor-events process may sit without emitting,
// so a leaked fake can never outlive the test that started it.
const EnvTailIdle = "PRLCTL_FAKE_TAIL_IDLE"

// DefaultTailIdle is generous: the fake must survive the whole test binary.
const DefaultTailIdle = 20 * time.Minute

func cmdMonitorEvents(argv, rest []string) int {
	eventsPath := os.Getenv(EnvEvents)
	if eventsPath == "" {
		fmt.Fprintln(os.Stderr, "fakeprlctl: no events queue configured")
		return 1
	}
	asUser := os.Getenv(EnvUser)
	idle := DefaultTailIdle
	if raw := os.Getenv(EnvTailIdle); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			idle = parsed
		}
	}

	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	// A real monitor prints nothing until an event arrives; the service's
	// reader blocks on ReadString('\n') until then.
	offset := int64(0)
	lastOutput := time.Now()
	for {
		line, got, err := readNextLine(eventsPath, offset)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
			return 1
		}
		if got {
			offset += int64(len(line))
			event, ok := decodeQueued(line)
			if !ok {
				continue
			}
			if event.User != asUser {
				continue
			}
			if event.EventName == SentinelEventName {
				return 0
			}
			if _, err := out.WriteString(strings.TrimRight(line, "\n") + "\n"); err != nil {
				return 1
			}
			// The service reads through a PTY; flushing per line is what makes
			// the whole pipeline observable instead of buffering until exit.
			if err := out.Flush(); err != nil {
				return 1
			}
			lastOutput = time.Now()
			continue
		}
		if time.Since(lastOutput) > idle {
			return 0
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// readNextLine returns the next complete line at offset, without the newline.
func readNextLine(path string, offset int64) (string, bool, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", false, err
	}
	reader := bufio.NewReader(f)
	line, err := reader.ReadString('\n')
	if err == io.EOF {
		return "", false, nil // partial line: wait for the rest
	}
	if err != nil {
		return "", false, err
	}
	return line, true, nil
}

func decodeQueued(line string) (queuedEvent, bool) {
	var event queuedEvent
	if err := json.Unmarshal([]byte(line), &event); err != nil {
		return queuedEvent{}, false
	}
	return event, true
}

// QueueEvent appends an event to the monitor queue as emitted by username.
// Test-side helper.
func QueueEvent(eventsPath, username string, event models.ParallelsServiceEvent) error {
	payload := struct {
		models.ParallelsServiceEvent
		User string `json:"user,omitempty"`
	}{ParallelsServiceEvent: event, User: username}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return appendLine(eventsPath, raw)
}

// QueueEventWithInfo appends an event whose "Additional info" is written
// verbatim from the map.
//
// The real prlctl adds keys the service has no field for, and its output goes
// through a PTY, so the decoder has to tolerate both. This is how a test feeds
// either through: add a key to info that models.AdditionalInfo does not model
// and assert the service still acts on the event.
func QueueEventWithInfo(eventsPath, username, vmID, eventName string, info map[string]interface{}) error {
	payload := map[string]interface{}{
		"Timestamp":  nowStamp(),
		"VM ID":      vmID,
		"Event name": eventName,
	}
	if info != nil {
		payload["Additional info"] = info
	}
	if username != "" {
		payload["user"] = username
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return appendLine(eventsPath, raw)
}

func appendLine(path string, raw []byte) error {
	if err := os.MkdirAll(dirOf(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(raw, '\n'))
	return err
}
