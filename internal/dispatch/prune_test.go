package dispatch

import (
	json "encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ken8203/cairn/internal/machine"
)

const machines = `
[[machines]]
name = "devbox"
rex = "devbox-rex"

[[machines]]
name = "old"

[[machines]]
name = "nas"

[[pools]]
name = "cloud"
list = "echo '[{\"name\":\"asleep\",\"state\":\"stopped\",\"wake\":\"cloud up asleep\"}]'"
`

const (
	worktree = `{"kind":"worktree","repo":"api","name":"fix","verdict":"prune","reason":"its PR is merged","end_sessions":true}`
	worker   = `{"kind":"worker","name":"look","verdict":"prune","reason":"it reported over a day ago","end_sessions":true}`
	mailbox  = `{"kind":"mailbox","name":"gone","verdict":"prune","reason":"unchanged for 14 days"}`
	dirty    = `{"kind":"worktree","repo":"api","name":"wip","verdict":"skip","reason":"uncommitted changes","end_sessions":true}`
)

func found(findings ...string) string { return "[" + strings.Join(findings, ",") + "]" }

func (f *fixture) prune(name string, apply bool) (string, error) {
	var out strings.Builder
	err := f.Prune(name, apply, &out)
	return out.String(), err
}

// ops are the machine ops that ran on devbox, in order.
func (f *fixture) ops() (ops []string) {
	for line := range strings.Lines(f.read("ssh.log")) {
		if op, ok := strings.CutPrefix(strings.TrimSpace(line), "devbox "); ok {
			ops = append(ops, op)
		}
	}
	return ops
}

func TestPruneDryRun(t *testing.T) {
	f := newFixture(t, machines)
	f.down = "nas"
	f.write("scan", found(worktree, dirty, `{"kind":"branch","repo":"api","name":"feat/\u001b[2Jx","verdict":"prune","reason":"its PR is closed"}`))
	out, err := f.prune("", false)
	want := "prune  devbox  worktree  api.fix        its PR is merged\n" +
		"skip   devbox  worktree  api.wip        uncommitted changes\n" +
		"prune  devbox  branch    api:feat/[2Jx  its PR is closed\n" +
		"skip   old     machine   -              upgrade cairn on old: it speaks protocol 1, this cairn 4\n" +
		"skip   nas     machine   -              Rex on nas is unreachable: no server\n" +
		"skip   asleep  machine   -              stopped; wake it with `cloud up asleep`\n" +
		"2 to prune; run again with --apply\n"
	if err != nil || out != want {
		t.Errorf("prune = %v\n%s\nwant\n%s", err, out, want)
	}
	if got := f.ops(); !slices.Equal(got, []string{"version", "scan"}) {
		t.Errorf("devbox ran %q", got)
	}
	slices.Sort(f.calls)
	if !slices.Equal(f.calls, []string{"states devbox-rex", "states old"}) {
		t.Errorf("rex ran %q", f.calls)
	}
}

func TestPruneApply(t *testing.T) {
	f := newFixture(t, devbox)
	f.sessions = []string{"session:s1"}
	f.states = []map[string]machine.Session{
		{"fix": {State: "idle", Worker: true}, "look": {State: "done", Worker: true}},
		{"fix": {State: "exited", Worker: true}, "look": {State: "done", Worker: true}},
	}
	f.write("scan", found(worktree, dirty, worker, mailbox))
	f.write("prune", found(worktree, worker, mailbox))
	out, err := f.prune("devbox", true)
	want := "prune  devbox  worktree  api.fix  its PR is merged\n" +
		"skip   devbox  worktree  api.wip  uncommitted changes\n" +
		"prune  devbox  worker    look     it reported over a day ago\n" +
		"prune  devbox  mailbox   gone     unchanged for 14 days\n" +
		"pruned 3\n"
	if err != nil || out != want {
		t.Errorf("prune = %v\n%s\nwant\n%s", err, out, want)
	}
	if got := f.ops(); !slices.Equal(got, []string{"version", "scan", "prune"}) {
		t.Errorf("devbox ran %q", got)
	}
	// Only what the scan marked prune, with Rex as it is now.
	var got machine.Sweep
	asked := machine.Sweep{
		Root:     "~/code",
		Sessions: map[string]machine.Session{"fix": {State: "exited", Worker: true}, "look": {State: "done", Worker: true}},
		Only:     []machine.Item{{Kind: "worktree", Repo: "api", Name: "fix"}, {Kind: "worker", Name: "look"}, {Kind: "mailbox", Name: "gone"}},
	}
	if err := json.Unmarshal([]byte(f.read("prune.in")), &got); err != nil || !reflect.DeepEqual(got, asked) {
		t.Errorf("prune was asked %s, %v", f.read("prune.in"), err)
	}
	calls := []string{"states devbox-rex", "states devbox-rex", "states devbox-rex", `kill devbox-rex ["session:s1"]`, `kill devbox-rex ["session:s1"]`}
	if !slices.Equal(f.calls, calls) {
		t.Errorf("rex ran %q", f.calls)
	}
}

