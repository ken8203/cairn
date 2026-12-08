package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The fake ssh runs the command here, so both ends of `cairn prune` and git are real.
func TestPrune(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("bin/ssh", "#!/bin/sh\nwhile [ \"$1\" = -o ]; do shift 2; done\n[ \"$1\" != down ] || exit 255\nshift\n[ \"$1\" != -- ] || shift\nexec sh -c \"$*\"\n")
	write("bin/gh", "#!/bin/sh\n[ \"$6\" != open ] || { echo '[]'; exit 0; }\necho '[{\"mergedAt\":\"2099-01-01T00:00:00Z\",\"isCrossRepository\":false}]'\n")
	write("bin/rex", `#!/bin/sh
dir=${0%/*}/..
echo "$*" >> "$dir/rex.log"
case $3 in
do) cat > /dev/null; echo '{"sessions":{"fix":{"windows":[{"session_id":"session:s9","label":"delegate"}],"blocks":[{"running":true,"records":[{"app":"claude-code","state":"idle","updated_at":"2026-12-01T10:00:00Z"}]}]}}}' ;;
kill) ;;
esac
`)
	write("cairn/config.toml", "[[machines]]\nname = \"devbox\"\ncairn = \""+bin+"\"\n\n[[machines]]\nname = \"down\"\n")
	env := []string{
		"PATH=" + filepath.Join(dir, "bin") + ":/usr/bin:/bin", "HOME=" + dir, "CAIRN_HOME=" + filepath.Join(dir, "cairn"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
	}
	git := func(repo string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", filepath.Join(dir, repo)}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v, %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(".", "init", "-q", "--bare", "-b", "main", "api.git")
	git(".", "clone", "-q", "api.git", "src")
	git("src", "commit", "-q", "--allow-empty", "-m", "one")
	git("src", "push", "-q", "origin", "HEAD:main")
	git(".", "clone", "-q", "api.git", "code/api")
	clone := filepath.Join(dir, "code", "api")
	git("code/api", "update-ref", "refs/delegate/fix", "HEAD")
	git("code/api", "worktree", "add", "-q", "-b", "feat/fix", clone+".fix")
	git("code/api.fix", "commit", "-q", "--allow-empty", "-m", "fix")
	git("code/api.fix", "push", "-q", "origin", "HEAD:feat/fix")
	write("code/delegate/fix/.task.json", `{"clone":"`+clone+`","branch":"feat/fix"}`)

	cairn := func(args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir, cmd.Env = dir, env
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	dry, code := cairn("prune")
	if code != 0 || !strings.HasPrefix(dry, "prune  devbox  worktree  api.fix  its PR is merged\n") ||
		!strings.Contains(dry, "skip   down    machine   -        ssh down: ") || !strings.HasSuffix(dry, "\n1 to prune; run again with --apply\n") {
		t.Errorf("prune: exit %d, %q", code, dry)
	}
	if _, err := os.Stat(clone + ".fix"); err != nil {
		t.Errorf("a dry run removed the worktree: %v", err)
	}
	got, code := cairn("prune", "--apply", "--machine", "devbox")
	if want := "prune  devbox  worktree  api.fix  its PR is merged\npruned 1\n"; code != 0 || got != want {
		t.Errorf("prune --apply: exit %d, %q", code, got)
	}
	if _, err := os.Stat(clone + ".fix"); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "code", "delegate", "fix", ".cleaned")); err != nil {
		t.Errorf("the task still holds its name: %v", err)
	}
	if got := git("code/api", "for-each-ref", "--format=%(refname)", "refs/delegate", "refs/heads"); got != "refs/heads/main" {
		t.Errorf("refs left: %s", got)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "rex.log"))
	if !strings.Contains(string(log), "-S devbox kill session:s9\n") {
		t.Errorf("rex ran %s", log)
	}

	for _, args := range [][]string{{"prune", "now"}, {"prune", "--force"}, {"prune", "--machine"}} {
		if out, code := cairn(args...); code != 1 || out != "cairn: usage: cairn prune [--apply] [--machine <name>]\n" {
			t.Errorf("cairn %q: exit %d, %q", args, code, out)
		}
	}
	write("cairn/config.toml", "")
	if out, code := cairn("prune"); code != 0 || !strings.HasPrefix(out, "no machines configured") {
		t.Errorf("without machines: exit %d, %q", code, out)
	}
}
