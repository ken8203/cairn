package machine

import (
	"bytes"
	json "encoding/json/v2"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	// Git exports these to hooks and `rebase -x`; left set, the tests' git calls
	// would act on that repository instead of their temp ones (#22).
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX"} {
		os.Unsetenv(k)
	}
	os.Exit(m.Run())
}

// op runs a `cairn __machine` op as a coordinator would.
func op(name string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var w bytes.Buffer
	if err := Serve("", []string{name}, bytes.NewReader(b), &w); err != nil {
		return err
	}
	return json.Unmarshal(w.Bytes(), out)
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v, %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// clones makes a home whose code folder has a clone of an origin, which author, another
// clone of it, can add commits to.
func clones(t *testing.T) (home, clone, author string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@example.invalid")
	}
	origin, author, clone := filepath.Join(home, "origin.git"), filepath.Join(home, "author"), filepath.Join(home, "code", "api")
	run(t, home, "init", "-q", "--bare", "-b", "main", origin)
	run(t, home, "clone", "-q", origin, author)
	commit(t, author, "one")
	run(t, author, "push", "-q", "origin", "HEAD:main")
	run(t, home, "clone", "-q", origin, clone)
	return home, clone, author
}

func commit(t *testing.T, repo, msg string) string {
	t.Helper()
	run(t, repo, "commit", "-q", "--allow-empty", "-m", msg)
	return run(t, repo, "rev-parse", "HEAD")
}

