// Package dispatch is the coordinator's side of a worker: an agent in a Rex session named
// after its task, on a machine that holds the task's mailbox.
package dispatch

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ken8203/cairn/internal/machine"
	"github.com/ken8203/cairn/internal/trail"
)

const (
	auto      = "auto"
	briefFile = "brief.md"
	turnWait  = 30 * time.Second
	turnPoll  = 2 * time.Second
	readLines = 120
	noteRunes = 200
)

var reviewPattern = regexp.MustCompile(`^review-[0-9]+\.md$`)

// An agent reports idle before it takes up its first prompt, so idle only counts for a
// later turn.
var (
	started = []string{"working", "blocked", "done", "error"}
	takenUp = []string{"working", "blocked", "idle", "done", "error"}
)

type Rex struct {
	Agents func(server string) (total, busy int, err error)
	// Sessions are the ids of the sessions labelled so.
	Sessions func(server, label string) ([]string, error)
	// Workers are the Sessions with a worker window, the only ones cairn ends.
	Workers func(server, label string) ([]string, error)
	// States is of every session, by label.
	States func(server string) (map[string]machine.Session, error)
	Kill   func(server string, ids []string) error
	New    func(server, session, cwd string, command []string) error
	// Agent is the worker's terminal in that session, its state from any report but the
	// worker's signal.
	Agent   func(server, session string) (Agent, bool, error)
	Send    func(server, session, block, text string) error
	Capture func(server, session string) (string, error)
	// Open shows a session, by id, in the user's Rex app.
	Open func(server, session string) error
}

// Agent is a worker's terminal. PID is 0 once its program has ended.
type Agent struct {
	Session, Block string
	PID            int
	State          string
	Since          time.Time
	Held           bool
}

type Dispatcher struct {
	Config  machine.Config
	Servers machine.Servers
	Rex     Rex
	Trails  trail.Store
	// Wait is how long an agent has to take up a turn, and Poll how often to look.
	Wait, Poll time.Duration
}

type Job struct {
	Task, Brief, Kind, Model, Effort string
	Machine                          string
	Repo, Clone, Branch, Base        string
}

type Started struct {
	Machine string `json:"machine"`
	CWD     string `json:"cwd"`
	Trail   string `json:"trail"`
	Status  string `json:"status"`
}

// Host is the machine of the task's worker step: the first unticked one, else the last.
func Host(steps []trail.Step, task string) (string, bool) {
	var host string
	for _, s := range steps {
		if s.Kind != trail.WorkerStep || s.Worker.Name != task {
			continue
		}
		host = s.Worker.Host
		if !s.Ticked {
			break
		}
	}
	return host, host != ""
}

// Start puts a worker on a machine and on the trail current, or on one named after the
// task, which bind attaches the session to.
func (d Dispatcher) Start(j Job, current string, bind func(trail string) error) (Started, error) {
	if err := j.check(); err != nil {
		return Started{}, err
	}
	command, err := d.Config.Command(j.Kind, j.Model, j.Effort)
	if err != nil {
		return Started{}, err
	}
	name := cmp.Or(current, j.Task)
	steps, _ := d.Trails.Load(name)
	if _, ok := Host(steps, j.Task); ok {
		return Started{}, fmt.Errorf("trail %s already has a worker %s", name, j.Task)
	}
	files, err := readBrief(j.Brief)
	if err != nil {
		return Started{}, err
	}
	from, err := local(j)
	if err != nil {
		return Started{}, err
	}
	m, err := d.pick(j.Machine, j.Task)
	if err != nil {
		return Started{}, err
	}

	places, err := m.Prepare(machine.Plan{Root: m.Root, Task: j.Task, Kind: j.Kind, Repo: from.name, Clone: j.Clone, Base: from.base})
	if err != nil {
		return Started{}, err
	}
	cwd := cmp.Or(places.Clone, places.Mailbox)
	if j.Branch != "" {
		cwd = machine.Worktree(places.Clone, j.Task)
		if !places.HasBase {
			if err := m.PushBase(from.dir, places.Clone, from.base, j.Task); err != nil {
				return Started{}, err
			}
		}
	}
	record := machine.Record{Repo: from.dir, Clone: places.Clone, Branch: j.Branch, Base: from.base, Kind: j.Kind, Model: j.Model, Effort: j.Effort, CWD: cwd, Trail: name}
	if err := m.CreateMailbox(machine.Box{Root: m.Root, Task: j.Task, Files: files, Record: record}); err != nil {
		return Started{}, err
	}
	command = slices.Concat(m.Wrap, command, []string{d.Config.Prompt(path.Join(places.Mailbox, briefFile))})
	if err := d.Rex.New(m.Rex, j.Task, cwd, command); err != nil {
		// The answer can be lost after the server has started the session.
		if ids, _ := d.Rex.Sessions(m.Rex, j.Task); len(ids) == 0 {
			return Started{}, fmt.Errorf("%w; run `cairn worker clean %s --machine %s`, then start it again", err, j.Task, m.Name)
		}
	}

	// Only now, since a step without its session reads as gone to a running `cairn wait`.
	if current == "" {
		err = bind(name)
	}
	if err == nil {
		err = d.Trails.Add(name, false, trail.Worker{Host: m.Name, Name: j.Task}.Step())
	}
	if err != nil {
		return Started{}, fmt.Errorf("%s runs on %s but is not on a trail: %w", j.Task, m.Name, err)
	}
	status, err := d.await(m.Rex, j.Task, started, time.Time{})
	if err != nil {
		return Started{}, err
	}
	return Started{Machine: m.Name, CWD: cwd, Trail: name, Status: status}, nil
}