func TestPruneKeepsSessions(t *testing.T) {
	for _, tt := range []struct {
		name, reply, line string
		triesToKill       bool
		arrange           func(f *fixture)
	}{
		{
			name:  "of what the machine kept",
			reply: found(`{"kind":"worktree","repo":"api","name":"fix","verdict":"skip","reason":"uncommitted changes","end_sessions":true}`),
			line:  "skip  devbox  worktree  api.fix  uncommitted changes",
		},
		{
			name:  "of a worker that woke",
			reply: found(worktree),
			line:  "skip  devbox  worktree  api.fix  its PR is merged; left its session: its worker is working",
			arrange: func(f *fixture) {
				idle := map[string]machine.Session{"fix": {State: "idle"}}
				f.states = []map[string]machine.Session{idle, idle, {"fix": {State: "working"}}}
			},
		},
		{
			name:        "that Rex won't end",
			reply:       found(worktree),
			line:        "skip  devbox  worktree  api.fix  its PR is merged; left its session: no such session",
			triesToKill: true,
			arrange:     func(f *fixture) { f.killErr = errors.New("no such session") },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, devbox)
			f.sessions = []string{"session:s1"}
			f.write("scan", found(worktree))
			f.write("prune", tt.reply)
			if tt.arrange != nil {
				tt.arrange(f)
			}
			out, err := f.prune("", true)
			if want := tt.line + "\npruned 0\n"; err != nil || out != want {
				t.Errorf("prune = %v\n%s\nwant\n%s", err, out, want)
			}
			kills := slices.DeleteFunc(slices.Clone(f.calls), func(c string) bool { return !strings.HasPrefix(c, "kill") })
			if (len(kills) != 0) != tt.triesToKill {
				t.Errorf("rex ran %q", f.calls)
			}
		})
	}
}

func TestPruneEndsOnlyWorkerSessions(t *testing.T) {
	f := newFixture(t, devbox)
	// Its worker window closed since the scan.
	f.sessions, f.plain = []string{"session:s1"}, true
	f.write("scan", found(worktree))
	f.write("prune", found(worktree))
	out, err := f.prune("", true)
	if want := "prune  devbox  worktree  api.fix  its PR is merged\npruned 1\n"; err != nil || out != want {
		t.Errorf("prune = %v\n%s", err, out)
	}
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "kill") }) {
		t.Errorf("rex ran %q", f.calls)
	}
}

func TestPruneApplyFails(t *testing.T) {
	f := newFixture(t, devbox)
	f.sessions = []string{"session:s1"}
	f.write("scan", found(worktree))
	out, err := f.prune("", true)
	want := "skip  devbox  worktree  api.fix  not confirmed removed; see the machine line\n" +
		"skip  devbox  machine   -        cairn __machine prune on devbox: cairn: disk full (exit status 1)\n" +
		"pruned 0\n"
	if err != nil || out != want {
		t.Errorf("prune = %v\n%s\nwant\n%s", err, out, want)
	}
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "kill") }) {
		t.Errorf("rex ran %q", f.calls)
	}
}

func TestPruneOneMachine(t *testing.T) {
	f := newFixture(t, machines)
	out, err := f.prune("asleep", true)
	if want := "skip  asleep  machine  -  stopped; wake it with `cloud up asleep`\npruned 0\n"; err != nil || out != want {
		t.Errorf("a stopped machine = %q, %v", out, err)
	}
	if out, err := f.prune("nowhere", false); err == nil || !strings.Contains(err.Error(), `no machine "nowhere"`) || out != "" {
		t.Errorf("an unknown machine = %q, %v", out, err)
	}
	if f.read("ssh.log") != "" {
		t.Errorf("reached %s", f.read("ssh.log"))
	}
}
