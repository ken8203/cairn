package machine

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// A task's mailbox is <root>/delegate/<task> on its machine: the brief and reviews going
// out, the report coming back, and .task.json. A task on a branch also has the worktree
// <clone>.<task>, whose branch starts at refs/delegate/<task> in the clone. `clean` marks
// the mailbox .cleaned; the next task of that name moves it to <task>.<time>.

const (
	mailboxes = "delegate"
	// ReportFile is the worker's to write, the others cairn's.
	ReportFile  = "REPORT.md"
	RecordFile  = ".task.json"
	cleanedFile = ".cleaned"
	// archiveStamp is what follows the dot in a moved mailbox's name.
	archiveStamp = "20060102T150405.000"
)

var taskPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func CheckTask(task string) error {
	if !taskPattern.MatchString(task) {
		return fmt.Errorf("task %q must match [a-z][a-z0-9_-]{0,31}", task)
	}
	return nil
}

func baseRef(task string) string { return "refs/delegate/" + task }

func Worktree(clone, task string) string { return clone + "." + task }

// Record is a task's .task.json, which its worker can write too.
type Record struct {
	Repo   string `json:"repo"`
	Clone  string `json:"clone"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Kind   string `json:"kind"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
	CWD    string `json:"cwd"`
	// Trail is the trail the worker's step goes on, which with the task's name says
	// whose task this is. A record an older cairn wrote has none.
	Trail string `json:"trail"`
}

// Plan is what a task asks of a machine before its mailbox is made. Its main clone is
// Clone, else the folder Repo under Root; a task tied to no repo has neither.
type Plan struct {
	Root  string `json:"root"`
	Task  string `json:"task"`
	Kind  string `json:"kind"`
	Repo  string `json:"repo,omitempty"`
	Clone string `json:"clone,omitempty"`
	Base  string `json:"base,omitempty"`
}

// Places are a plan's absolute paths on the machine. HasBase says the clone had the
// plan's base commit, so the task's base ref is set.
type Places struct {
	Mailbox string `json:"mailbox"`
	Clone   string `json:"clone,omitempty"`
	HasBase bool   `json:"has_base,omitzero"`
}

type File struct {
	Name string      `json:"name"`
	Mode fs.FileMode `json:"mode"`
	Data []byte      `json:"data"`
}

type Box struct {
	Root   string `json:"root"`
	Task   string `json:"task"`
	Files  []File `json:"files"`
	Record Record `json:"record"`
}

type delivery struct {
	Root string `json:"root"`
	Task string `json:"task"`
	File File   `json:"file"`
}

type delivered struct {
	Path string `json:"path"`
}

func (m Checked) Prepare(p Plan) (places Places, err error) {
	err = m.run(gitTimeout, "prepare", p, &places)
	return places, err
}

func (m Checked) CreateMailbox(b Box) error {
	return m.run(gitTimeout, "mailbox", b, &struct{}{})
}

// Put adds a file to a task's mailbox and returns its path there.
func (m Checked) Put(task string, f File) (string, error) {
	var d delivered
	err := m.run(sshTimeout, "put", delivery{m.Root, task, f}, &d)
	return d.Path, err
}

// ClearSignal drops the outcome the worker whose program is pid last signalled.
func (m Checked) ClearSignal(pid int) error {
	return m.run(sshTimeout, "clear", signalled{pid}, &struct{}{})
}

// PushBase sends a commit of the local repo to a clone on the machine as the task's base.
func (m Machine) PushBase(repo, clone, commit, task string) error {
	_, err := output(gitTimeout, "", nil, "git", "-C", repo, "push", "-q", "--no-verify", m.URL(clone), "+"+commit+":"+baseRef(task))
	if err != nil {
		return fmt.Errorf("git push to %s: %w", m.Name, err)
	}
	return nil
}

// URL is the git address of a repo at an absolute path on the machine.
func (m Machine) URL(repo string) string {
	if strings.HasPrefix(m.SSH, "ssh://") {
		return strings.TrimSuffix(m.SSH, "/") + repo
	}
	return m.SSH + ":" + repo
}

func expand(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = home + p[1:]
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%s is not an absolute path", p)
	}
	return filepath.Clean(p), nil
}

func mailboxDir(root, task string) (string, error) {
	if err := CheckTask(task); err != nil {
		return "", err
	}
	root, err := expand(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, mailboxes, task), nil
}

func exists(box string) error {
	return fmt.Errorf("mailbox %s already exists", box)
}

func retire(box string) error { return write(box, File{Name: cleanedFile, Mode: 0o644}) }

// retired reports whether `clean` or `prune` is done with a mailbox, which frees its
// task's name.
func retired(box string) bool {
	_, err := os.Lstat(filepath.Join(box, cleanedFile))
	return err == nil
}

// Git is the trimmed stdout of git run in dir.
func Git(dir string, args ...string) (string, error) {
	out, err := GitOutput(dir, args...)
	return strings.TrimSpace(out), err
}

