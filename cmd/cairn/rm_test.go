package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ken8203/cairn/internal/github"
)

func exists(file string) bool { _, err := os.Stat(file); return err == nil }

func age(t *testing.T, file string) {
	t.Helper()
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
}

func TestRm(t *testing.T) {
	const (
		merged = "https://github.com/acme/api/pull/1"
		opened = "https://github.com/acme/web/pull/2"
	)
	app := testApp(t, map[string]github.PR{merged: {Number: 1, State: "MERGED"}, opened: {Number: 2, State: "OPEN"}})
	writeTrail(t, app, "shipped", "# shipped\n\n- [ ] acme/api#1\n\n## Notes\n")
	writeTrail(t, app, "busy", "# busy\n\n- [ ] acme/web#2\n- [ ] release api\n- [x] flag\n- [ ] worker devbox/flags\n\n## Notes\n")
	writeTrail(t, app, "asking", "# asking\n\n- [x] a\n\n## Needs you\n\n- may I merge?\n\n## Notes\n")
	writeTrail(t, app, "empty", "# empty\n\n## Notes\n")

	for _, args := range [][]string{
		{"rm"}, {"rm", "--force"}, {"rm", "--apply"}, {"rm", "shipped", "--apply"},
		{"rm", "--finished", "shipped"}, {"rm", "--finished", "--force"}, {"rm", "shipped", "--older"},
	} {
		if _, err := output(t, app, args...); err == nil || err.Error() != rmUsage {
			t.Errorf("%q: %v", args, err)
		}
	}

	out, err := output(t, app, "rm", "busy", "shipped", "asking", "empty", "nosuch")
	if out != "removed shipped\n" {
		t.Errorf("out = %q", out)
	}
	want := `busy: not finished, left: acme/web#2, "release api", devbox/flags (--force removes it anyway)
asking: not finished, left: the question "may I merge?" (--force removes it anyway)
empty: not finished, left: it has no steps (--force removes it anyway)
nosuch: no such trail`
	if err == nil || err.Error() != want {
		t.Errorf("err = %v\nwant %s", err, want)
	}
	for name, left := range map[string]bool{"shipped": false, "busy": true, "asking": true, "empty": true} {
		if exists(app.Sessions.Trails.File(name)) != left {
			t.Errorf("%s: exists = %v", name, !left)
		}
	}

	out, err = output(t, app, "rm", "--force", "busy", "asking", "empty")
	if err != nil || out != "removed busy\nremoved asking\nremoved empty\n" {
		t.Errorf("forced: %q, %v", out, err)
	}
	if out, _ := output(t, app, "ls", "--all"); !strings.Contains(out, "No trails yet") {
		t.Errorf("ls = %q", out)
	}
}

func TestRmFinished(t *testing.T) {
	const merged = "https://github.com/acme/api/pull/1"
	app := testApp(t, map[string]github.PR{merged: {Number: 1, State: "MERGED"}})
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	trails := app.Sessions.Trails
	files := map[string]string{
		"shipped": "# shipped\n\n- [ ] acme/api#1\n- [x] release\n\n## Notes\n",
		"fresh":   "# fresh\n\n- [x] a\n\n## Notes\n",
		"mine":    "# mine\n\n- [x] a\n\n## Notes\n",
		"busy":    "# busy\n\n- [ ] a\n\n## Notes\n",
		"asking":  "# asking\n\n- [x] a\n\n## Needs you\n\n- may I merge?\n\n## Notes\n",
		"empty":   "# empty\n\n## Notes\n",
	}
	for name, content := range files {
		writeTrail(t, app, name, content)
		if name != "fresh" {
			age(t, trails.File(name))
		}
	}
	for key, name := range map[string]string{"s1": "mine", "s2": "shipped"} {
		if err := app.Sessions.Bind(key, name); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(out string) string {
		var lines []string
		for l := range strings.Lines(out) {
			lines = append(lines, strings.Join(strings.Fields(l), " "))
		}
		return strings.Join(lines, "\n")
	}

	out, err := output(t, app, "rm", "--finished")
	want := `keep fresh changed in the last day
keep mine this session's trail
remove shipped 2/2 steps done
1 to remove; run again with --apply`
	if err != nil || rows(out) != want {
		t.Errorf("dry run: %v\n%s", err, out)
	}
	for name := range files {
		if !exists(trails.File(name)) {
			t.Errorf("the dry run removed %s", name)
		}
	}

	out, err = output(t, app, "rm", "--finished", "--apply")
	want = `keep fresh changed in the last day
keep mine this session's trail
remove shipped 2/2 steps done
removed 1`
	if err != nil || rows(out) != want {
		t.Errorf("apply: %v\n%s", err, out)
	}
	for name := range files {
		if exists(trails.File(name)) != (name != "shipped") {
			t.Errorf("after --apply: %s", name)
		}
	}
	if got := app.Sessions.Trail("s2"); got != "" {
		t.Errorf("s2 still on %q", got)
	}

	if _, err := output(t, app, "use", "shipped"); err != nil {
		t.Fatal(err)
	}
	if got := readTrail(t, app, "shipped"); got != "# shipped\n\n## Notes\n" {
		t.Errorf("the freed name gave %q", got)
	}
}

func TestRmClearsAskMark(t *testing.T) {
	app := testApp(t, nil)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	dir := t.TempDir()
	tty := filepath.Join(dir, "tty")
	ps := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n*lstart*) echo 'Thu Dec  3 10:00:00 2026' ;;\n*) echo '%d 1 ..%s' ;;\nesac\n", os.Getppid(), tty)
	for name, content := range map[string]string{"ps": ps, "tty": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	for _, args := range [][]string{{"use", "t"}, {"ask", "merge?"}} {
		if _, err := output(t, app, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(tty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := output(t, app, "rm", "t", "--force"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(tty); !strings.HasPrefix(string(b), "\x1b]7501;state=clear:app=cairn:id=ask/") {
		t.Errorf("terminal got %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(app.Sessions.Dir, "cache", "asks", "*t*")); len(left) > 0 {
		t.Errorf("left %q", left)
	}
}

func TestRmAsksAgainAboutAClosedPR(t *testing.T) {
	const url = "https://github.com/acme/api/pull/1"
	known := map[string]github.PR{url: {Number: 1, State: "CLOSED"}}
	app := testApp(t, known)
	writeTrail(t, app, "t", "# t\n\n- [ ] acme/api#1\n\n## Notes\n")
	if _, err := output(t, app, "ls"); err != nil {
		t.Fatal(err)
	}
	known[url] = github.PR{Number: 1, State: "OPEN"} // reopened
	if _, err := output(t, app, "rm", "t"); err == nil || !strings.Contains(err.Error(), "left: acme/api#1") {
		t.Errorf("rm: %v", err)
	}
	if !exists(app.Sessions.Trails.File("t")) {
		t.Error("removed a trail whose PR is open again")
	}
}

func TestRmFinishedFails(t *testing.T) {
	app := testApp(t, nil)
	writeTrail(t, app, "t", "# t\n\n- [x] a\n\n## Notes\n")
	age(t, app.Sessions.Trails.File("t"))
	// A file where the cache folder goes.
	if err := os.WriteFile(filepath.Join(app.Sessions.Dir, "cache"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := output(t, app, "rm", "--finished", "--apply")
	if err == nil || out != "removed 0\n" {
		t.Errorf("out %q, err %v", out, err)
	}
}