func trust(t *testing.T, home, clone string) {
	t.Helper()
	config := `{"numStartups":3,"numStartups":4,"projects":{"` + clone + `":{"hasTrustDialogAccepted":true,"history":["cut \ud83d"]}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPrepare(t *testing.T) {
	home, clone, author := clones(t)
	pushed := commit(t, author, "pushed since the clone")
	run(t, author, "push", "-q", "origin", "HEAD:main")
	unpushed := commit(t, author, "only the coordinator has this")
	if err := os.MkdirAll(filepath.Join(home, "code", "delegate", "taken"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "code", "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	box := filepath.Join(home, "code", "delegate", "fix")
	plan := Plan{Root: "~/code", Task: "fix", Kind: "codex", Repo: "api"}
	with := func(edit func(*Plan)) Plan {
		p := plan
		edit(&p)
		return p
	}

	for _, tt := range []struct {
		name, why string
		plan      Plan
	}{
		{"an existing mailbox", "mailbox " + filepath.Join(home, "code", "delegate", "taken") + " already exists", with(func(p *Plan) { p.Task = "taken" })},
		{"a missing clone", "no main clone at " + filepath.Join(home, "code", "web") + "; set it up by hand", with(func(p *Plan) { p.Repo = "web" })},
		{"a folder that isn't a clone", "no main clone at ", with(func(p *Plan) { p.Clone = "~/code/plain" })},
		{"an untrusted clone", clone + " is not trusted; run claude there once and accept", with(func(p *Plan) { p.Kind = "claude" })},
		{"a task that is a path", `task "../up" must match`, with(func(p *Plan) { p.Task = "../up" })},
		{"a relative clone", "code/api is not an absolute path", with(func(p *Plan) { p.Clone = "code/api" })},
	} {
		if err := op("prepare", tt.plan, &Places{}); err == nil || !strings.HasPrefix(err.Error(), tt.why) {
			t.Errorf("%s: %v, want %s", tt.name, err, tt.why)
		}
	}
	if got := run(t, clone, "rev-parse", "origin/main"); got == pushed {
		t.Error("a refused plan fetched")
	}

	var places Places
	if err := op("prepare", Plan{Root: "~/code", Task: "fix", Kind: "claude"}, &places); err != nil || places != (Places{Mailbox: box}) {
		t.Errorf("no repo: %+v, %v", places, err)
	}
	trust(t, home, clone)
	if err := op("prepare", with(func(p *Plan) { p.Kind, p.Base = "claude", pushed }), &places); err != nil || places != (Places{Mailbox: box, Clone: clone, HasBase: true}) {
		t.Fatalf("a base origin has: %+v, %v", places, err)
	}
	if got := run(t, clone, "rev-parse", "refs/delegate/fix"); got != pushed {
		t.Errorf("base ref = %s", got)
	}
	places = Places{}
	if err := op("prepare", with(func(p *Plan) { p.Task, p.Base = "other", unpushed }), &places); err != nil || places.HasBase {
		t.Errorf("a base it lacks: %+v, %v", places, err)
	}
	if got := run(t, clone, "for-each-ref", "refs/delegate/other"); got != "" {
		t.Errorf("base ref without the commit: %s", got)
	}
}

func TestMailbox(t *testing.T) {
	home, clone, _ := clones(t)
	base := run(t, clone, "rev-parse", "HEAD")
	run(t, clone, "update-ref", baseRef("fix"), base)
	box := filepath.Join(home, "code", "delegate", "fix")
	record := Record{Repo: "/src/api", Clone: clone, Branch: "feat/fix", Base: base, Kind: "claude", Model: "opus", Effort: "high", CWD: Worktree(clone, "fix"), Trail: "chain"}
	files := []File{
		{Name: "brief.md", Mode: 0o644, Data: []byte("# fix\n")},
		{Name: "notes/run.sh", Mode: 0o755, Data: []byte("true\n")},
	}
	send := Box{Root: "~/code", Task: "fix", Files: files, Record: record}
	if err := op("mailbox", send, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]fs.FileMode{"brief.md": 0o644, "notes/run.sh": 0o755} {
		fi, err := os.Stat(filepath.Join(box, name))
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", name, fi, err)
		}
	}
	want := `{"repo":"/src/api","clone":"` + clone + `","branch":"feat/fix","base":"` + base + `","kind":"claude","model":"opus","effort":"high","cwd":"` + clone + `.fix","trail":"chain"}` + "\n"
	if b, err := os.ReadFile(filepath.Join(box, ".task.json")); err != nil || string(b) != want {
		t.Errorf(".task.json = %s, %v", b, err)
	}
	if got := run(t, clone+".fix", "rev-parse", "--abbrev-ref", "HEAD"); got != "feat/fix" {
		t.Errorf("worktree branch = %s", got)
	}

	send.Files = []File{{Name: "brief.md", Mode: 0o644, Data: []byte("other")}}
	if err := op("mailbox", send, &struct{}{}); err == nil || err.Error() != "mailbox "+box+" already exists" {
		t.Errorf("an existing mailbox: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(box, "brief.md")); string(b) != "# fix\n" {
		t.Errorf("the brief was replaced: %s", b)
	}

	// The branch is taken, so the worktree fails and the mailbox must not be left.
	send.Task = "again"
	run(t, clone, "update-ref", baseRef("again"), base)
	if err := op("mailbox", send, &struct{}{}); err == nil || !strings.HasPrefix(err.Error(), "git worktree in "+clone) {
		t.Errorf("a taken branch: %v", err)
	}
	for _, name := range []string{"../escaped", "/tmp/escaped", "a/../../escaped"} {
		send.Files = []File{{Name: name, Mode: 0o644, Data: []byte("x")}}
		if err := op("mailbox", send, &struct{}{}); err == nil {
			t.Errorf("wrote %s", name)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "code", "delegate", "again")); !os.IsNotExist(err) {
		t.Errorf("a failed mailbox is left: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "code", "delegate", "escaped")); !os.IsNotExist(err) {
		t.Errorf("escaped the mailbox: %v", err)
	}

	var d delivered
	review := delivery{Root: "~/code", Task: "fix", File: File{Name: "review-1.md", Mode: 0o644, Data: []byte("tighten\n")}}
	if err := op("put", review, &d); err != nil || d.Path != filepath.Join(box, "review-1.md") {
		t.Fatalf("put: %+v, %v", d, err)
	}
	if b, _ := os.ReadFile(d.Path); string(b) != "tighten\n" {
		t.Errorf("review = %s", b)
	}
	review.Task = "again"
	if err := op("put", review, &d); err == nil || !strings.HasPrefix(err.Error(), "no mailbox ") {
		t.Errorf("put without a mailbox: %v", err)
	}
	review.Task, review.File.Name = "fix", "../review-2.md"
	if err := op("put", review, &d); err == nil {
		t.Error("put outside the mailbox")
	}
}