func (d Dispatcher) Read(host, task string) (string, error) {
	m, err := d.find(host)
	if err != nil {
		return "", err
	}
	screen, err := d.Rex.Capture(m.Rex, task)
	if err != nil {
		if ids, listErr := d.Rex.Sessions(m.Rex, task); listErr == nil && len(ids) == 0 {
			return "", noWorker(task, m.Name)
		}
		return "", err
	}
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-readLines):], "\n") + "\n", nil
}

func (d Dispatcher) Open(host, task string) error {
	// A worker step may follow an agent cairn didn't start, on a server config.toml doesn't
	// name, so this needs neither.
	server := d.Servers.Of(host)
	ids, err := d.Rex.Workers(server, task)
	if err == nil && len(ids) == 0 {
		ids, err = d.Rex.Sessions(server, task)
	}
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return noWorker(task, host)
	}
	return d.Rex.Open(server, ids[0])
}

func (d Dispatcher) Followup(host, task, file, name string) (string, error) {
	review := filepath.Base(file)
	if !reviewPattern.MatchString(review) {
		return "", errors.New("review file must be named review-<n>.md")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	m, _, err := d.ownTask(host, task, name)
	if err != nil {
		return "", err
	}
	sent, err := m.Put(task, machine.File{Name: review, Mode: 0o644, Data: data})
	if err != nil {
		return "", err
	}
	return d.turn(m, task, "Read "+sent+" and address it. Update REPORT.md, then signal again.")
}

// Reply answers a worker, and notes the answer on the trail when there is one.
func (d Dispatcher) Reply(host, task, text, name string) (string, error) {
	m, _, err := d.ownTask(host, task, name)
	if err != nil {
		return "", err
	}
	status, err := d.turn(m, task, text)
	if err != nil || name == "" {
		return status, err
	}
	first, _, _ := strings.Cut(text, "\n")
	if r := []rune(first); len(r) > noteRunes {
		first = string(r[:noteRunes])
	}
	// The turn is taken, so a note that can't be written is not worth failing over.
	d.Trails.Note(name, task+" answered: "+first)
	return status, nil
}

func (j Job) check() error {
	if err := machine.CheckTask(j.Task); err != nil {
		return err
	}
	switch {
	case j.Brief == "" || j.Model == "" || j.Effort == "":
		return errors.New("start needs --brief, --model and --effort")
	case j.Kind == "":
		return errors.New("start needs --kind outside Claude Code")
	case j.Branch != "" && j.Repo == "":
		return errors.New("--branch needs --repo")
	case j.Clone != "" && j.Repo == "":
		return errors.New("--clone needs --repo")
	case j.Base != "" && j.Branch == "":
		return errors.New("--base needs --branch")
	}
	return nil
}

func readBrief(dir string) ([]machine.File, error) {
	if _, err := os.Stat(filepath.Join(dir, briefFile)); err != nil {
		return nil, fmt.Errorf("%s not found", filepath.Join(dir, briefFile))
	}
	var files []machine.File
	fsys := os.DirFS(dir)
	err := fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		// A link could point anywhere on this computer.
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", filepath.Join(dir, name))
		}
		data, err := fs.ReadFile(fsys, name)
		files = append(files, machine.File{Name: name, Mode: info.Mode().Perm(), Data: data})
		return err
	})
	return files, err
}

// source is the local repo a task comes from: its folder, the name of its main clone on
// a machine, and the commit its branch starts at.
type source struct{ dir, name, base string }

func local(j Job) (s source, err error) {
	if j.Repo == "" {
		return s, nil
	}
	if s.dir, err = machine.Git(j.Repo, "rev-parse", "--show-toplevel"); err != nil {
		return s, err
	}
	if j.Clone == "" {
		url, err := machine.Git(s.dir, "remote", "get-url", "origin")
		if err != nil {
			return s, err
		}
		if s.name, err = cloneName(url); err != nil {
			return s, err
		}
	}
	if j.Branch != "" {
		s.base, err = machine.Git(s.dir, "rev-parse", "--verify", "--end-of-options", cmp.Or(j.Base, "HEAD")+"^{commit}")
	}
	return s, err
}

// cloneName is the folder git would clone url into.
func cloneName(url string) (string, error) {
	trimmed := strings.TrimSuffix(strings.TrimRight(url, "/"), ".git")
	name := trimmed[strings.LastIndexAny(trimmed, "/:")+1:]
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("origin %s names no folder; pass --clone", url)
	}
	return name, nil
}

