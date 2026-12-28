package dispatch

import (
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ken8203/cairn/internal/machine"
)

// mail is what the machine's collect op answers with.
func (f *fixture) mail(record string) {
	b64 := base64.StdEncoding.EncodeToString
	f.write("mail", `{"report":"`+b64([]byte("all done\n"))+`","record":"`+b64([]byte(record))+`"}`)
}

func (f *fixture) collect() (string, error) {
	var out strings.Builder
	err := f.Collect("devbox", "fix", filepath.Join(f.dir, "home", "fix"), &out)
	return out.String(), err
}

func TestCollectResearch(t *testing.T) {
	f := newFixture(t, devbox)
	if _, err := f.collect(); err == nil || !strings.Contains(err.Error(), "no REPORT.md in /m/code/delegate/fix") {
		t.Errorf("collect without a report: %v", err)
	}
	record := `{"repo":"","clone":"","branch":"","base":"","kind":"codex"}`
	f.mail(record)
	out, err := f.collect()
	if want := "report: " + filepath.Join(f.dir, "home", "fix", "REPORT.md") + "\n"; err != nil || out != want {
		t.Errorf("collect = %q, %v", out, err)
	}
	if got := f.read("home/fix/REPORT.md"); got != "all done\n" {
		t.Errorf("report = %q", got)
	}
	if got := f.read("home/fix/.task.json"); got != record {
		t.Errorf("record = %q", got)
	}
	if got := f.read("collect.in"); got != `{"root":"~/code","task":"fix"}` {
		t.Errorf("collect asked %s", got)
	}
}

