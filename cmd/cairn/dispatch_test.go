package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The fake ssh runs the command here, so the coordinator's cairn, the machine's and git
// all talk to each other for real. Only Rex and ps are scripted.
func TestDispatch(t *testing.T) {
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
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return string(b)
	}
	report := func(file string, second int, extra string) {
		t.Helper()
		at := fmt.Sprintf(`"updated_at":"2026-12-01T10:00:0%dZ"`, second)
		write(file, `{"sessions":{"fix-login":{"windows":[{"session_id":"session:s9","label":"delegate","focused_block_id":"block:b1"}],"blocks":[{"session_id":"session:s9","block_id":"block:b1","running":true,"pid":4242,"records":[{"app":"claude-code","state":"working",`+at+`}`+extra+`]}]}}}`)
	}

	write("bin/ssh", "#!/bin/sh\nwhile [ \"$1\" = -o ]; do shift 2; done\nshift\n[ \"$1\" != -- ] || shift\nexec sh -c \"$*\"\n")
	write("bin/ps", "#!/bin/sh\necho '4242 1 null'\n")
	write("bin/gh", "#!/bin/sh\necho '[{\"mergedAt\":\"2099-01-01T00:00:00Z\",\"isCrossRepository\":false}]'\n")
	write("bin/rex", `#!/bin/sh
dir=${0%/*}/..
echo "${REX_SESSION-unset} $*" >> "$dir/rex.log"
case $3 in
do) cat > /dev/null; cat "$dir/sessions" ;;
ls) grep -q fix-login "$dir/sessions" && echo '{"sessions":[{"session_id":"session:s9","label":"fix-login"}]}' || echo '{"sessions":[]}' ;;
kill) echo '{"sessions":{}}' > "$dir/sessions" ;;
new) cp "$dir/next" "$dir/sessions" ;;
send) cat > "$dir/sent"; cp "$dir/next" "$dir/sessions" ;;
capture) echo "the screen" ;;
esac
`)
	write("brief/brief.md", "# fix-login\n")
	write("review-1.md", "tighten it\n")
	write("cairn/config.toml", "[[machines]]\nname = \"devbox\"\nrex = \"devbox-rex\"\ncairn = \""+bin+"\"\n")
	write("sessions", `{"sessions":{}}`)
	report("next", 1, "")

	env := []string{
		"PATH=" + filepath.Join(dir, "bin") + ":/usr/bin:/bin:/usr/sbin", "HOME=" + dir, "CAIRN_HOME=" + filepath.Join(dir, "cairn"),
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
	git(".", "clone", "-q", "api.git", "src/api")
	git("src/api", "commit", "-q", "--allow-empty", "-m", "one")
	git("src/api", "push", "-q", "origin", "HEAD:main")
	git(".", "clone", "-q", "api.git", "code/api")
	// The machine can't fetch this one, so it has to be pushed there.
	git("src/api", "commit", "-q", "--allow-empty", "-m", "unpushed")
	base := git("src/api", "rev-parse", "HEAD")
	clone := filepath.Join(dir, "code", "api")
	write(".claude.json", `{"projects":{"`+clone+`":{"hasTrustDialogAccepted":true}}}`)

	as := func(extra []string, args ...string) (stdout, stderr string, code int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		cmd.Env = append(append([]string{"REX_SESSION=session:local"}, env...), extra...)
		var out, errOut strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errOut
		if err := cmd.Run(); err != nil {
			if _, ok := errors.AsType[*exec.ExitError](err); !ok {
				t.Fatal(err)
			}
		}
		return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
	}
	claude := []string{"CLAUDE_CODE_SESSION_ID=s1", "CLAUDECODE=1"}
	cairn := func(args ...string) string {
		t.Helper()
		out, stderr, code := as(claude, args...)
		if code != 0 {
			t.Fatalf("cairn %q: exit %d, %s", args, code, stderr)
		}
		return out
	}
	fails := func(extra []string, why string, args ...string) {
		t.Helper()
		if out, stderr, code := as(extra, args...); code != 1 || out != "" || !strings.HasPrefix(stderr, "cairn: "+why) {
			t.Errorf("cairn %q: exit %d, stdout %q, stderr %q", args, code, out, stderr)
		}
	}

	start := []string{"worker", "start", "fix-login", "--brief", "brief", "--model", "opus", "--effort=high", "--repo", "src/api", "--branch", "feat/login"}
	fails([]string{"CLAUDE_CODE_SESSION_ID=s1"}, "start needs --kind outside Claude Code", start...)
	fails(append([]string{"CODEX_THREAD_ID=t1"}, claude...), "start needs --kind outside Claude Code", start...)
	fails([]string{"CLAUDECODE=1"}, "not in an agent session or a pane", start...)
	for _, args := range [][]string{{"worker"}, {"worker", "stop", "x"}, {"worker", "reply", "fix-login"}, {"worker", "start"}, {"worker", "read", "a", "b"}} {
		fails(claude, "usage:", args...)
	}
	fails(claude, "flag provided but not defined: -brief\nusage:", "worker", "read", "x", "--brief", "b")
	fails(claude, "usage: cairn worker signal", "worker", "signal", "done")
	fails(claude, "usage: cairn worker signal", "worker", "signal", "finished", "x")
	fails(claude, "no worker fix-login on this session's trail; pass --machine", "worker", "read", "fix-login")

	mailbox := filepath.Join(dir, "code", "delegate", "fix-login")
	want := `{"machine":"devbox","cwd":"` + clone + `.fix-login","trail":"fix-login","status":"working"}` + "\n"
	if got := cairn(start...); got != want {
		t.Errorf("start = %s", got)
	}
	command := "unset -S devbox-rex new fix-login --keep-open --window delegate --cwd " + clone + ".fix-login -- claude --permission-mode auto --model opus --effort high Read " + mailbox + "/brief.md and follow it.\n"
	if log := read("rex.log"); !strings.Contains(log, command) {
		t.Errorf("rex ran %s", log)
	}
	if got := git("code/api.fix-login", "rev-parse", "HEAD"); got != base {
		t.Errorf("the worktree is at %s, not %s", got, base)
	}
	if got := read("code/delegate/fix-login/.task.json"); !strings.Contains(got, `"repo":"`+filepath.Join(dir, "src", "api")+`","clone":"`+clone+`","branch":"feat/login","base":"`+base+`","kind":"claude"`) {
		t.Errorf(".task.json = %s", got)
	}
	fails(claude, "trail fix-login already has a worker fix-login", start...)

	report("sessions", 2, `,{"app":"delegate","id":"task","state":"done","msg":"https://github.com/acme/api/pull/12 @ 3f2a1c9: green","updated_at":"2026-12-01T10:00:02Z"}`)
	os.Remove(filepath.Join(dir, "rex.log"))
	if got := cairn("wait", "--for", "5"); !strings.Contains(got, `"worker":"devbox/fix-login","host":"devbox","name":"fix-login","status":"done"`) {
		t.Errorf("wait = %s", got)
	}
	if log := read("rex.log"); !strings.Contains(log, `-S devbox-rex do - --all --args {"names":["fix-login"]}`) {
		t.Errorf("wait asked %s", log)
	}

	if got := cairn("worker", "read", "fix-login"); got != "the screen\n" {
		t.Errorf("read = %q", got)
	}
	report("next", 3, "")
	if got := cairn("worker", "reply", "fix-login", "-use main"); got != "{\"status\":\"working\"}\n" {
		t.Errorf("reply = %q", got)
	}
	if got := read("sent"); got != "-use main" {
		t.Errorf("sent %q", got)
	}
	report("next", 4, "")
	if got := cairn("worker", "followup", "fix-login", "review-1.md", "--machine", "devbox"); got != "{\"status\":\"working\"}\n" {
		t.Errorf("followup = %q", got)
	}
	if got := read("code/delegate/fix-login/review-1.md"); got != "tighten it\n" {
		t.Errorf("review = %q", got)
	}
	if got := read("sent"); got != "Read "+mailbox+"/review-1.md and address it. Update REPORT.md, then signal again." {
		t.Errorf("sent %q", got)
	}
	trail := read("cairn/trails/fix-login.md")
	if want := "# fix-login\n\n- [ ] acme/api#12\n- [ ] worker devbox/fix-login\n\n## Notes\n- "; !strings.HasPrefix(trail, want) || !strings.HasSuffix(trail, " fix-login answered: -use main\n") {
		t.Errorf("trail:\n%s", trail)
	}

	fails(claude, "cairn __machine collect on devbox: cairn: no REPORT.md in "+mailbox, "worker", "collect", "fix-login", "out")
	write("code/delegate/fix-login/REPORT.md", "fixed\n")
	git("code/api.fix-login", "commit", "-q", "--allow-empty", "-m", "fix login")
	git("code/api.fix-login", "push", "-q", "origin", "HEAD:feat/login")
	tip := git("code/api.fix-login", "rev-parse", "--short", "HEAD")
	want = "branch: refs/remotes/devbox/feat/login (base " + base + ")\n" + tip + " fix login\nreport: out/REPORT.md\n"
	if got := cairn("worker", "collect", "fix-login", "out"); got != want {
		t.Errorf("collect = %q, want %q", got, want)
	}
	if got := read("out/REPORT.md"); got != "fixed\n" {
		t.Errorf("report = %q", got)
	}
	if got := git("src/api", "rev-parse", "--short", "refs/remotes/devbox/feat/login"); got != tip {
		t.Errorf("the branch came home at %s, not %s", got, tip)
	}

	os.Remove(filepath.Join(dir, "rex.log"))
	want = "ticked devbox/fix-login on fix-login\n" +
		"ended Rex session session:s9 on devbox\n" +
		"removed the worktree " + clone + ".fix-login\n" +
		"deleted the branch feat/login\n" +
		"removed refs/delegate/fix-login\n" +
		"kept the mailbox " + mailbox + "\n" +
		"cleaned fix-login\n"
	if got := cairn("worker", "clean", "fix-login"); got != want {
		t.Errorf("clean = %q, want %q", got, want)
	}
	if log := read("rex.log"); !strings.Contains(log, "unset -S devbox-rex kill session:s9\n") {
		t.Errorf("rex ran %s", log)
	}
	if got := git("code/api", "for-each-ref", "--format=%(refname)", "refs/delegate", "refs/heads"); got != "refs/heads/main" {
		t.Errorf("refs left on the machine: %s", got)
	}
	if got := read("cairn/trails/fix-login.md"); !strings.Contains(got, "- [x] worker devbox/fix-login\n") {
		t.Errorf("trail:\n%s", got)
	}

	// The name is free again, here from a session on another trail.
	report("next", 5, "")
	cairn("use", "second-try")
	if got := cairn(start...); !strings.Contains(got, `"trail":"second-try","status":"working"`) {
		t.Errorf("a second start = %s", got)
	}
	// The first trail still has its ticked step, which leads to the machine.
	cairn("use", "fix-login")
	const another = "fix-login on devbox belongs to trail second-try: `cairn use second-try` only to take that trail's work over"
	// The new worker has written no report yet.
	fails(claude, another, "worker", "collect", "fix-login", "stale")
	write("code/delegate/fix-login/REPORT.md", "the second try\n")
	os.Remove(filepath.Join(dir, "sent"))
	old := read("cairn/trails/fix-login.md")
	for _, args := range [][]string{
		{"worker", "reply", "fix-login", "stop there"},
		{"worker", "followup", "fix-login", "review-1.md"},
		{"worker", "collect", "fix-login", "stale"},
		{"worker", "reply", "fix-login", "stop there", "--machine", "devbox"},
	} {
		fails(claude, another, args...)
	}
	for _, name := range []string{"sent", "code/delegate/fix-login/review-1.md", "stale"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a refused verb made %s: %v", name, err)
		}
	}
	if got := read("cairn/trails/fix-login.md"); got != old {
		t.Errorf("trail:\n%s", got)
	}
	if got := git("src/api", "rev-parse", "--short", "refs/remotes/devbox/feat/login"); got != tip {
		t.Errorf("a refused collect moved the branch at home to %s", got)
	}

	// Without a step on the trail, as after a start that failed.
	cairn("use", "elsewhere")
	fails(claude, "no worker fix-login on this session's trail; pass --machine", "worker", "clean", "fix-login")
	os.Remove(filepath.Join(dir, "rex.log"))
	fails(claude, "fix-login on devbox belongs to trail second-try: `cairn use second-try` only to take that trail's work over", "worker", "clean", "fix-login", "--machine", "devbox")
	if log := read("rex.log"); strings.Contains(log, "kill") {
		t.Errorf("rex ran %s", log)
	}
	if got := git("code/api.fix-login", "rev-parse", "--abbrev-ref", "HEAD"); got != "feat/login" {
		t.Errorf("the other trail's worktree is on %s", got)
	}
	if got := read("cairn/trails/second-try.md"); !strings.Contains(got, "- [ ] worker devbox/fix-login\n") {
		t.Errorf("trail:\n%s", got)
	}

	cairn("use", "second-try")
	if got := cairn("worker", "clean", "fix-login"); !strings.HasPrefix(got, "ticked devbox/fix-login on second-try\nended Rex session session:s9 on devbox\n") {
		t.Errorf("clean from its own trail = %q", got)
	}
}
