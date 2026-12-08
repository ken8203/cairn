package machine

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	merged = "2026-11-02T12:00:00Z"
	before = "2026-11-02T11:00:00Z"
	after  = "2026-11-02T13:00:00Z"
)

type pr struct {
	state, head string
	fork        bool
}

// ghPRs answers both `gh pr list --head` and the batched query, per branch.
type ghPRs struct {
	t   *testing.T
	dir string
}

func fakePRs(t *testing.T) ghPRs {
	t.Helper()
	dir := t.TempDir()
	gh := `#!/bin/sh
dir=${0%/*}
echo "$*" >> "$dir/log"
[ ! -f "$dir/down" ] || { echo 'could not reach GitHub' >&2; exit 1; }
[ ! -f "$dir/meanwhile" ] || . "$dir/meanwhile"
key() { printf %s "$1" | tr / _; }
if [ "$1" = pr ]; then
	cat "$dir/$6.$(key "$4")" 2>/dev/null || echo '[]'
	exit 0
fi
out=
for a; do
	case $a in h[0-9]*=*)
		name=${a%%=*}
		nodes=$(cat "$dir/nodes.$(key "${a#*=}")" 2>/dev/null)
		open=$(cat "$dir/open.$(key "${a#*=}")" 2>/dev/null)
		open=${open#[}
		out="$out${out:+,}\"$name\":{\"nodes\":[$nodes]},\"o${name#h}\":{\"nodes\":[${open%]}]}" ;;
	esac
done
echo "{\"data\":{\"repository\":{$out}}}"
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(gh), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return ghPRs{t, dir}
}

// set gives a branch its PRs, newest first. Those not open ended at `merged`.
func (g ghPRs) set(branch string, prs ...pr) {
	g.t.Helper()
	var list, open, nodes []string
	for _, p := range prs {
		ended := `"` + merged + `"`
		if p.state == "OPEN" {
			ended = "null"
		}
		nodes = append(nodes, fmt.Sprintf(`{"state":%q,"closedAt":%s,"headRefOid":%q,"isCrossRepository":%t}`, p.state, ended, p.head, p.fork))
		switch p.state {
		case "MERGED":
			list = append(list, fmt.Sprintf(`{"mergedAt":%s,"headRefOid":%q,"isCrossRepository":%t}`, ended, p.head, p.fork))
		case "OPEN":
			open = append(open, fmt.Sprintf(`{"isCrossRepository":%t}`, p.fork))
		}
	}
	key := strings.ReplaceAll(branch, "/", "_")
	g.write("merged."+key, "["+strings.Join(list, ",")+"]")
	g.write("open."+key, "["+strings.Join(open, ",")+"]")
	g.write("nodes."+key, strings.Join(nodes, ","))
}

func (g ghPRs) write(name, content string) {
	g.t.Helper()
	if err := os.WriteFile(filepath.Join(g.dir, name), []byte(content), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g ghPRs) log() string {
	b, _ := os.ReadFile(filepath.Join(g.dir, "log"))
	return string(b)
}

func lines(found []Finding) (out []string) {
	for _, f := range found {
		line := fmt.Sprintf("%s %s %s: %s", f.Verdict, f.Kind, f.Item, f.Reason)
		if f.EndSessions {
			line += " [end]"
		}
		out = append(out, line)
	}
	return out
}

// workers are sessions with a worker window, in the state given.
func workers(states map[string]string) map[string]Session {
	sessions := map[string]Session{}
	for label, state := range states {
		sessions[label] = Session{state, true}
	}
	return sessions
}

func scanned(t *testing.T, sessions map[string]Session) []Finding {
	t.Helper()
	var found []Finding
	if err := op("scan", Sweep{Root: "~/code", Sessions: sessions}, &found); err != nil {
		t.Fatal(err)
	}
	return found
}

func pruned(t *testing.T, sessions map[string]Session, chosen []Finding) []Finding {
	t.Helper()
	var only []Item
	for _, f := range chosen {
		if f.Verdict == Prune {
			only = append(only, f.Item)
		}
	}
	var found []Finding
	if err := op("prune", Sweep{"~/code", sessions, only}, &found); err != nil {
		t.Fatal(err)
	}
	return found
}

func want(t *testing.T, found []Finding, expected ...string) {
	t.Helper()
	if got := lines(found); !slices.Equal(got, expected) {
		t.Errorf("found\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(expected, "\n"))
	}
}

// work makes a task on a branch whose one commit was made at when, and pushed if asked.
func work(t *testing.T, clone, name, when string, push bool) (tip string) {
	t.Helper()
	task(t, clone, name, "feat/"+name)
	t.Setenv("GIT_COMMITTER_DATE", when)
	tip = commit(t, clone+"."+name, name)
	if push {
		run(t, clone+"."+name, "push", "-q", "origin", "HEAD:feat/"+name)
	}
	return tip
}

// loose makes a branch no worktree has, with one commit made at when, and pushed if asked.
func loose(t *testing.T, clone, name, when string, push bool) (tip string) {
	t.Helper()
	t.Setenv("GIT_COMMITTER_DATE", when)
	run(t, clone, "switch", "-q", "-c", name)
	tip = commit(t, clone, name)
	if push {
		run(t, clone, "push", "-q", "origin", "HEAD:"+name)
	}
	run(t, clone, "switch", "-q", "main")
	return tip
}

func writeFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func aged(t *testing.T, path string, d time.Duration) {
	t.Helper()
	then := time.Now().Add(-d)
	if err := filepath.WalkDir(path, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, then, then)
	}); err != nil {
		t.Fatal(err)
	}
}

func gone(path string) bool {
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

func TestPruneWorktree(t *testing.T) {
	const old = "0000000000000000000000000000000000000000"
	idle := workers(map[string]string{"fix": "idle"})
	for _, tt := range []struct {
		name     string
		prs      func(tip string) []pr
		when     string
		unpushed bool
		ghDown   bool
		arrange  func(t *testing.T, home, clone string)
		sessions map[string]Session
		want     string
	}{
		{name: "merged and clean", want: "prune worktree api.fix: its PR is merged"},
		{name: "merged, its worker idle", sessions: idle, want: "prune worktree api.fix: its PR is merged [end]"},
		{name: "merged, its worker exited", sessions: workers(map[string]string{"fix": "exited"}), want: "prune worktree api.fix: its PR is merged [end]"},
		{name: "a working worker", sessions: workers(map[string]string{"fix": "working"}), want: "skip worktree api.fix: its worker is working [end]"},
		{name: "a blocked worker", sessions: workers(map[string]string{"fix": "blocked"}), want: "skip worktree api.fix: its worker is blocked [end]"},
		{name: "a worker Rex can't tell of", sessions: workers(map[string]string{"fix": "unknown"}), want: "skip worktree api.fix: its worker is unknown [end]"},
		{name: "a session of your own by that name", sessions: map[string]Session{"fix": {State: "idle"}}, want: "prune worktree api.fix: its PR is merged"},
		{name: "an open PR", prs: func(tip string) []pr { return []pr{{state: "OPEN", head: tip}} }, want: "keep worktree api.fix: no merged PR"},
		{name: "no PR", prs: func(string) []pr { return nil }, want: "keep worktree api.fix: no merged PR"},
		{name: "another PR still open", prs: func(tip string) []pr { return []pr{{state: "MERGED", head: tip}, {state: "OPEN", head: tip}} }, want: "keep worktree api.fix: it has an open PR"},
		{name: "a fork's open PR beside the merged one", prs: func(tip string) []pr { return []pr{{state: "MERGED", head: tip}, {"OPEN", tip, true}} }, want: "prune worktree api.fix: its PR is merged"},
		{name: "a fork's PR from a branch of the same name", prs: func(tip string) []pr { return []pr{{"MERGED", tip, true}} }, want: "keep worktree api.fix: no merged PR"},
		{name: "a commit after the merge", when: after, want: "skip worktree api.fix: committed to since its PR merged"},
		{name: "a commit never pushed", unpushed: true, prs: func(string) []pr { return []pr{{state: "MERGED", head: old}} }, want: "skip worktree api.fix: it has commits that were never pushed"},
		{name: "gh failing", ghDown: true, want: "skip worktree api.fix: gh pr list: could not reach GitHub (exit status 1)"},
		{name: "uncommitted changes", arrange: func(t *testing.T, _, clone string) { writeFile(t, filepath.Join(clone+".fix", "draft"), "x") }, want: "skip worktree api.fix: uncommitted changes"},
		{name: "untracked files git is told to hide", arrange: func(t *testing.T, _, clone string) {
			run(t, clone, "config", "status.showUntrackedFiles", "no")
			writeFile(t, filepath.Join(clone+".fix", "draft"), "x")
		}, want: "skip worktree api.fix: uncommitted changes"},
		{name: "a record naming another branch", arrange: func(t *testing.T, home, clone string) {
			writeFile(t, filepath.Join(home, "code", "delegate", "fix", ".task.json"), `{"clone":"`+clone+`","branch":"main"}`)
		}, want: "skip worktree api.fix: the task's record names main"},
		{name: "a locked worktree", arrange: func(t *testing.T, _, clone string) { run(t, clone, "worktree", "lock", clone+".fix") }, want: "skip worktree api.fix: the worktree is locked"},
		{name: "no branch", arrange: func(t *testing.T, _, clone string) { run(t, clone+".fix", "switch", "-q", "--detach") }, want: "keep worktree api.fix: on no branch"},
		{name: "no record", arrange: func(t *testing.T, home, _ string) {
			if err := os.RemoveAll(filepath.Join(home, "code", "delegate")); err != nil {
				t.Fatal(err)
			}
		}, sessions: idle, want: "prune worktree api.fix: its PR is merged"},
		{name: "deleted by hand", arrange: func(t *testing.T, _, clone string) {
			if err := os.RemoveAll(clone + ".fix"); err != nil {
				t.Fatal(err)
			}
		}, want: "prune worktree api.fix: its PR is merged"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home, clone, _ := clones(t)
			gh := fakePRs(t)
			tip := work(t, clone, "fix", cmp.Or(tt.when, before), !tt.unpushed)
			prs := []pr{{state: "MERGED", head: tip}}
			if tt.prs != nil {
				prs = tt.prs(tip)
			}
			gh.set("feat/fix", prs...)
			if tt.ghDown {
				gh.write("down", "")
			}
			if tt.arrange != nil {
				tt.arrange(t, home, clone)
			}
			found := scanned(t, tt.sessions)
			// The loose branch rule is not this test's.
			found = slices.DeleteFunc(found, func(f Finding) bool { return f.Kind == BranchItem })
			want(t, found, tt.want)

			refs := branches(t, clone)
			if !slices.Contains(refs, "refs/delegate/fix") {
				t.Errorf("a scan changed refs: %q", refs)
			}
			applied := pruned(t, tt.sessions, found)
			if !strings.HasPrefix(tt.want, "prune") {
				if got := branches(t, clone); len(applied) != 0 || !slices.Equal(got, refs) {
					t.Errorf("pruned %q, refs %q", lines(applied), got)
				}
				return
			}
			want(t, applied, tt.want)
			if !gone(clone + ".fix") {
				t.Error("the worktree is still there")
			}
			if got := branches(t, clone); !slices.Equal(got, []string{"refs/heads/main"}) {
				t.Errorf("refs left: %q", got)
			}
			if box := filepath.Join(home, "code", "delegate", "fix"); !gone(box) && !retired(box) {
				t.Error("the task still holds its name")
			}
		})
	}
}

func TestPruneOnlyTaskWorktrees(t *testing.T) {
	home, clone, _ := clones(t)
	gh := fakePRs(t)
	tip := work(t, clone, "fix", before, true)
	run(t, clone, "worktree", "remove", clone+".fix")
	// A new task can reuse the branch name of a merged one before anything is committed.
	run(t, clone, "branch", "-q", "-D", "feat/fix")
	task(t, clone, "again", "feat/fix")
	gh.set("feat/fix", pr{state: "MERGED", head: tip})
	for _, at := range []string{filepath.Join(home, "elsewhere", "api.out"), filepath.Join(home, "code", "scratch")} {
		name := filepath.Base(at)
		run(t, clone, "worktree", "add", "-q", "-b", name, at)
		gh.set(name, pr{state: "MERGED", head: run(t, at, "rev-parse", "HEAD")})
	}
	want(t, scanned(t, nil), "keep worktree api.again: nothing committed on feat/fix")
}

func TestPruneKeepsTheDefaultBranch(t *testing.T) {
	_, clone, _ := clones(t)
	gh := fakePRs(t)
	run(t, clone, "switch", "-q", "-c", "wip")
	run(t, clone, "worktree", "add", "-q", clone+".release", "main")
	t.Setenv("GIT_COMMITTER_DATE", before)
	tip := commit(t, clone+".release", "release")
	run(t, clone+".release", "push", "-q", "origin", "HEAD:main")
	gh.set("main", pr{state: "MERGED", head: tip})
	want(t, scanned(t, nil), "keep worktree api.release: on the default branch")
}

func TestPruneLeavesAnotherReposTaskRunning(t *testing.T) {
	home, clone, _ := clones(t)
	gh := fakePRs(t)
	gh.set("feat/fix", pr{state: "MERGED", head: work(t, clone, "fix", before, true)})
	web := filepath.Join(home, "code", "web")
	run(t, home, "clone", "-q", filepath.Join(home, "origin.git"), web)
	run(t, web, "worktree", "add", "-q", "-b", "feat/fix", web+".fix", "origin/feat/fix")
	t.Setenv("GIT_COMMITTER_DATE", after)
	commit(t, clone+".fix", "still going")

	sessions := workers(map[string]string{"fix": "idle"})
	found := scanned(t, sessions)
	want(t, found,
		"skip worktree api.fix: committed to since its PR merged [end]",
		"prune worktree web.fix: its PR is merged",
	)
	want(t, pruned(t, sessions, found), "prune worktree web.fix: its PR is merged")
	if retired(filepath.Join(home, "code", "delegate", "fix")) {
		t.Error("another repo's worktree took the task with it")
	}
}

func TestPruneCloneLinkedBesideItself(t *testing.T) {
	home, clone, _ := clones(t)
	gh := fakePRs(t)
	gh.set("feat/fix", pr{state: "MERGED", head: work(t, clone, "fix", before, true)})
	// "a" is read before "api".
	if err := os.Symlink("api", filepath.Join(home, "code", "a")); err != nil {
		t.Fatal(err)
	}
	want(t, scanned(t, nil), "prune worktree api.fix: its PR is merged")
}

func TestPruneWorkers(t *testing.T) {
	home, clone, _ := clones(t)
	fakePRs(t)
	box := func(name string) string { return filepath.Join(home, "code", "delegate", name) }
	report := func(name string, age time.Duration) {
		writeFile(t, filepath.Join(box(name), "REPORT.md"), "done\n")
		aged(t, box(name), age)
	}
	for _, name := range []string{"done", "fresh", "silent", "busy", "tidied", "asking", "branch", "mine"} {
		branch := ""
		if name == "branch" {
			branch = "feat/branch"
		}
		task(t, clone, name, branch)
		if name != "silent" {
			report(name, 25*time.Hour)
		}
	}
	report("fresh", 23*time.Hour)
	// Given a review since it last reported.
	task(t, clone, "followed", "")
	report("followed", 25*time.Hour)
	writeFile(t, filepath.Join(box("followed"), "review-1.md"), "again\n")
	cleaned(t, "tidied")
	cleaned(t, "asking")
	sessions := workers(map[string]string{"done": "done", "followed": "idle", "fresh": "idle", "silent": "idle", "busy": "working", "tidied": "idle", "asking": "blocked", "branch": "idle", "my-shell": "idle", "Not A Task": "idle"})
	// A task's name on a session of your own.
	sessions["mine"] = Session{State: "idle"}

	found := scanned(t, sessions)
	want(t, found,
		"keep worktree api.branch: nothing committed on feat/branch [end]",
		"skip worker asking: its worker is blocked [end]",
		"skip worker busy: its worker is working [end]",
		"prune worker done: it reported over a day ago [end]",
		"keep worker followed: its mailbox changed less than a day ago [end]",
		"keep worker fresh: its report is less than a day old [end]",
		"keep worker silent: no report [end]",
		"prune worker tidied: its task is already cleaned [end]",
	)
	want(t, pruned(t, sessions, found),
		"prune worker done: it reported over a day ago [end]",
		"prune worker tidied: its task is already cleaned [end]",
	)
	if gone(filepath.Join(box("done"), "REPORT.md")) || !retired(box("done")) {
		t.Error("done: want its report kept and its name free")
	}
	if retired(box("fresh")) {
		t.Error("a task that stays lost its name")
	}
}

func TestPruneMailboxes(t *testing.T) {
	home, clone, _ := clones(t)
	fakePRs(t)
	box := func(name string) string { return filepath.Join(home, "code", "delegate", name) }
	const stale = 15 * 24 * time.Hour
	for _, name := range []string{"old", "tidied", "again", "live", "wt", "recent", "nested", "elsewhere"} {
		branch := ""
		if name == "wt" {
			branch = "feat/wt"
		}
		task(t, clone, name, branch)
	}
	cleaned(t, "tidied")
	cleaned(t, "again")
	task(t, "", "again", "")
	outside := filepath.Join(home, "other", "api")
	writeFile(t, filepath.Join(box("elsewhere"), ".task.json"), `{"clone":"`+outside+`","branch":"feat/x"}`)
	writeFile(t, filepath.Join(outside+".elsewhere", ".git"), "gitdir: x\n")
	// Folders cairn didn't make, such as notes several tasks share.
	writeFile(t, filepath.Join(box("project"), "common.md"), "shared\n")
	writeFile(t, filepath.Join(box("old.backup"), ".task.json"), "{}")
	writeFile(t, filepath.Join(box("nested"), "notes", "today.md"), "x")
	aged(t, filepath.Join(home, "code", "delegate"), stale)
	aged(t, box("recent"), 13*24*time.Hour)
	aged(t, filepath.Join(box("nested"), "notes", "today.md"), time.Hour)
	archived, _ := filepath.Glob(box("again") + ".*")
	if len(archived) != 1 {
		t.Fatalf("archived: %q", archived)
	}
	name := filepath.Base(archived[0])
	sessions := map[string]Session{"live": {State: "exited"}}

	found := scanned(t, sessions)
	found = slices.DeleteFunc(found, func(f Finding) bool { return f.Kind != MailboxItem })
	want(t, found,
		"prune mailbox again: unchanged for 14 days",
		"prune mailbox "+name+": unchanged for 14 days",
		"prune mailbox old: unchanged for 14 days",
		"prune mailbox tidied: unchanged for 14 days",
	)
	// Touched after the scan.
	writeFile(t, filepath.Join(box("tidied"), "review-1.md"), "one more thing\n")
	want(t, pruned(t, sessions, found),
		"prune mailbox again: unchanged for 14 days",
		"prune mailbox "+name+": unchanged for 14 days",
		"prune mailbox old: unchanged for 14 days",
		"skip mailbox tidied: changed since the scan",
	)
	left, _ := filepath.Glob(filepath.Join(home, "code", "delegate", "*"))
	for i := range left {
		left[i] = filepath.Base(left[i])
	}
	if got := []string{"elsewhere", "live", "nested", "old.backup", "project", "recent", "tidied", "wt"}; !slices.Equal(left, got) {
		t.Errorf("mailboxes left: %q", left)
	}
}

func TestPruneBranches(t *testing.T) {
	home, clone, _ := clones(t)
	gh := fakePRs(t)
	const other = "0000000000000000000000000000000000000000"
	one := func(state string) func(string) []pr {
		return func(tip string) []pr { return []pr{{state: state, head: tip}} }
	}
	rewritten := func(string) []pr { return []pr{{state: "MERGED", head: other}} }
	for _, b := range []struct {
		name, when string
		push       bool
		prs        func(tip string) []pr
	}{
		{"done", before, true, one("MERGED")},
		{"dropped", before, false, one("CLOSED")},
		{"rewritten", before, true, rewritten},
		{"unpushed", before, false, rewritten},
		{"later", after, true, one("MERGED")},
		{"open", before, true, one("OPEN")},
		{"reopened", before, true, func(tip string) []pr { return []pr{{state: "OPEN", head: tip}, {state: "CLOSED", head: tip}} }},
		{"superseded", before, true, func(tip string) []pr { return []pr{{state: "CLOSED", head: tip}, {state: "OPEN", head: tip}} }},
		{"untracked", before, true, func(string) []pr { return nil }},
		{"forked", before, true, func(tip string) []pr { return []pr{{"MERGED", tip, true}} }},
		{"both", before, true, func(tip string) []pr { return []pr{{"OPEN", other, true}, {state: "MERGED", head: tip}} }},
		{"used", before, true, one("MERGED")},
	} {
		gh.set("feat/"+b.name, b.prs(loose(t, clone, "feat/"+b.name, b.when, b.push))...)
	}
	run(t, clone, "worktree", "add", "-q", filepath.Join(home, "elsewhere"), "feat/used")
	// The default branch stays even while the clone is on another.
	run(t, clone, "switch", "-q", "-c", "wip")
	gh.set("main", pr{state: "MERGED", head: run(t, clone, "rev-parse", "main")})
	// A clone with no origin has no GitHub to ask.
	local := filepath.Join(home, "code", "local")
	run(t, home, "init", "-q", "-b", "main", local)
	commit(t, local, "one")
	run(t, local, "branch", "scratch")

	found := scanned(t, nil)
	want(t, found,
		"prune branch api:feat/both: its PR is merged",
		"prune branch api:feat/done: its PR is merged",
		"prune branch api:feat/dropped: its PR is closed",
		"skip branch api:feat/later: committed to since its PR merged",
		"prune branch api:feat/rewritten: its PR is merged",
		"skip branch api:feat/unpushed: it has commits that were never pushed",
	)
	if got := strings.Count(gh.log(), "api graphql"); got != 1 {
		t.Errorf("asked %d times:\n%s", got, gh.log())
	}
	// Committed to after the scan.
	t.Setenv("GIT_COMMITTER_DATE", after)
	run(t, clone, "switch", "-q", "feat/done")
	commit(t, clone, "more")
	run(t, clone, "switch", "-q", "wip")
	want(t, pruned(t, nil, found),
		"prune branch api:feat/both: its PR is merged",
		"skip branch api:feat/done: committed to since its PR merged",
		"prune branch api:feat/dropped: its PR is closed",
		"prune branch api:feat/rewritten: its PR is merged",
	)
	got := branches(t, clone)
	for _, name := range []string{"both", "dropped", "rewritten"} {
		if slices.Contains(got, "refs/heads/feat/"+name) {
			t.Errorf("feat/%s is still there", name)
		}
	}
	for _, name := range []string{"done", "later", "unpushed", "open", "reopened", "superseded", "untracked", "forked", "used"} {
		if !slices.Contains(got, "refs/heads/feat/"+name) {
			t.Errorf("feat/%s is gone", name)
		}
	}

	// Without origin/HEAD to name the default, the usual names stay.
	run(t, clone, "remote", "set-head", "origin", "-d")
	run(t, clone, "branch", "master", "main")
	gh.set("master", pr{state: "MERGED", head: run(t, clone, "rev-parse", "main")})
	for _, f := range scanned(t, nil) {
		if f.Name == "main" || f.Name == "master" {
			t.Errorf("found %q", lines([]Finding{f}))
		}
	}

	gh.write("down", "")
	for _, f := range scanned(t, nil) {
		if f.Verdict != Skip || !strings.HasPrefix(f.Reason, "gh api graphql: could not reach GitHub") {
			t.Errorf("without GitHub: %q", lines([]Finding{f}))
		}
	}
}

func TestPruneBranchesInBatches(t *testing.T) {
	_, clone, _ := clones(t)
	gh := fakePRs(t)
	t.Setenv("GIT_COMMITTER_DATE", before)
	tip := commit(t, clone, "old")
	for i := range branchBatch + 1 {
		run(t, clone, "branch", fmt.Sprintf("b%02d", i))
	}
	// A name git allows, which must reach GitHub as a name.
	run(t, clone, "branch", `x"{y}`)
	gh.set("b50", pr{state: "CLOSED", head: tip})
	want(t, scanned(t, nil), "prune branch api:b50: its PR is closed")
	log := gh.log()
	if got := strings.Count(log, "api graphql"); got != 2 {
		t.Errorf("asked %d times", got)
	}
	if !strings.Contains(log, "-F owner={owner} -F repo={repo} -f h0=b00 -f h1=b01") || !strings.Contains(log, `h1=x"{y}`) {
		t.Errorf("gh ran %s", log)
	}
}