// GitOutput is git's stdout as it is. git gets less time than a coordinator waits for an
// op, so the machine's own error gets back.
func GitOutput(dir string, args ...string) (string, error) {
	out, err := output(gitTimeout-time.Minute, "", nil, "git", append([]string{"-C", dir}, args...)...)
	if err != nil {
		command := args[0]
		if command == "-c" {
			command = args[2]
		}
		return "", fmt.Errorf("git %s in %s: %w", command, dir, err)
	}
	return string(out), nil
}

func prepare(p Plan) (Places, error) {
	box, err := mailboxDir(p.Root, p.Task)
	if err != nil {
		return Places{}, err
	}
	if _, err := os.Lstat(box); err == nil && !retired(box) {
		return Places{}, exists(box)
	}
	places := Places{Mailbox: box}
	if p.Repo == "" && p.Clone == "" {
		return places, nil
	}
	if places.Clone, err = expand(cmp.Or(p.Clone, path.Join(p.Root, p.Repo))); err != nil {
		return Places{}, err
	}
	if !mainClone(places.Clone) {
		return Places{}, fmt.Errorf("no main clone at %s; set it up by hand", places.Clone)
	}
	if p.Kind == "claude" && !trusted(places.Clone) {
		return Places{}, fmt.Errorf("%s is not trusted; run claude there once and accept", places.Clone)
	}
	if _, err := Git(places.Clone, "fetch", "-q", "origin"); err != nil {
		return Places{}, err
	}
	// A push of objects the clone already has can hang: git 2.54's send-pack sends no
	// pack, and a 2.47 receive-pack keeps waiting for one. So set the ref here when it can.
	if p.Base != "" {
		if _, err := Git(places.Clone, "cat-file", "-e", p.Base+"^{commit}"); err == nil {
			if _, err := Git(places.Clone, "update-ref", baseRef(p.Task), p.Base); err != nil {
				return Places{}, err
			}
			places.HasBase = true
		}
	}
	return places, nil
}

// Claude Code writes ~/.claude.json with JavaScript, which keeps a string cut
// mid-character.
var claudeJSON = []json.Options{jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true)}

// trusted reports whether Claude Code's folder trust prompt was accepted for the clone,
// which its worktrees take over.
func trusted(clone string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	var config struct {
		Projects map[string]struct {
			Trusted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	return err == nil && json.Unmarshal(b, &config, claudeJSON...) == nil && config.Projects[clone].Trusted
}

func createMailbox(b Box) (struct{}, error) {
	box, err := mailboxDir(b.Root, b.Task)
	if err != nil {
		return struct{}{}, err
	}
	if err := os.MkdirAll(filepath.Dir(box), 0o755); err != nil {
		return struct{}{}, err
	}
	// Kept under a name with a dot, which no task can have.
	if retired(box) {
		if err := os.Rename(box, box+"."+time.Now().UTC().Format(archiveStamp)); err != nil {
			return struct{}{}, err
		}
	}
	if err := os.Mkdir(box, 0o755); errors.Is(err, fs.ErrExist) {
		return struct{}{}, exists(box)
	} else if err != nil {
		return struct{}{}, err
	}
	// git links a worktree to its clone with this file. One that was there before is not
	// this task's.
	link := filepath.Join(Worktree(b.Record.Clone, b.Task), ".git")
	_, before := os.Lstat(link)
	if err := fill(box, b); err != nil {
		// A checkout hook fails git after it has made the worktree, which clean can only
		// find by the record.
		if _, after := os.Lstat(link); b.Record.Branch != "" && before != nil && after == nil {
			return struct{}{}, fmt.Errorf("%w; the worktree was made anyway, which `cairn worker clean` with --machine removes", err)
		}
		return struct{}{}, errors.Join(err, os.RemoveAll(box))
	}
	return struct{}{}, nil
}

func fill(box string, b Box) error {
	record, err := json.Marshal(b.Record)
	if err != nil {
		return err
	}
	for _, f := range append(b.Files, File{Name: RecordFile, Mode: 0o644, Data: append(record, '\n')}) {
		if err := write(box, f); err != nil {
			return err
		}
	}
	if b.Record.Branch == "" {
		return nil
	}
	_, err = Git(b.Record.Clone, "worktree", "add", "-q", "-b", b.Record.Branch, Worktree(b.Record.Clone, b.Task), baseRef(b.Task))
	return err
}

// write keeps a file inside the folder, whatever its name says.
func write(dir string, f File) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(path.Dir(f.Name), 0o755); err != nil {
		return err
	}
	return root.WriteFile(f.Name, f.Data, f.Mode.Perm())
}

func put(d delivery) (delivered, error) {
	box, err := mailboxDir(d.Root, d.Task)
	if err != nil {
		return delivered{}, err
	}
	if fi, err := os.Stat(box); err != nil || !fi.IsDir() {
		return delivered{}, fmt.Errorf("no mailbox %s", box)
	}
	if err := write(box, d.File); err != nil {
		return delivered{}, err
	}
	return delivered{filepath.Join(box, d.File.Name)}, nil
}
