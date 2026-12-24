package machine

import (
	"crypto/sha256"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

const (
	askApp    = ":app=cairn:id="
	workersID = "workers"

	// Rex discards a report whose message decodes to more.
	maxMessage = 2048
	// procps works a start time out from the boot time, which it reads anew and may round
	// another way.
	startSlack = 2 * time.Second
)

func blockedRecord(id, kind, message string) string {
	if len(message) > maxMessage {
		message = strings.ToValidUTF8(message[:maxMessage], "")
	}
	return statusRecord("state=blocked:kind="+kind+askApp+id, "cairn", message)
}

// WorkersRecord is what a panel writes to its own terminal about the workers that need
// the user. An empty kind clears it.
func WorkersRecord(kind, message string) string {
	if kind == "" {
		return clearRecord(askApp + workersID)
	}
	return blockedRecord(workersID, kind, message)
}

func askID(question string) string {
	return fmt.Sprintf("ask/%x", sha256.Sum256([]byte(question)))[:len("ask/")+8]
}

// Asks remembers whose terminal shows each open question of a trail, one file per trail.
type Asks struct{ Dir string }

type asker struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
}

func (a Asks) edit(name string, edit func(askers map[string]asker) (changed bool)) error {
	if err := os.MkdirAll(a.Dir, 0o755); err != nil {
		return err
	}
	unlock, err := trail.Lock(filepath.Join(a.Dir, "."+name+".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	file := filepath.Join(a.Dir, name+".json")
	askers := map[string]asker{}
	if b, err := os.ReadFile(file); err == nil {
		if json.Unmarshal(b, &askers) != nil || askers == nil {
			askers = map[string]asker{}
		}
	}
	if !edit(askers) {
		return nil
	}
	if len(askers) == 0 {
		return os.Remove(file)
	}
	b, err := json.Marshal(askers)
	if err != nil {
		return err
	}
	return trail.WriteAtomic(file, b)
}

// Show marks the terminal cairn runs in as blocked on the question. Without a terminal
// there is nothing to mark.
func (a Asks) Show(name, question string) error {
	table, err := processTable()
	if err != nil {
		return nil
	}
	holder, found := terminalHolder(table, os.Getppid())
	if !found {
		return nil
	}
	started, err := startOf(holder.pid)
	if err != nil {
		return nil
	}
	id := askID(question)
	err = a.edit(name, func(askers map[string]asker) bool {
		askers[id] = asker{holder.pid, started}
		return true
	})
	if err != nil {
		return err
	}
	writeTTY(holder.tty, blockedRecord(id, "question", question))
	return nil
}

// Clear takes the marks of the trail's questions that are no longer open off their
// terminals. One that can't be cleared now is tried again next time.
func (a Asks) Clear(name string, open func() []trail.Question) error {
	return a.edit(name, func(askers map[string]asker) bool {
		n := len(askers)
		if n == 0 {
			return false
		}
		// Read under the lock: a question is on the trail before its asker is here.
		var ids []string
		for _, q := range open() {
			ids = append(ids, askID(q.Text))
		}
		maps.DeleteFunc(askers, func(id string, by asker) bool {
			return !slices.Contains(ids, id) && by.clear(id)
		})
		return len(askers) < n
	})
}

func (by asker) clear(id string) (settled bool) {
	if errors.Is(syscall.Kill(by.PID, 0), syscall.ESRCH) {
		return true
	}
	started, err := startOf(by.PID)
	if err != nil {
		return false
	}
	if started.Sub(by.Started).Abs() > startSlack {
		return true
	}
	return writeTerminal(by.PID, clearRecord(askApp+id)) == nil
}

func startOf(pid int) (time.Time, error) {
	// ps prints the date in the caller's language and time zone.
	out, err := output(sshTimeout, "", nil, "env", "LC_ALL=C", "TZ=UTC", "ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse("Mon Jan 2 15:04:05 2006", strings.Join(strings.Fields(string(out)), " "))
}