func (d Dispatcher) pick(name, task string) (machine.Checked, error) {
	if name == "" || name == auto {
		ms := d.Config.List()
		d.Servers.Remember(ms)
		machine.Probe(ms, false, d.Rex.Agents)
		m, err := machine.Pick(ms)
		if err != nil {
			return m, err
		}
		return m, d.free(m.Machine, task)
	}
	m, err := d.find(name)
	if err != nil {
		return machine.Checked{}, err
	}
	// Before the version check, so a machine that is down says how to wake it.
	if err := d.free(m, task); err != nil {
		return machine.Checked{}, err
	}
	return m.Check()
}

// free fails before anything is made on the machine, when its Rex doesn't answer or has a
// session labelled task, which `cairn wait` couldn't tell from the new one.
func (d Dispatcher) free(m machine.Machine, task string) error {
	taken, err := d.Rex.Sessions(m.Rex, task)
	switch {
	case err != nil:
		return unreachable(m, err)
	case len(taken) > 0:
		return fmt.Errorf("Rex on %s already has a session %s; kill it or pick another task name", m.Name, task)
	}
	return nil
}

func unreachable(m machine.Machine, err error) error {
	if m.Wake != "" {
		return fmt.Errorf("Rex on %s is unreachable; wake it with `%s`", m.Name, m.Wake)
	}
	return fmt.Errorf("Rex on %s is unreachable: %w", m.Name, err)
}

func (d Dispatcher) find(name string) (machine.Machine, error) {
	ms := d.Config.Named(name)
	d.Servers.Remember(ms)
	return machine.Find(ms, name)
}

// ready is find for a command that runs something on the machine itself.
func (d Dispatcher) ready(name string) (machine.Checked, error) {
	m, err := d.find(name)
	if err != nil {
		return machine.Checked{}, err
	}
	return m.Check()
}

func (d Dispatcher) ownTask(host, task, name string) (m machine.Checked, has bool, err error) {
	if m, err = d.ready(host); err != nil {
		return m, false, err
	}
	has, owner, err := m.HasTask(task)
	if err != nil {
		return m, false, err
	}
	return m, has, checkOwner(m.Name, task, name, owner)
}

func checkOwner(host, task, name, owner string) error {
	if owner == "" || owner == cmp.Or(name, task) {
		return nil
	}
	// The worker can write its record, and this goes into a command to run.
	if !trail.ValidName(owner) {
		return fmt.Errorf("%s on %s: its %s has no valid trail name: %q", task, host, machine.RecordFile, owner)
	}
	return fmt.Errorf("%s on %s belongs to trail %s: `cairn use %[3]s` only to take that trail's work over", task, host, owner)
}

func (d Dispatcher) running(m machine.Checked, task string) (Agent, error) {
	agent, found, err := d.Rex.Agent(m.Rex, task)
	switch {
	case err != nil:
		return agent, err
	case !found:
		return agent, noWorker(task, m.Name)
	case agent.PID == 0:
		return agent, exited(task)
	case agent.Held:
		return agent, fmt.Errorf("%s is held at a prompt; look with `cairn worker read %[1]s`, or show it to the user with `cairn worker open %[1]s`", task)
	}
	return agent, nil
}

func noWorker(task, host string) error {
	return fmt.Errorf("no worker %s on %s", task, host)
}

func exited(task string) error {
	return fmt.Errorf("%s has exited; look with `cairn worker read %[1]s`", task)
}

// turn submits text as a new turn. The last outcome is cleared first, so the next signal
// is this round's. A short turn can end between two looks, so any report after the
// submit shows it was taken up.
func (d Dispatcher) turn(m machine.Checked, task, text string) (string, error) {
	agent, err := d.running(m, task)
	if err != nil {
		return "", err
	}
	if err := m.ClearSignal(agent.PID); err != nil {
		return "", err
	}
	if agent, err = d.running(m, task); err != nil {
		return "", err
	}
	if err := d.Rex.Send(m.Rex, agent.Session, agent.Block, text); err != nil {
		return "", err
	}
	return d.await(m.Rex, task, takenUp, agent.Since)
}

// await waits for the agent to report one of the states in want, in a report newer than
// the one at before.
func (d Dispatcher) await(server, task string, want []string, before time.Time) (string, error) {
	wait := cmp.Or(d.Wait, turnWait)
	for deadline := time.Now().Add(wait); ; time.Sleep(cmp.Or(d.Poll, turnPoll)) {
		agent, found, err := d.Rex.Agent(server, task)
		if err == nil && found {
			if agent.PID == 0 {
				return "", exited(task)
			}
			if slices.Contains(want, agent.State) && agent.Since.After(before) {
				return agent.State, nil
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%s reported none of %s within %s; look with `cairn worker read %[1]s`", task, strings.Join(want, ", "), wait)
		}
	}
}