func TestPruneRefs(t *testing.T) {
	_, clone, _ := clones(t)
	fakePRs(t)
	run(t, clone, "update-ref", "refs/delegate/orphan", "HEAD")
	run(t, clone, "update-ref", "refs/delegate/kept-box", "HEAD")
	task(t, "", "kept-box", "")
	run(t, clone, "worktree", "add", "-q", "--detach", clone+".kept-wt")
	run(t, clone, "update-ref", "refs/delegate/kept-wt", "HEAD")
	for _, name := range []string{"orphan", "kept-box", "kept-wt"} {
		aged(t, filepath.Join(clone, ".git", "refs", "delegate", name), 2*time.Hour)
	}
	// A start that has set its base and not yet made its mailbox.
	run(t, clone, "update-ref", "refs/delegate/starting", "HEAD")

	found := slices.DeleteFunc(scanned(t, nil), func(f Finding) bool { return f.Kind != RefItem })
	want(t, found, "prune ref api:refs/delegate/orphan: no worktree and no mailbox")
	want(t, pruned(t, nil, found), "prune ref api:refs/delegate/orphan: no worktree and no mailbox")
	left := []string{"refs/delegate/kept-box", "refs/delegate/kept-wt", "refs/delegate/starting", "refs/heads/main"}
	if got := branches(t, clone); !slices.Equal(got, left) {
		t.Errorf("refs left: %q", got)
	}
}

