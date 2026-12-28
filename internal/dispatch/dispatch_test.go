package dispatch

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ken8203/cairn/internal/machine"
	"github.com/ken8203/cairn/internal/trail"
)

func TestMain(m *testing.M) {
	// Git exports these to hooks and `rebase -x`; left set, the tests' git calls
	// would act on that repository instead of their temp ones (#22).
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX"} {
		os.Unsetenv(k)
	}
	os.Exit(m.Run())
}

func at(second int) time.Time { return time.Date(2026, 12, 1, 10, 0, second, 0, time.UTC) }

func agent(state string, second int) Agent {
	return Agent{Session: "session:s1", Block: "block:b1", PID: 42, State: state, Since: at(second)}
}

// fixture is a dispatcher whose machines answer through a fake ssh, and whose Rex
// reports the agents in turn, the last one for good.
type fixture struct {
	Dispatcher
	t      *testing.T
	dir    string
	agents []Agent
	calls  []string
	// sessions are the ids of those labelled with the task, and starts says New makes one
	// even when it fails.
	sessions []string
	starts   bool
	// plain says those sessions have no worker window.
	plain      bool
	newErr     error
	down       string
	screen     string
	captureErr error
	onKill     func()
	// states answers one call each, the last one for good.
	states  []map[string]machine.Session
	killErr error
	// mu guards what machines swept at once both reach.
	mu sync.Mutex
}

func newFixture(t *testing.T, config string) *fixture {
	t.Helper()
	dir := t.TempDir()
	// ssh -o BatchMode=yes -o ConnectTimeout=10 <destination> -- <cairn> __machine <op>,
	// or git's own call for a fetch.
	ssh := `#!/bin/sh
dir=${0%/*}
for last; do :; done
case $last in git-upload-pack*) exec sh -c "$last" ;; esac
echo "$5 $9" >> "$dir/ssh.log"
cat > "$dir/$9.in"
case "$5 $9" in
'old version') echo '{"protocol":1}' ;;
*' version') echo '{"protocol":4}' ;;
*' load') echo '{"cpus":4,"load1":1}' ;;
*' prepare') cat "$dir/places" 2>/dev/null || echo '{"mailbox":"/m/code/delegate/fix"}' ;;
*' put') echo '{"path":"/m/code/delegate/fix/review-2.md"}' ;;
*' mailbox' | *' clear') echo '{}' ;;
*' has') cat "$dir/has" 2>/dev/null || echo '{"task":true}' ;;
*' collect') cat "$dir/mail" 2>/dev/null || { echo 'cairn: no REPORT.md in /m/code/delegate/fix' >&2; exit 1; } ;;
*' clean') echo '{"did":["removed the worktree /m/code/api.fix","kept the branch \\u001b[2Jfeat: no merged PR"]}' ;;
*' scan') cat "$dir/scan" 2>/dev/null || echo '[]' ;;
*' prune') cat "$dir/prune" 2>/dev/null || { echo 'cairn: disk full' >&2; exit 1; } ;;
*) exit 255 ;;
esac
`
	f := &fixture{t: t, dir: dir}
	f.write("ssh", ssh)
	f.write("config.toml", config)
	f.write("brief/brief.md", "# fix\n")
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	c, err := machine.ReadConfig(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	f.Dispatcher = Dispatcher{
		Config:  c,
		Servers: machine.Servers{Config: filepath.Join(dir, "config.toml"), Cache: filepath.Join(dir, "cache", "rex.json")},
		Trails:  trail.Store{Dir: filepath.Join(dir, "trails")},
		Wait:    200 * time.Millisecond,
		Poll:    time.Millisecond,
		Rex: Rex{
			Agents: func(string) (int, int, error) { return 0, 0, nil },
			Sessions: func(server, _ string) ([]string, error) {
				if server == f.down {
					return nil, errors.New("no server")
				}
				return f.sessions, nil
			},
			Workers: func(server, _ string) ([]string, error) {
				if server == f.down {
					return nil, errors.New("no server")
				}
				if f.plain {
					return nil, nil
				}
				return f.sessions, nil
			},
			Kill: func(server string, ids []string) error {
				f.calls = append(f.calls, fmt.Sprintf("kill %s %q", server, ids))
				if f.onKill != nil {
					f.onKill()
				}
				return f.killErr
			},
			States: func(server string) (map[string]machine.Session, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				if server == f.down {
					return nil, errors.New("no server")
				}
				f.calls = append(f.calls, "states "+server)
				if len(f.states) == 0 {
					return nil, nil
				}
				states := f.states[0]
				if len(f.states) > 1 {
					f.states = f.states[1:]
				}
				return states, nil
			},
			New: func(server, session, cwd string, command []string) error {
				f.calls = append(f.calls, fmt.Sprintf("new %s %s %s %q", server, session, cwd, command))
				if f.starts {
					f.sessions = []string{"session:s1"}
				}
				return f.newErr
			},
			Agent: func(server, session string) (Agent, bool, error) {
				if len(f.agents) == 0 {
					return Agent{}, false, nil
				}
				a := f.agents[0]
				if len(f.agents) > 1 {
					f.agents = f.agents[1:]
				}
				return a, true, nil
			},
			Send: func(server, session, block, text string) error {
				f.calls = append(f.calls, strings.Join([]string{"send", server, session, block, text}, " "))
				return nil
			},
			Capture: func(server, session string) (string, error) { return f.screen, f.captureErr },
			Open: func(server, session string) error {
				f.calls = append(f.calls, "open "+server+" "+session)
				return nil
			},
		},
	}
	return f
}

func (f *fixture) write(name, content string) string {
	f.t.Helper()
	file := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
		f.t.Fatal(err)
	}
	return file
}