func TestCollectBranch(t *testing.T) {
	f := newFixture(t, devbox)
	home, clone := filepath.Join(f.dir, "src"), filepath.Join(f.dir, "code", "api")
	git := func(repo string, args ...string) string {
		t.Helper()
		out, err := machine.Git(repo, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	git(f.dir, "init", "-q", "-b", "main", home)
	git(home, "commit", "-q", "--allow-empty", "-m", "one")
	base := git(home, "rev-parse", "HEAD")
	git(f.dir, "clone", "-q", home, clone)
	git(clone, "switch", "-q", "-c", "feat/fix")
	f.write("code/api/login.go", "package login\n")
	git(clone, "add", "login.go")
	git(clone, "commit", "-q", "-m", "fix \x1b[2Jlogin")
	git(clone, "tag", "-a", "-m", "release", "v9")
	tip := git(clone, "rev-parse", "HEAD")
	record := func(repo, branch, base string) string {
		return `{"repo":"` + repo + `","clone":"` + clone + `","branch":"` + branch + `","base":"` + base + `"}`
	}

	f.mail(record(home, "feat/fix", base))
	out, err := f.collect()
	if err != nil {
		t.Fatal(err)
	}
	want := "branch: refs/remotes/devbox/feat/fix (base " + base + ")\n" +
		tip[:7] + " fix [2Jlogin\n" +
		" login.go | 1 +\n" +
		" 1 file changed, 1 insertion(+)\n" +
		"report: " + filepath.Join(f.dir, "home", "fix", "REPORT.md") + "\n"
	if out != want {
		t.Errorf("collect = %q, want %q", out, want)
	}
	if got := git(home, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main\nrefs/remotes/devbox/feat/fix" {
		t.Errorf("refs at home:\n%s", got)
	}

	// The worker can write its record, so it can name anything.
	written := filepath.Join(f.dir, "written")
	for _, tt := range []struct{ record, why string }{
		{record("/nowhere/api", "feat/fix", base), `no repo "/nowhere/api" on this computer`},
		{record(".", "feat/fix", base), `no repo "." on this computer`},
		{record(home, "feat/fix", "--output="+written), "names no clone and base commit"},
		{record(home, "*", base), `"*" is no branch name`},
		{record(home, "main:refs/heads/main", base), "is no branch name"},
	} {
		f.mail(tt.record)
		if _, err := f.collect(); err == nil || !strings.Contains(err.Error(), tt.why) {
			t.Errorf("%s: %v, want %s", tt.record, err, tt.why)
		}
	}
	if _, err := os.Stat(written); !os.IsNotExist(err) {
		t.Errorf("git wrote the file its base named: %v", err)
	}
}

func TestClean(t *testing.T) {
	const (
		steps   = "# chain\n\n- [ ] worker devbox/fix\n- [ ] worker devbox/other\n\n## Notes\n"
		ticked  = "# chain\n\n- [x] worker devbox/fix\n- [ ] worker devbox/other\n\n## Notes\n"
		machine = "removed the worktree /m/code/api.fix\nkept the branch [2Jfeat: no merged PR\ncleaned fix\n"
	)
	clean := func(f *fixture, name string) (string, error) {
		var out strings.Builder
		err := f.Clean("devbox", "fix", name, &out)
		return out.String(), err
	}

	t.Run("leaves a session alone when the machine has no such task", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.sessions = []string{"session:s1"}
		f.write("has", `{"task":false}`)
		out, err := clean(f, "")
		if want := "no step devbox/fix to tick\nleft Rex session fix on devbox: the machine has no such task to clean\n" + machine; err != nil || out != want {
			t.Errorf("clean = %q, %v", out, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("rex ran %q", f.calls)
		}
	})

	t.Run("leaves a session with no worker window", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.sessions, f.plain = []string{"session:s1"}, true
		out, err := clean(f, "")
		if want := "no step devbox/fix to tick\nno worker session fix on devbox\n" + machine; err != nil || out != want {
			t.Errorf("clean = %q, %v", out, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("rex ran %q", f.calls)
		}
	})

	t.Run("ticks the step before ending the sessions", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.write("trails/chain.md", steps)
		f.write("has", `{"task":true,"trail":"chain"}`)
		f.sessions = []string{"session:s1", "session:s2"}
		var atKill string
		f.onKill = func() { atKill = f.trail("chain") }
		out, err := clean(f, "chain")
		if want := "ticked devbox/fix on chain\nended Rex session session:s1, session:s2 on devbox\n" + machine; err != nil || out != want {
			t.Errorf("clean = %q, %v", out, err)
		}
		if atKill != ticked {
			t.Errorf("trail as the sessions ended:\n%s", atKill)
		}
		if !slices.Equal(f.calls, []string{`kill devbox-rex ["session:s1" "session:s2"]`}) {
			t.Errorf("rex ran %q", f.calls)
		}
		if got := f.read("ssh.log"); got != "devbox version\ndevbox has\ndevbox clean\n" {
			t.Errorf("ssh ran %q", got)
		}
		f.sessions = nil
		out, err = clean(f, "chain")
		if want := "no step devbox/fix to tick\nno worker session fix on devbox\n" + machine; err != nil || out != want {
			t.Errorf("a second clean = %q, %v", out, err)
		}
		if got := f.trail("chain"); got != ticked || len(f.calls) != 1 {
			t.Errorf("a second clean ran %q and left\n%s", f.calls, got)
		}
	})
	t.Run("leaves alone a trail without the step", func(t *testing.T) {
		for _, name := range []string{"", "chain"} {
			f := newFixture(t, devbox)
			const other = "# chain\n\n- [ ] worker mac-mini/fix\n\n## Notes\n"
			f.write("trails/chain.md", other)
			out, err := clean(f, name)
			if err != nil || !strings.HasPrefix(out, "no step devbox/fix to tick\n") {
				t.Errorf("clean on %q = %q, %v", name, out, err)
			}
			if got := f.trail("chain"); got != other {
				t.Errorf("trail:\n%s", got)
			}
		}
	})
	t.Run("refuses a task another trail started", func(t *testing.T) {
		const refused = "fix on devbox belongs to trail other: tick your own step with `cairn done devbox/fix`, or `cairn use other` only to take that trail's work over"
		for _, tt := range []struct{ name, has string }{
			{"chain", `{"task":true,"trail":"other"}`},
			{"", `{"task":true,"trail":"other"}`},
			{"chain", `{"task":false,"trail":"other"}`},
		} {
			f := newFixture(t, devbox)
			f.write("trails/chain.md", steps)
			f.write("has", tt.has)
			f.sessions = []string{"session:s1"}
			out, err := clean(f, tt.name)
			if err == nil || err.Error() != refused || out != "" {
				t.Errorf("clean on %q of %s = %q, %v", tt.name, tt.has, out, err)
			}
			if got := f.trail("chain"); got != steps || len(f.calls) > 0 {
				t.Errorf("ran %q and left\n%s", f.calls, got)
			}
			if got := f.read("ssh.log"); got != "devbox version\ndevbox has\n" {
				t.Errorf("ssh ran %q", got)
			}
		}
	})
	t.Run("offers no command for a trail name the worker made up", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.write("has", `{"task":true,"trail":"x; rm -rf ~"}`)
		f.sessions = []string{"session:s1"}
		out, err := clean(f, "chain")
		if want := `fix on devbox: its .task.json has no valid trail name: "x; rm -rf ~"`; err == nil || err.Error() != want || out != "" {
			t.Errorf("clean = %q, %v", out, err)
		}
		if len(f.calls) > 0 || strings.Contains(f.read("ssh.log"), "clean") {
			t.Errorf("ran %q", f.calls)
		}
	})
	t.Run("cleans the failed start of a session with no trail", func(t *testing.T) {
		f := newFixture(t, devbox)
		f.newErr = errors.New("full")
		if _, err := f.Start(f.job(), "", noBind); err == nil {
			t.Fatal("started")
		}
		var box struct {
			Record struct {
				Trail string `json:"trail"`
			} `json:"record"`
		}
		if err := json.Unmarshal([]byte(f.read("mailbox.in")), &box); err != nil {
			t.Fatal(err)
		}
		f.write("has", `{"task":true,"trail":"`+box.Record.Trail+`"}`)
		if out, err := clean(f, ""); err != nil || !strings.HasSuffix(out, "cleaned fix\n") {
			t.Errorf("clean = %q, %v", out, err)
		}
	})
	t.Run("changes nothing while it can't reach the machine", func(t *testing.T) {
		for name, config := range map[string]string{"Rex is down": devbox, "its cairn is old": "[[machines]]\nname = \"devbox\"\nssh = \"old\"\n"} {
			f := newFixture(t, config)
			f.write("trails/chain.md", steps)
			f.down = "devbox-rex"
			if out, err := clean(f, "chain"); err == nil || out != "" {
				t.Errorf("%s: clean = %q, %v", name, out, err)
			}
			if got := f.trail("chain"); got != steps || len(f.calls) > 0 {
				t.Errorf("%s: ran %q and left\n%s", name, f.calls, got)
			}
		}
	})
	t.Run("refuses a label that is no task", func(t *testing.T) {
		f := newFixture(t, devbox)
		if err := f.Clean("devbox", "My Shell", "", &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "must match") {
			t.Errorf("clean: %v", err)
		}
		if len(f.calls) > 0 || f.read("ssh.log") != "" {
			t.Errorf("reached the machine: %q", f.calls)
		}
	})
}