func TestPruneRechecks(t *testing.T) {
	_, clone, _ := clones(t)
	gh := fakePRs(t)
	for _, name := range []string{"dirtied", "woke"} {
		gh.set("feat/"+name, pr{state: "MERGED", head: work(t, clone, name, before, true)})
	}
	sessions := workers(map[string]string{"dirtied": "idle", "woke": "idle"})
	found := scanned(t, sessions)
	want(t, found,
		"prune worktree api.dirtied: its PR is merged [end]",
		"prune worktree api.woke: its PR is merged [end]",
	)
	writeFile(t, filepath.Join(clone+".dirtied", "draft"), "x")
	sessions["woke"] = Session{"working", true}
	want(t, pruned(t, sessions, found),
		"skip worktree api.dirtied: uncommitted changes [end]",
		"skip worktree api.woke: its worker is working [end]",
	)
	for _, name := range []string{"dirtied", "woke"} {
		if gone(clone + "." + name) {
			t.Errorf("%s is gone", name)
		}
	}
}

func TestPruneKeepsWhatMovedWhileJudged(t *testing.T) {
	_, clone, _ := clones(t)
	gh := fakePRs(t)
	gh.set("feat/late", pr{state: "MERGED", head: work(t, clone, "late", before, true)})
	gh.set("feat/loose", pr{state: "CLOSED", head: loose(t, clone, "feat/loose", before, true)})
	found := scanned(t, nil)
	want(t, found, "prune worktree api.late: its PR is merged", "prune branch api:feat/loose: its PR is closed")

	// Commits that land while GitHub is being asked.
	gh.write("meanwhile", `
git() { command git -c user.name=t -c user.email=t@example.invalid -C '`+clone+`' "$@"; }
if [ "$1" = pr ]; then
	git -C '`+clone+`.late' commit -q --allow-empty -m meanwhile
else
	git update-ref refs/heads/feat/loose "$(git commit-tree -m meanwhile -p feat/loose 'feat/loose^{tree}')"
fi
`)
	want(t, pruned(t, nil, found),
		"skip worktree api.late: changed since the scan",
		"skip branch api:feat/loose: changed since the scan",
	)
	refs := branches(t, clone)
	if gone(clone+".late") || !slices.Contains(refs, "refs/heads/feat/late") || !slices.Contains(refs, "refs/heads/feat/loose") {
		t.Errorf("lost something: %q", refs)
	}
}