func (f *fixture) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(f.dir, name))
	return string(b)
}

func (f *fixture) job() Job {
	return Job{Task: "fix", Brief: filepath.Join(f.dir, "brief"), Kind: "claude", Model: "opus", Effort: "high"}
}

func (f *fixture) trail(name string) string { return f.read("trails/" + name + ".md") }

func noBind(string) error { return errors.New("bound a session that has a trail") }

const devbox = `
[[machines]]
name = "devbox"
rex = "devbox-rex"
wrap = ["nice", "-n", "5"]
`

func TestReadGone(t *testing.T) {
	f := newFixture(t, devbox)
	f.captureErr = errors.New("rex capture on devbox-rex: session not found")
	if _, err := f.Read("devbox", "fix"); err == nil || err.Error() != "no worker fix on devbox" {
		t.Errorf("read of a gone session: %v", err)
	}
	f.sessions = []string{"session:s1", "session:s2"}
	if _, err := f.Read("devbox", "fix"); !errors.Is(err, f.captureErr) {
		t.Errorf("read of a session Rex can't capture: %v", err)
	}
}

func TestStartRefuses(t *testing.T) {
	f := newFixture(t, devbox)
	f.write("linked/brief.md", "x")
	if err := os.Symlink("/etc/hostname", filepath.Join(f.dir, "linked", "secret")); err != nil {
		t.Fatal(err)
	}
	f.write("trails/taken.md", "# taken\n\n- [x] worker devbox/fix\n\n## Notes\n")
	f.write("trails/fix.md", "# fix\n\n- [ ] worker other/fix\n\n## Notes\n")
	for _, tt := range []struct {
		name, current, why string
		edit               func(*Job)
	}{
		{"a bad task", "", `task "Fix" must match`, func(j *Job) { j.Task = "Fix" }},
		{"a long task", "", "must match", func(j *Job) { j.Task = "a" + strings.Repeat("b", 32) }},
		{"no brief", "", "start needs --brief, --model and --effort", func(j *Job) { j.Brief = "" }},
		{"no model", "", "start needs --brief, --model and --effort", func(j *Job) { j.Model = "" }},
		{"no effort", "", "start needs --brief, --model and --effort", func(j *Job) { j.Effort = "" }},
		{"no kind", "", "start needs --kind outside Claude Code", func(j *Job) { j.Kind = "" }},
		{"an unknown kind", "", `unknown agent kind "gemini"`, func(j *Job) { j.Kind = "gemini" }},
		{"a branch without a repo", "", "--branch needs --repo", func(j *Job) { j.Branch = "b" }},
		{"a clone without a repo", "", "--clone needs --repo", func(j *Job) { j.Clone = "/c" }},
		{"a base without a branch", "", "--base needs --branch", func(j *Job) { j.Repo, j.Base = ".", "HEAD" }},
		{"a folder without brief.md", "x", "brief.md not found", func(j *Job) { j.Brief = f.dir }},
		{"a link in the brief", "x", "secret is not a regular file", func(j *Job) { j.Brief = filepath.Join(f.dir, "linked") }},
		{"a worker the trail has, even ticked", "taken", "trail taken already has a worker fix", func(*Job) {}},
		{"one on the trail it would join", "", "trail fix already has a worker fix", func(*Job) {}},
	} {
		j := f.job()
		tt.edit(&j)
		if _, err := f.Start(j, tt.current, noBind); err == nil || !strings.Contains(err.Error(), tt.why) {
			t.Errorf("%s: %v, want %s", tt.name, err, tt.why)
		}
	}
	if log := f.read("ssh.log"); log != "" || len(f.calls) > 0 {
		t.Errorf("reached a machine: %s %q", log, f.calls)
	}
}

