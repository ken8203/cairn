package machine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// task makes what `start` leaves on a machine: the base ref, the mailbox and, for a
// branch, its worktree.
func task(t *testing.T, clone, name, branch string) {
	t.Helper()
	if branch != "" {
		run(t, clone, "update-ref", "refs/delegate/"+name, "HEAD")
	}
	record := Record{Clone: clone, Branch: branch, Kind: "codex"}
	if err := op("mailbox", Box{Root: "~/code", Task: name, Record: record}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
}

func cleaned(t *testing.T, name string) []string {
	t.Helper()
	var r removal
	if err := op("clean", taskAt{"~/code", name}, &r); err != nil {
		t.Fatal(err)
	}
	return r.Did
}

// fakeGH lists the merged PRs it is given with prs, and fails without being given any.
func fakeGH(t *testing.T) (prs func(string), log func() string) {
	t.Helper()
	dir := t.TempDir()
	gh := `#!/bin/sh
dir=${0%/*}
echo "${PWD##*/} $*" >> "$dir/log"
[ -f "$dir/prs" ] || { echo 'could not reach GitHub' >&2; exit 1; }
cat "$dir/prs"
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(gh), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	prs = func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "prs"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	log = func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "log"))
		return string(b)
	}
	return prs, log
}

func branches(t *testing.T, clone string) []string {
	t.Helper()
	return strings.Fields(run(t, clone, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/delegate"))
}

func TestCleanBranch(t *testing.T) {
	// HEAD stands for the branch's tip.
	pr := func(fork, head string) string {
		return `[{"mergedAt":"2026-11-02T12:00:00Z","isCrossRepository":` + fork + `,"headRefOid":"` + head + `"}]`
	}
	const own, rewritten, before, after = "false", "0000000000000000000000000000000000000000", "2026-11-02T11:00:00Z", "2026-11-02T13:00:00Z"
	for _, tt := range []struct {
		name, prs, committed string
		pushed               bool
		want                 string
	}{
		{"a merged PR with this head", pr(own, "HEAD"), before, false, "deleted the branch feat/fix"},
		{"a merged PR rewritten after the push", pr(own, rewritten), before, true, "deleted the branch feat/fix"},
		{"a commit that was never pushed", pr(own, rewritten), before, false, "kept the branch feat/fix: it has commits that were never pushed"},
		{"an open PR", `[]`, before, true, "kept the branch feat/fix: no merged PR"},
		{"a commit after the merge", pr(own, "HEAD"), after, true, "kept the branch feat/fix: committed to since its PR merged"},
		{"a fork's PR from a branch of the same name", pr("true", "HEAD"), before, true, "kept the branch feat/fix: no merged PR"},
		{"gh failing", "", before, true, "kept the branch feat/fix: gh pr list: could not reach GitHub (exit status 1)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home, clone, _ := clones(t)
			prs, log := fakeGH(t)
			task(t, clone, "fix", "feat/fix")
			t.Setenv("GIT_COMMITTER_DATE", tt.committed)
			tip := commit(t, clone+".fix", "work")
			if tt.pushed {
				run(t, clone+".fix", "push", "-q", "origin", "HEAD:feat/fix")
			}
			if tt.prs != "" {
				prs(strings.ReplaceAll(tt.prs, "HEAD", tip))
			}

			box := filepath.Join(home, "code", "delegate", "fix")
			want := []string{"removed the worktree " + clone + ".fix", tt.want, "removed refs/delegate/fix", "kept the mailbox " + box}
			if got := cleaned(t, "fix"); !slices.Equal(got, want) {
				t.Errorf("clean did %q", got)
			}
			left := []string{"refs/heads/main"}
			if !strings.HasPrefix(tt.want, "deleted") {
				left = []string{"refs/heads/feat/fix", "refs/heads/main"}
			}
			if got := branches(t, clone); !slices.Equal(got, left) {
				t.Errorf("refs left: %q", got)
			}
			if _, err := os.Stat(clone + ".fix"); !os.IsNotExist(err) {
				t.Errorf("the worktree is still there: %v", err)
			}
			if _, err := os.Stat(filepath.Join(box, ".task.json")); err != nil {
				t.Errorf("the mailbox lost its record: %v", err)
			}
			if got := log(); !strings.HasPrefix(got, "api pr list --head feat/fix --state merged") {
				t.Errorf("gh ran %q", got)
			}
			// A second run finds nothing left to do.
			want = []string{"no worktree " + clone + ".fix", "no refs/delegate/fix", "kept the mailbox " + box}
			if got := cleaned(t, "fix"); !slices.Equal(got, want) {
				t.Errorf("a second clean did %q", got)
			}
		})
	}
}

func TestCleanUntouchedBranch(t *testing.T) {
	_, clone, _ := clones(t)
	_, log := fakeGH(t)
	task(t, clone, "fix", "feat/fix")
	want := []string{"removed the worktree " + clone + ".fix", "deleted the branch feat/fix", "removed refs/delegate/fix"}
	if got := cleaned(t, "fix"); !slices.Equal(got[:len(got)-1], want) {
		t.Errorf("clean did %q", got)
	}
	if got := branches(t, clone); slices.Contains(got, "refs/heads/feat/fix") {
		t.Errorf("branches: %q", got)
	}
	if got := log(); got != "" {
		t.Errorf("asked GitHub about a branch with nothing on it: %q", got)
	}
}

func TestCleanWorktree(t *testing.T) {
	t.Run("keeps a detached one with commits no ref has", func(t *testing.T) {
		_, clone, _ := clones(t)
		prs, _ := fakeGH(t)
		prs(`[]`)
		task(t, clone, "fix", "feat/fix")
		run(t, clone+".fix", "switch", "-q", "--detach")
		tip := commit(t, clone+".fix", "only HEAD has this")
		err := op("clean", taskAt{"~/code", "fix"}, &removal{})
		if err == nil || !strings.Contains(err.Error(), "is on no branch, with commits no ref has") {
			t.Fatalf("clean: %v", err)
		}
		run(t, clone+".fix", "branch", "kept", tip)
		if got := cleaned(t, "fix"); !slices.Contains(got, "no branch: the worktree was on none") {
			t.Errorf("clean did %q", got)
		}
		if got := run(t, clone, "rev-parse", "kept"); got != tip {
			t.Errorf("kept is at %s", got)
		}
	})
	t.Run("keeps one with uncommitted work, and its branch", func(t *testing.T) {
		_, clone, _ := clones(t)
		prs, _ := fakeGH(t)
		prs(`[]`)
		task(t, clone, "fix", "feat/fix")
		if err := os.WriteFile(filepath.Join(clone+".fix", "draft"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := op("clean", taskAt{"~/code", "fix"}, &removal{})
		if err == nil || !strings.Contains(err.Error(), "contains modified or untracked files") {
			t.Errorf("clean: %v", err)
		}
		want := []string{"refs/delegate/fix", "refs/heads/feat/fix", "refs/heads/main"}
		if got := branches(t, clone); !slices.Equal(got, want) {
			t.Errorf("refs left: %q", got)
		}
	})
	t.Run("keeps untracked files git is told to hide", func(t *testing.T) {
		_, clone, _ := clones(t)
		prs, _ := fakeGH(t)
		prs(`[]`)
		task(t, clone, "fix", "feat/fix")
		run(t, clone, "config", "status.showUntrackedFiles", "no")
		draft := filepath.Join(clone+".fix", "draft")
		if err := os.WriteFile(draft, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := op("clean", taskAt{"~/code", "fix"}, &removal{})
		if err == nil || !strings.HasPrefix(err.Error(), "git worktree in ") || !strings.Contains(err.Error(), "contains modified or untracked files") {
			t.Errorf("clean: %v", err)
		}
		if _, err := os.Stat(draft); err != nil {
			t.Errorf("the file is gone: %v", err)
		}
	})
	t.Run("keeps a branch the record doesn't name", func(t *testing.T) {
		home, clone, _ := clones(t)
		_, log := fakeGH(t)
		task(t, clone, "fix", "feat/fix")
		// The worker can write its record.
		record := `{"clone":"` + clone + `","branch":"main"}`
		if err := os.WriteFile(filepath.Join(home, "code", "delegate", "fix", ".task.json"), []byte(record), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := cleaned(t, "fix"); !slices.Contains(got, "kept the branch feat/fix: the task's record names main") {
			t.Errorf("clean did %q", got)
		}
		if got := branches(t, clone); !slices.Equal(got, []string{"refs/heads/feat/fix", "refs/heads/main"}) {
			t.Errorf("refs left: %q", got)
		}
		if log() != "" {
			t.Errorf("gh ran %q", log())
		}
	})
	t.Run("removes one deleted by hand", func(t *testing.T) {
		_, clone, _ := clones(t)
		prs, _ := fakeGH(t)
		prs(`[]`)
		task(t, clone, "fix", "feat/fix")
		if err := os.RemoveAll(clone + ".fix"); err != nil {
			t.Fatal(err)
		}
		if got := cleaned(t, "fix"); !slices.Contains(got, "removed the worktree "+clone+".fix") {
			t.Errorf("clean did %q", got)
		}
		if got := run(t, clone, "worktree", "list"); strings.Contains(got, ".fix") {
			t.Errorf("worktrees: %s", got)
		}
	})
	t.Run("finds one through a linked folder", func(t *testing.T) {
		home, clone, _ := clones(t)
		prs, _ := fakeGH(t)
		prs(`[]`)
		if err := os.Symlink(filepath.Join(home, "code"), filepath.Join(home, "linked")); err != nil {
			t.Fatal(err)
		}
		task(t, filepath.Join(home, "linked", "api"), "fix", "feat/fix")
		cleaned(t, "fix")
		if _, err := os.Stat(clone + ".fix"); !os.IsNotExist(err) {
			t.Errorf("the worktree is still there: %v", err)
		}
	})
}

func TestCleanNothing(t *testing.T) {
	home, clone, _ := clones(t)
	_, log := fakeGH(t)
	mailbox := func(name string) string { return filepath.Join(home, "code", "delegate", name) }

	if got := cleaned(t, "never"); !slices.Equal(got, []string{"no mailbox " + mailbox("never")}) {
		t.Errorf("clean of no task did %q", got)
	}
	task(t, "", "research", "")
	want := []string{"no worktree: the task has no branch", "kept the mailbox " + mailbox("research")}
	if got := cleaned(t, "research"); !slices.Equal(got, want) {
		t.Errorf("clean of research did %q", got)
	}
	task(t, clone, "moved", "feat/moved")
	if err := os.Rename(clone, clone+"-elsewhere"); err != nil {
		t.Fatal(err)
	}
	if got := cleaned(t, "moved"); !slices.Contains(got, "no worktree: no main clone at "+clone) {
		t.Errorf("clean without its clone did %q", got)
	}
	if log() != "" {
		t.Errorf("gh ran %q", log())
	}
}

func TestCleanFreesTheName(t *testing.T) {
	home, clone, _ := clones(t)
	prs, _ := fakeGH(t)
	prs(`[]`)
	box := filepath.Join(home, "code", "delegate", "fix")
	plan := Plan{Root: "~/code", Task: "fix", Repo: "api"}
	task(t, clone, "fix", "feat/fix")
	if err := os.WriteFile(filepath.Join(box, "REPORT.md"), []byte("first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := op("prepare", plan, &Places{}); err == nil {
		t.Error("prepare took the name of a task nobody cleaned")
	}

	cleaned(t, "fix")
	if err := op("prepare", plan, &Places{}); err != nil {
		t.Fatalf("prepare after clean: %v", err)
	}
	task(t, clone, "fix", "feat/again")
	if _, err := os.Stat(filepath.Join(box, "REPORT.md")); !os.IsNotExist(err) {
		t.Errorf("the new task has the old report: %v", err)
	}
	if err := op("prepare", plan, &Places{}); err == nil {
		t.Error("prepare took the name of the new task")
	}
	old, _ := filepath.Glob(box + ".*/REPORT.md")
	if len(old) != 1 {
		t.Fatalf("the old mailbox is gone: %q", old)
	}
	if b, _ := os.ReadFile(old[0]); string(b) != "first\n" {
		t.Errorf("old report = %q", b)
	}
}

func TestCollect(t *testing.T) {
	home, _, _ := clones(t)
	box := filepath.Join(home, "code", "delegate", "fix")
	fails := func(why string) {
		t.Helper()
		if err := op("collect", taskAt{"~/code", "fix"}, &Mail{}); err == nil || err.Error() != why {
			t.Errorf("collect: %v, want %s", err, why)
		}
	}

	fails("no REPORT.md in " + box)
	task(t, "", "fix", "")
	fails("no REPORT.md in " + box)

	if err := os.WriteFile(filepath.Join(box, "REPORT.md"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var mail Mail
	if err := op("collect", taskAt{"~/code", "fix"}, &mail); err != nil {
		t.Fatal(err)
	}
	if string(mail.Report) != "done\n" || !strings.Contains(string(mail.Record), `"kind":"codex"`) {
		t.Errorf("mail = %q, %q", mail.Report, mail.Record)
	}

	// A link out of the mailbox could send home any file of the machine.
	if err := os.Remove(filepath.Join(box, "REPORT.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "author", ".git", "config"), filepath.Join(box, "REPORT.md")); err != nil {
		t.Fatal(err)
	}
	if err := op("collect", taskAt{"~/code", "fix"}, &Mail{}); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Errorf("collect of a linked report: %v", err)
	}
}

func TestHasTask(t *testing.T) {
	home, clone, _ := clones(t)
	fakeGH(t)
	asked := func() (p presence) {
		t.Helper()
		if err := op("has", taskAt{"~/code", "fix"}, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got := asked(); got != (presence{}) {
		t.Errorf("a task before its mailbox: %+v", got)
	}
	record := Record{Clone: clone, Kind: "codex", Trail: "chain"}
	if err := op("mailbox", Box{Root: "~/code", Task: "fix", Record: record}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if got := asked(); got != (presence{Task: true, Trail: "chain"}) {
		t.Errorf("with its mailbox under %s: %+v", home, got)
	}
	cleaned(t, "fix")
	// A second clean still has to know whose it was.
	if got := asked(); got != (presence{Trail: "chain"}) {
		t.Errorf("a cleaned task: %+v", got)
	}
	file := filepath.Join(home, "code", "delegate", "fix", ".task.json")
	// An older cairn wrote no trail.
	writeFile(t, file, `{"repo":""}`)
	if got := asked(); got.Trail != "" {
		t.Errorf("a record without a trail: %+v", got)
	}
	writeFile(t, file, `{`)
	if err := op("has", taskAt{"~/code", "fix"}, &presence{}); err == nil || !strings.HasPrefix(err.Error(), file+": ") {
		t.Errorf("a record nobody can read: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if got := asked(); got != (presence{}) {
		t.Errorf("a mailbox without a record: %+v", got)
	}
}

func TestKeepsAHalfMadeTask(t *testing.T) {
	_, clone, _ := clones(t)
	fakeGH(t)
	base := run(t, clone, "rev-parse", "HEAD")
	run(t, clone, "update-ref", baseRef("fix"), base)
	hook := filepath.Join(clone, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'git-lfs: not found' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	box := Box{Root: "~/code", Task: "fix", Record: Record{Clone: clone, Branch: "feat/fix", Base: base}}
	err := op("mailbox", box, &struct{}{})
	if err == nil || !strings.Contains(err.Error(), "git-lfs: not found") || !strings.Contains(err.Error(), "cairn worker clean") {
		t.Fatalf("mailbox: %v", err)
	}
	if got := cleaned(t, "fix"); !slices.Contains(got, "removed the worktree "+clone+".fix") || !slices.Contains(got, "deleted the branch feat/fix") {
		t.Errorf("clean did %q", got)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	run(t, clone, "update-ref", baseRef("fix"), base)
	if err := op("mailbox", box, &struct{}{}); err != nil {
		t.Errorf("the same branch again: %v", err)
	}
}

func TestLeavesAWorktreeItDidNotMake(t *testing.T) {
	home, clone, _ := clones(t)
	fakeGH(t)
	run(t, clone, "worktree", "add", "-q", "-b", "mine", clone+".fix")
	run(t, clone, "update-ref", baseRef("fix"), "HEAD")
	err := op("mailbox", Box{Root: "~/code", Task: "fix", Record: Record{Clone: clone, Branch: "feat/fix"}}, &struct{}{})
	if err == nil || strings.Contains(err.Error(), "cairn worker clean") {
		t.Fatalf("mailbox: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "code", "delegate", "fix")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the mailbox stayed, for clean to remove the worktree by: %v", err)
	}
}