func TestPruneOutOfTime(t *testing.T) {
	_, clone, _ := clones(t)
	gh := fakePRs(t)
	gh.set("feat/fix", pr{state: "MERGED", head: work(t, clone, "fix", before, true)})
	loose(t, clone, "feat/loose", before, true)
	run(t, clone, "update-ref", "refs/delegate/orphan", "HEAD")
	aged(t, filepath.Join(clone, ".git", "refs", "delegate", "orphan"), 2*time.Hour)
	found, err := sweep(Sweep{Root: "~/code", Only: []Item{{RefItem, "api", "orphan"}, {WorktreeItem, "api", "fix"}, {BranchItem, "api", "feat/loose"}}}, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	want(t, found,
		"skip worktree api.fix: "+outOfTime,
		"skip branch api:feat/loose: "+outOfTime,
		"skip ref api:refs/delegate/orphan: "+outOfTime,
	)
	if gh.log() != "" || gone(clone+".fix") {
		t.Errorf("worked past the deadline: %s", gh.log())
	}
}

func TestPruneNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	want(t, scanned(t, workers(map[string]string{"fix": "idle"})))
	writeFile(t, filepath.Join(home, "code", "broken", ".git", "HEAD"), "not a repository\n")
	found := scanned(t, nil)
	if len(found) != 1 || found[0].Verdict != Skip || found[0].Item != (Item{Kind: RepoItem, Name: "broken"}) {
		t.Errorf("a clone git can't read: %q", lines(found))
	}
}