func TestStartTrail(t *testing.T) {
	const command = `new devbox-rex fix /m/code/delegate/fix ["nice" "-n" "5" "claude" "--permission-mode" "auto" "--model" "opus" "--effort" "high" "Read /m/code/delegate/fix/brief.md and follow it."]`
	t.Run("starts one named after the task", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.write("brief/notes/common.md", "shared\n")
		// Idle comes before the prompt is taken up, so it doesn't count.
		f.agents = []Agent{{PID: 42}, agent("idle", 1), agent("working", 2)}
		var bound []string
		got, err := f.Start(f.job(), "", func(name string) error {
			bound = append(bound, name)
			_, err := f.Trails.Create(name)
			return err
		})
		if want := (Started{Machine: "devbox", CWD: "/m/code/delegate/fix", Trail: "fix", Status: "working"}); err != nil || got != want {
			t.Fatalf("start = %+v, %v", got, err)
		}
		if !slices.Equal(bound, []string{"fix"}) {
			t.Errorf("bound %q", bound)
		}
		if got := f.trail("fix"); got != "# fix\n\n- [ ] worker devbox/fix\n\n## Notes\n" {
			t.Errorf("trail:\n%s", got)
		}
		if !slices.Equal(f.calls, []string{command}) {
			t.Errorf("rex ran %q", f.calls)
		}
		if got := f.read("ssh.log"); got != "devbox version\ndevbox load\ndevbox version\ndevbox prepare\ndevbox mailbox\n" {
			t.Errorf("ssh ran %q", got)
		}
		if got := f.read("prepare.in"); got != `{"root":"~/code","task":"fix","kind":"claude"}` {
			t.Errorf("prepare = %s", got)
		}
		want := `{"root":"~/code","task":"fix","files":[{"name":"brief.md","mode":493,"data":"IyBmaXgK"},{"name":"notes/common.md","mode":493,"data":"c2hhcmVkCg=="}],"record":{"repo":"","clone":"","branch":"","base":"","kind":"claude","model":"opus","effort":"high","cwd":"/m/code/delegate/fix","trail":"fix"}}`
		if got := f.read("mailbox.in"); got != want {
			t.Errorf("mailbox = %s", got)
		}
	})
	t.Run("joins the session's", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.write("trails/chain.md", "# chain\n\n- [ ] acme/api#1\n- [ ] release\n\n## Notes\n")
		f.agents = []Agent{agent("blocked", 1)}
		got, err := f.Start(f.job(), "chain", noBind)
		if err != nil || got.Trail != "chain" || got.Status != "blocked" {
			t.Fatalf("start = %+v, %v", got, err)
		}
		if got := f.trail("chain"); got != "# chain\n\n- [ ] acme/api#1\n- [ ] release\n- [ ] worker devbox/fix\n\n## Notes\n" {
			t.Errorf("trail:\n%s", got)
		}
		if f.trail("fix") != "" {
			t.Error("made a trail of its own")
		}
		if got := f.read("mailbox.in"); !strings.Contains(got, `"trail":"chain"`) {
			t.Errorf("mailbox = %s", got)
		}
	})
	t.Run("keeps a session that started though Rex said it failed", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.newErr, f.starts = errors.New("rex new on devbox-rex: no answer within 10s"), true
		f.agents = []Agent{agent("working", 1)}
		got, err := f.Start(f.job(), "", func(name string) error {
			_, err := f.Trails.Create(name)
			return err
		})
		if err != nil || got.Status != "working" || !strings.Contains(f.trail("fix"), "worker devbox/fix") {
			t.Errorf("start = %+v, %v\n%s", got, err, f.trail("fix"))
		}
	})
	t.Run("says what a branch leaves behind", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.newErr = errors.New("full")
		f.write("places", `{"mailbox":"/m/code/delegate/fix","clone":"/m/code/api","has_base":true}`)
		repo := t.TempDir()
		for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "one"}} {
			if _, err := machine.Git(repo, args...); err != nil {
				t.Fatal(err)
			}
		}
		j := f.job()
		j.Repo, j.Clone, j.Branch = repo, "/m/code/api", "feat/fix"
		_, err := f.Start(j, "", noBind)
		if want := "full; run `cairn worker clean fix --machine devbox`, then start it again"; err == nil || err.Error() != want {
			t.Errorf("start: %v", err)
		}
	})
	t.Run("adds nothing when Rex can't start it", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.newErr = errors.New("rex new on devbox-rex: full")
		_, err := f.Start(f.job(), "", noBind)
		if want := "rex new on devbox-rex: full; run `cairn worker clean fix --machine devbox`, then start it again"; err == nil || err.Error() != want {
			t.Errorf("start: %v", err)
		}
		if f.trail("fix") != "" {
			t.Error("a trail without a worker")
		}
	})
}

