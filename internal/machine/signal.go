package machine

import (
	"encoding/base64"
	"errors"
	"fmt"
	"iter"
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
	return statusRecord(fields+statusID, outcome, message), nil
}

func statusRecord(fields, title, message string) string {
	b64 := base64.StdEncoding.EncodeToString
	return statusStart + fields + ":title=" + b64([]byte(title)) + ":msg=" + b64([]byte(message)) + statusEnd
}

func clearRecord(id string) string { return statusStart + "state=clear" + id + statusEnd }

type signalled struct {
	PID int `json:"pid"`
}

// The agent owns the terminal its signal went to, so the clearing goes there too.
func clearSignal(s signalled) (struct{}, error) {
	return struct{}{}, writeTerminal(s.PID, clearRecord(statusID))
}

// writeTerminal writes to the terminal of pid or of its nearest ancestor with one: the
// shell an agent runs a command in has none, while the agent does.
func writeTerminal(pid int, record string) error {
	table, err := processTable()
	if err != nil {
		return err
	}
	tty := terminalAbove(table, pid)
	if tty == "" {
		return fmt.Errorf("no terminal above process %d", pid)
	}
	return writeTTY(tty, record)
}

func writeTTY(tty, record string) error {
	f, err := os.OpenFile("/dev/"+tty, os.O_WRONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(record)
	return errors.Join(err, f.Close())
}

func processTable() (string, error) {
	table, err := output(sshTimeout, "", nil, "ps", "-A", "-o", "pid=,ppid=,tty=")
	if err != nil {
		return "", fmt.Errorf("ps: %w", err)
	}
	return string(table), nil
}

type process struct {
	pid, parent int
	tty         string
}

func terminalAbove(table string, pid int) string {
	for p := range lineage(table, pid) {
		if p.tty != "" {
			return p.tty
		}
	}
	return ""
}

// terminalHolder is the outermost process on the terminal of pid or of its nearest
// ancestor with one, such as the shell an agent was started from, so it is there for as
// long as the terminal is.
func terminalHolder(table string, pid int) (holder process, found bool) {
	for p := range lineage(table, pid) {
		if found && p.tty != holder.tty {
			break
		}
		if p.tty != "" {
			holder, found = p, true
		}
	}
	return holder, found
}

// lineage is pid and its ancestors in `ps -o pid=,ppid=,tty=`, where a process without a
// terminal has ? on Linux and ?? on macOS.
func lineage(table string, pid int) iter.Seq[process] {
	processes := map[int]process{}
	for line := range strings.Lines(table) {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		id, idErr := strconv.Atoi(f[0])
		parent, parentErr := strconv.Atoi(f[1])
		if idErr == nil && parentErr == nil {
			processes[id] = process{id, parent, strings.Trim(f[2], "?")}
		}
	}
	return func(yield func(process) bool) {
		for range len(processes) {
			p, ok := processes[pid]
			if !ok || pid <= 1 || !yield(p) {
				return
			}
			pid = p.parent
		}
	}
}
