package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkerStep(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cairn := filepath.Join(dir, "cairn")
	copyFile(t, bin, cairn)
	rex := `#!/bin/sh
printf '%s\n' "$*" >> "$LOG"
cat > /dev/null
echo '{"sessions":{"probe":{"blocks":[{"running":true,"records":[{"app":"delegate","id":"task","state":"blocked","kind":"question","msg":"hi","updated_at":"2026-12-01T10:30:00.5Z"}]}]}}}'
`
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(rex), 0o755); err != nil {
		t.Fatal(err)
	}
	home, log := filepath.Join(dir, "home"), filepath.Join(dir, "log")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(cairn, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir, "CAIRN_HOME=" + home, "CLAUDE_CODE_SESSION_ID=s1", "LOG=" + log}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cairn %q: %v, %s", args, err, out)
		}
		return string(out)
	}
	run("use", "t")
	run("add", "worker devbox/probe")

	if got := run("show", "--json"); !strings.Contains(got, `"kind":"worker","text":"devbox/probe  unknown","done":false,"state":"unknown","host":"devbox","name":"probe"}`) {
		t.Errorf("before the host answers: %s", got)
	}
	cache, lock := filepath.Join(home, "cache", "workers", "devbox", "probe.json"), filepath.Join(home, "cache", ".lock-s1")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_, cached := os.Stat(cache)
		_, locked := os.Stat(lock)
		if cached == nil && os.IsNotExist(locked) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no refresh: %v, lock %v", cached, locked)
		}
	}
	want := `"state":"blocked","host":"devbox","name":"probe","message":"hi","since":"2026-12-01T10:30:00.5Z"}`
	if got := run("--json"); !strings.Contains(got, want) {
		t.Errorf("--json = %s", got)
	}
	if got := run("--json"); !strings.Contains(got, `"needs_you":[{"kind":"worker","text":"hi","since":"2026-12-01T10:30:00.5Z","host":"devbox","name":"probe"}]`) {
		t.Errorf("needs_you: %s", got)
	}
	if b, _ := os.ReadFile(cache); !strings.Contains(string(b), `"kind":"question"`) {
		t.Errorf("cached %s", b)
	}
	if got := run("statusline"); !strings.Contains(got, "devbox/probe  \x1b[1;33mblocked: hi") {
		t.Errorf("statusline = %q", got)
	}
	run("done", "1")
	if got := run("--json"); !strings.Contains(got, `"done":1,"total":1,"needs_you":[],"steps":[{"n":1,"kind":"worker","text":"devbox/probe","done":true,"host":"devbox","name":"probe"}`) {
		t.Errorf("ticked: %s", got)
	}
	calls := readURLs(log)
	if len(calls) != 1 || calls[0] != `-S devbox do - --all --args {"names":["probe"]}` {
		t.Errorf("rex ran %q", calls)
	}
}

func TestWait(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rex := `#!/bin/sh
cat > /dev/null
cat "$HOME/rex.json"
`
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(rex), 0o755); err != nil {
		t.Fatal(err)
	}
	answers := func(records string) {
		t.Helper()
		json := `{"sessions":{"fix-login":{"blocks":[{"running":true,"records":[` + records + `]}]}}}`
		if err := os.WriteFile(filepath.Join(dir, "rex.json"), []byte(json), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(dir, "home")
	runTo := func(stdout io.Writer, args ...string) (stderr string, code int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir, "CAIRN_HOME=" + home, "CLAUDE_CODE_SESSION_ID=s1"}
		var errOut strings.Builder
		cmd.Stdout, cmd.Stderr = stdout, &errOut
		if err := cmd.Run(); err != nil {
			if _, ok := errors.AsType[*exec.ExitError](err); !ok {
				t.Fatal(err)
			}
		}
		return errOut.String(), cmd.ProcessState.ExitCode()
	}
	run := func(args ...string) (stdout, stderr string, code int) {
		t.Helper()
		var out strings.Builder
		stderr, code = runTo(&out, args...)
		return out.String(), stderr, code
	}
	fails := func(wantErr string, wantCode int, args ...string) {
		t.Helper()
		if out, stderr, code := run(args...); out != "" || stderr != wantErr+"\n" || code != wantCode {
			t.Errorf("cairn %q: exit %d, stdout %q, stderr %q", args, code, out, stderr)
		}
	}

	fails("cairn: this session has no trail; run `cairn use <name>` first", 1, "wait")
	run("use", "t")
	fails("cairn: no workers to wait for", 1, "wait", "--for", "5")
	run("add", "worker devbox/fix-login")

	fails("cairn: nothing new within 1s", 124, "wait", "--for", "1")
	if out, _, _ := run("show", "--json"); !strings.Contains(out, `"state":"unknown"`) || strings.Contains(out, `"since"`) {
		t.Errorf("an unreachable worker shows as %s", out)
	}

	working := `{"app":"claude-code","state":"working","updated_at":"` + time.Now().UTC().Format(time.RFC3339) + `"}`
	answers(working)
	fails("cairn: nothing new within 1s", 124, "wait", "--for", "1")

	answers(working + `,{"app":"delegate","id":"task","state":"done","msg":"https://github.com/acme/api/pull/12 @ 3f2a1c9: green","updated_at":"2026-12-01T10:30:00.5Z"}`)
	unwritable, err := os.Open(filepath.Join(dir, "rex"))
	if err != nil {
		t.Fatal(err)
	}
	defer unwritable.Close()
	if stderr, code := runTo(unwritable, "wait", "--for", "5"); code != 1 || !strings.Contains(stderr, "bad file descriptor") {
		t.Errorf("unwritable stdout: exit %d, stderr %q", code, stderr)
	}
	if got := readTrail(t, newApp(home), "t"); strings.Contains(got, "acme/api#12") {
		t.Errorf("recorded an outcome it could not print:\n%s", got)
	}

	want := `{"worker":"devbox/fix-login","host":"devbox","name":"fix-login","status":"done","message":"https://github.com/acme/api/pull/12 @ 3f2a1c9: green","since":"2026-12-01T10:30:00.5Z"}` + "\n"
	if out, stderr, code := run("wait", "--for", "5"); out != want || code != 0 {
		t.Fatalf("wait: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	if got, want := readTrail(t, newApp(home), "t"), "# t\n\n- [ ] acme/api#12\n- [ ] worker devbox/fix-login\n\n## Notes\n"; got != want {
		t.Errorf("trail:\n%s", got)
	}
	fails("cairn: no worker is underway: devbox/fix-login done", 1, "wait")
}