func TestStartAwaits(t *testing.T) {
	for _, tt := range []struct {
		name, why string
		agents    []Agent
	}{
		{"an agent that ends", "fix has exited; look with `cairn worker read fix`", []Agent{{State: "working", Since: at(1)}}},
		{"one that stays idle", "fix reported none of working, blocked, done, error within 200ms; look with `cairn worker read fix`", []Agent{agent("idle", 1)}},
	} {
		f := newFixture(t, devbox)
		f.write("trails/chain.md", "# chain\n\n## Notes\n")
		f.agents = tt.agents
		if _, err := f.Start(f.job(), "chain", noBind); err == nil || err.Error() != tt.why {
			t.Errorf("%s: %v", tt.name, err)
		}
		if !strings.Contains(f.trail("chain"), "worker devbox/fix") {
			t.Errorf("%s: the worker is off the trail", tt.name)
		}
	}
}

func TestStartPicks(t *testing.T) {
	const pool = `
[[pools]]
name = "cloud"
list = """echo '[
  {"name":"old","state":"running","load":{"cpus":8,"load1":0}},
  {"name":"new","state":"running","rex":"new-rex","load":{"cpus":8,"load1":6}},
  {"name":"asleep","state":"stopped","wake":"cloud up asleep"}]'"""
`
	for _, name := range []string{"", auto} {
		f := newFixture(t, pool)
		f.agents = []Agent{agent("working", 1)}
		j := f.job()
		j.Machine = name
		if got, err := f.Start(j, "chain", noBind); err != nil || got.Machine != "new" {
			t.Errorf("%q: %+v, %v", name, got, err)
		}
		if got := f.read("ssh.log"); got != "old version\nnew version\nnew prepare\nnew mailbox\n" {
			t.Errorf("%q: ssh ran %q", name, got)
		}
		if got := f.Servers.Of("new"); got != "new-rex" {
			t.Errorf("the listing wasn't kept: %s", got)
		}
	}

	f := newFixture(t, pool+devbox)
	f.down = "devbox-rex"
	for name, want := range map[string]string{
		"devbox": "Rex on devbox is unreachable: no server",
		"old":    "upgrade cairn on old: it speaks protocol 1, this cairn 4",
		"asleep": "asleep is stopped; wake it with `cloud up asleep`",
		"nope":   `no machine "nope" in config.toml`,
	} {
		j := f.job()
		j.Machine = name
		if _, err := f.Start(j, "", noBind); err == nil || err.Error() != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Rex lets two sessions share a label, and `cairn wait` goes by it.
	f.sessions = []string{"session:s1"}
	for _, name := range []string{"", "devbox"} {
		f.down = ""
		j := f.job()
		j.Machine = name
		_, err := f.Start(j, "", noBind)
		if err == nil || !strings.HasSuffix(err.Error(), " already has a session fix; kill it or pick another task name") {
			t.Errorf("%q with a session of that name: %v", name, err)
		}
	}
	if log := f.read("ssh.log"); strings.Contains(log, "prepare") {
		t.Errorf("set up a task: %s", log)
	}
	if len(f.calls) > 0 {
		t.Errorf("started %q", f.calls)
	}
}

func TestReply(t *testing.T) {
	f := newFixture(t, devbox)
	f.write("trails/chain.md", "# chain\n\n## Notes\n")
	// The same idle report is still there after the submit, until the agent takes it up.
	f.agents = []Agent{agent("idle", 1), agent("idle", 1), agent("idle", 1), agent("idle", 2)}
	text := strings.Repeat("é", 250) + "\nand more"
	status, err := f.Reply("devbox", "fix", text, "chain")
	if err != nil || status != "idle" {
		t.Fatalf("reply = %q, %v", status, err)
	}
	if want := []string{"send devbox-rex session:s1 block:b1 " + text}; !slices.Equal(f.calls, want) {
		t.Errorf("rex ran %q", f.calls)
	}
	if got := f.read("ssh.log"); got != "devbox version\ndevbox has\ndevbox clear\n" {
		t.Errorf("ssh ran %q", got)
	}
	if got := f.read("clear.in"); got != `{"pid":42}` {
		t.Errorf("clear = %s", got)
	}
	_, notes := f.Trails.Load("chain")
	if len(notes) != 1 || !strings.HasSuffix(notes[0], " fix answered: "+strings.Repeat("é", 200)) {
		t.Errorf("notes = %q", notes)
	}

	if _, err := f.Reply("devbox", "fix", "again", "chain"); err == nil || !strings.HasPrefix(err.Error(), "fix reported none of working, blocked, idle, done, error") {
		t.Errorf("a turn nobody took: %v", err)
	}
	if _, notes := f.Trails.Load("chain"); len(notes) != 1 {
		t.Errorf("noted an answer that wasn't taken: %q", notes)
	}

	for want, agents := range map[string][]Agent{
		"no worker fix on devbox":                           nil,
		"fix has exited; look with `cairn worker read fix`": {{State: "done", Since: at(1)}},
	} {
		f.agents, f.calls = agents, nil
		if _, err := f.Reply("devbox", "fix", "hi", ""); err == nil || err.Error() != want || len(f.calls) > 0 {
			t.Errorf("%v, sent %q, want %s", err, f.calls, want)
		}
	}
}

func TestFollowup(t *testing.T) {
	f := newFixture(t, devbox)
	for _, name := range []string{"review.md", "review-1.txt", "notes-1.md", "review-a.md", "review-1.md.bak"} {
		if _, err := f.Followup("devbox", "fix", f.write(name, "x"), ""); err == nil || err.Error() != "review file must be named review-<n>.md" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.Followup("devbox", "fix", filepath.Join(f.dir, "review-9.md"), ""); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing review: %v", err)
	}
	if got := f.read("ssh.log"); got != "" {
		t.Errorf("ssh ran %q", got)
	}

	f.agents = []Agent{agent("done", 1), agent("done", 1), agent("working", 2)}
	status, err := f.Followup("devbox", "fix", f.write("review-2.md", "tighten\n"), "")
	if err != nil || status != "working" {
		t.Fatalf("followup = %q, %v", status, err)
	}
	if got := f.read("put.in"); got != `{"root":"~/code","task":"fix","file":{"name":"review-2.md","mode":420,"data":"dGlnaHRlbgo="}}` {
		t.Errorf("put = %s", got)
	}
	want := "send devbox-rex session:s1 block:b1 Read /m/code/delegate/fix/review-2.md and address it. Update REPORT.md, then signal again."
	if !slices.Equal(f.calls, []string{want}) {
		t.Errorf("rex ran %q", f.calls)
	}
}

func TestTurnHeldAtPrompt(t *testing.T) {
	f := newFixture(t, devbox)
	f.write("trails/chain.md", "# chain\n\n## Notes\n")
	review := f.write("review-1.md", "tighten\n")
	want := "fix is held at a prompt; look with `cairn worker read fix`, or show it to the user with `cairn worker open fix`"
	held := agent("working", 1)
	held.Held = true
	f.agents = []Agent{held}
	for name, turn := range map[string]func() (string, error){
		"reply":    func() (string, error) { return f.Reply("devbox", "fix", "yes", "chain") },
		"followup": func() (string, error) { return f.Followup("devbox", "fix", review, "chain") },
	} {
		if _, err := turn(); err == nil || err.Error() != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if log := f.read("ssh.log"); strings.Contains(log, "clear") {
		t.Errorf("cleared the signal: %q", log)
	}
	if _, notes := f.Trails.Load("chain"); len(f.calls) > 0 || len(notes) > 0 {
		t.Errorf("sent %q, noted %q", f.calls, notes)
	}

	f.agents = []Agent{agent("working", 1), held}
	if _, err := f.Reply("devbox", "fix", "yes", ""); err == nil || err.Error() != want || len(f.calls) > 0 {
		t.Errorf("held before the send: %v, sent %q", err, f.calls)
	}

	for name, state := range map[string]string{"asked, then ended its turn": "idle", "still working": "working"} {
		f.agents, f.calls = []Agent{agent(state, 1), agent(state, 1), agent("working", 2)}, nil
		if _, err := f.Reply("devbox", "fix", "main", ""); err != nil || len(f.calls) != 1 {
			t.Errorf("%s: %v, sent %q", name, err, f.calls)
		}
	}
}

func TestTaskOfAnotherTrail(t *testing.T) {
	const (
		steps   = "# chain\n\n- [ ] worker devbox/fix\n\n## Notes\n"
		another = "fix on devbox belongs to trail other: `cairn use other` only to take that trail's work over"
		madeUp  = `fix on devbox: its .task.json has no valid trail name: "x; rm -rf ~"`
	)
	verbs := map[string]func(f *fixture, name string) error{
		"reply": func(f *fixture, name string) error {
			_, err := f.Reply("devbox", "fix", "yes", name)
			return err
		},
		"followup": func(f *fixture, name string) error {
			_, err := f.Followup("devbox", "fix", f.write("review-1.md", "tighten\n"), name)
			return err
		},
		"collect": func(f *fixture, name string) error {
			return f.Collect("devbox", "fix", filepath.Join(f.dir, "home"), name, io.Discard)
		},
	}
	// name is the session's trail, owner the one the task's record names.
	for _, tt := range []struct{ name, owner, refused string }{
		{"chain", "other", another},
		{"", "other", another},
		{"chain", "x; rm -rf ~", madeUp},
		{"chain", "chain", ""},
		{"chain", "", ""},
		{"", "fix", ""},
	} {
		for verb, run := range verbs {
			t.Run(fmt.Sprintf("%s from %q of %q", verb, tt.name, tt.owner), func(t *testing.T) {
				f := newFixture(t, devbox)
				f.write("trails/chain.md", steps)
				f.write("has", `{"task":true,"trail":"`+tt.owner+`"}`)
				f.mail(`{"trail":"` + tt.owner + `"}`)
				f.agents = []Agent{agent("done", 1), agent("done", 1), agent("working", 2)}
				err := run(f, tt.name)
				if tt.refused == "" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				if err == nil || err.Error() != tt.refused {
					t.Errorf("err = %v", err)
				}
				asked := "has"
				if verb == "collect" {
					asked = "collect"
				}
				if got := f.read("ssh.log"); got != "devbox version\ndevbox "+asked+"\n" {
					t.Errorf("ssh ran %q", got)
				}
				if got := f.trail("chain"); got != steps || len(f.calls) > 0 {
					t.Errorf("sent %q and left\n%s", f.calls, got)
				}
				if _, err := os.Stat(filepath.Join(f.dir, "home")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("wrote the local dir: %v", err)
				}
			})
		}
	}
}

func TestRead(t *testing.T) {
	f := newFixture(t, devbox)
	var lines []string
	for i := range 130 {
		lines = append(lines, fmt.Sprint(i))
	}
	f.screen = strings.Join(lines, "\n") + "\n"
	if got, err := f.Read("devbox", "fix"); err != nil || got != strings.Join(lines[10:], "\n")+"\n" {
		t.Errorf("read = %q, %v", got, err)
	}
	f.screen = "short\n"
	if got, err := f.Read("devbox", "fix"); err != nil || got != "short\n" {
		t.Errorf("read = %q, %v", got, err)
	}
}

func TestOpen(t *testing.T) {
	f := newFixture(t, devbox)
	if err := f.Open("devbox", "fix"); err == nil || err.Error() != "no worker fix on devbox" {
		t.Errorf("open of a gone session: %v", err)
	}
	f.sessions = []string{"session:s1"}
	if err := f.Open("devbox", "fix"); err != nil || !slices.Contains(f.calls, "open devbox-rex session:s1") {
		t.Errorf("open = %v, calls %q", err, f.calls)
	}
	f.plain = true
	if err := f.Open("laptop", "claims"); err != nil || !slices.Contains(f.calls, "open laptop session:s1") {
		t.Errorf("open of an agent cairn didn't start, on a host not in config.toml = %v, calls %q", err, f.calls)
	}
}

func TestHost(t *testing.T) {
	f := newFixture(t, devbox)
	f.write("trails/t.md", "# t\n\n- [x] worker a/fix\n- [ ] worker b/fix\n- [ ] worker c/fix\n- [x] worker d/done\n- [x] worker e/done\n- [ ] fix\n\n## Notes\n")
	steps, _ := f.Trails.Load("t")
	for task, want := range map[string]string{"fix": "b", "done": "e", "none": ""} {
		if got, ok := Host(steps, task); got != want || ok != (want != "") {
			t.Errorf("Host(%s) = %q, %v", task, got, ok)
		}
	}
}

func TestLocal(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("HOME", repo)
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"remote", "add", "origin", "git@github.com:acme/api.git"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "one"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "two"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %q: %s", args, out)
		}
	}
	head, _ := machine.Git(repo, "rev-parse", "HEAD")
	first, _ := machine.Git(repo, "rev-parse", "HEAD~1")
	top, _ := machine.Git(repo, "rev-parse", "--show-toplevel")
	for _, tt := range []struct {
		job  Job
		want source
	}{
		{Job{}, source{}},
		{Job{Repo: repo}, source{dir: top, name: "api"}},
		{Job{Repo: repo, Branch: "b"}, source{dir: top, name: "api", base: head}},
		{Job{Repo: repo, Branch: "b", Base: "HEAD~1", Clone: "/c"}, source{dir: top, base: first}},
	} {
		if got, err := local(tt.job); err != nil || got != tt.want {
			t.Errorf("local(%+v) = %+v, %v", tt.job, got, err)
		}
	}
	for _, base := range []string{"nope", "--all"} {
		if _, err := local(Job{Repo: repo, Branch: "b", Base: base}); err == nil {
			t.Errorf("took base %s", base)
		}
	}
	for url, want := range map[string]string{
		"https://github.com/acme/web.git": "web",
		"https://github.com/acme/web/":    "web",
		"ssh://git@host:22/acme/web":      "web",
		"host:web.git":                    "web",
		"/srv/git/web":                    "web",
		"https://example.com/..":          "",
	} {
		if got, err := cloneName(url); got != want || (err == nil) != (want != "") {
			t.Errorf("cloneName(%s) = %q, %v", url, got, err)
		}
	}
}
