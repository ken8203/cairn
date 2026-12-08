package machine

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// SignalApp names the program status record a worker reports its outcome in.
const SignalApp = "delegate"

// OSC 7501 reports a program's status to its terminal, which keeps a record per app and
// id. The title and message are base64.
const (
	statusStart = "\x1b]7501;"
	statusID    = ":app=" + SignalApp + ":id=task"
	statusEnd   = "\x1b\\"
)

var signalFields = map[string]string{
	"done":    "state=done",
	"partial": "state=done",
	"blocked": "state=blocked:kind=question",
}

var ErrSignalUsage = errors.New("usage: cairn worker signal done|partial|blocked <message>")

func Signal(outcome, message string) error {
	record, err := signalRecord(outcome, message)
	if err != nil {
		return err
	}
	return writeTerminal(os.Getpid(), record)
}

func signalRecord(outcome, message string) (string, error) {
	fields, ok := signalFields[outcome]
	// A done without a message is no outcome to `cairn wait`.
	if !ok || message == "" {
		return "", ErrSignalUsage
	}
	b64 := base64.StdEncoding.EncodeToString
	return statusStart + fields + statusID + ":title=" + b64([]byte(outcome)) + ":msg=" + b64([]byte(message)) + statusEnd, nil
}

type signalled struct {
	PID int `json:"pid"`
}

// The agent owns the terminal its signal went to, so the clearing goes there too.
func clearSignal(s signalled) (struct{}, error) {
	return struct{}{}, writeTerminal(s.PID, statusStart+"state=clear"+statusID+statusEnd)
}

// writeTerminal writes to the terminal of pid or of its nearest ancestor with one: the
// shell an agent runs a command in has none, while the agent does.
func writeTerminal(pid int, record string) error {
	table, err := output(sshTimeout, "", nil, "ps", "-A", "-o", "pid=,ppid=,tty=")
	if err != nil {
		return fmt.Errorf("ps: %w", err)
	}
	tty := terminalAbove(string(table), pid)
	if tty == "" {
		return fmt.Errorf("no terminal above process %d", pid)
	}
	f, err := os.OpenFile("/dev/"+tty, os.O_WRONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(record)
	return errors.Join(err, f.Close())
}

// terminalAbove reads `ps -o pid=,ppid=,tty=`, where a process without a terminal has ?
// on Linux and ?? on macOS.
func terminalAbove(table string, pid int) string {
	type process struct {
		parent int
		tty    string
	}
	processes := map[int]process{}
	for line := range strings.Lines(table) {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		id, idErr := strconv.Atoi(f[0])
		parent, parentErr := strconv.Atoi(f[1])
		if idErr == nil && parentErr == nil {
			processes[id] = process{parent, f[2]}
		}
	}
	for range len(processes) {
		p, ok := processes[pid]
		if !ok || pid <= 1 {
			break
		}
		if p.tty != "?" && p.tty != "??" {
			return p.tty
		}
		pid = p.parent
	}
	return ""
}
