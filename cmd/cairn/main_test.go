package main

import (
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ken8203/cairn/internal/github"
	"github.com/ken8203/cairn/internal/host"
	"github.com/ken8203/cairn/internal/trail"
	"github.com/ken8203/cairn/internal/ui"
	"github.com/ken8203/cairn/internal/worker"
)

func testApp(t *testing.T, known map[string]github.PR) ui.App {
	t.Helper()
	dir := t.TempDir()
	for _, k := range []string{"CODEX_THREAD_ID", "CLAUDE_CODE_SESSION_ID", "REX_BLOCK", "HC_TERMINAL_ID"} {
		t.Setenv(k, "")
	}
	app := newApp(filepath.Join(dir, "cairn"))
	app.Title = func(string) string { return "" }
	app.Dir = nil
	app.Sessions.Tab = func() string { return "" }
	app.Sessions.Label = func() string { return "" }
	app.Sessions.Holds = func(string) bool { return true }
	app.Workers.Query = func(string, []string) (map[string]worker.Status, error) { return nil, errors.New("no Rex") }
	app.Cache.Query = func(urls []string) (map[string]github.PR, error) {
		got := map[string]github.PR{}
		for _, u := range urls {
			if p, ok := known[u]; ok {
				got[u] = p
			}
		}
		return got, nil
	}
	return app
}

func output(t *testing.T, app ui.App, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	err = run(app, args)
	os.Stdout = saved
	w.Close()
	out, _ := io.ReadAll(r)
	r.Close()
	return string(out), err
}

func writeTrail(t *testing.T, app ui.App, name, content string) {
	t.Helper()
	if err := os.MkdirAll(app.Sessions.Trails.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.Sessions.Trails.File(name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTrail(t *testing.T, app ui.App, name string) string {
	t.Helper()
	b, err := os.ReadFile(app.Sessions.Trails.File(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sessionFile(app ui.App, name string) string {
	return filepath.Join(app.Sessions.Dir, "sessions", name)
}

func pointerFile(app ui.App, pane string) string {
	return filepath.Join(app.Sessions.Dir, "panes", pane)
}

func readName(file string) string {
	b, _ := os.ReadFile(file)
	return strings.TrimRight(string(b), "\n")
}

func readURLs(file string) []string {
	b, _ := os.ReadFile(file)
	var out []string
	for l := range strings.SplitSeq(string(b), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestRecordArgs(t *testing.T) {
	tests := []struct {
		args []string
		want recordOpts
	}{
		{[]string{"--own", "-C", "sub"}, recordOpts{own: true, dir: "sub"}},
		{[]string{"-R", "o/r", "12"}, recordOpts{dir: ".", repo: "o/r", target: "12"}},
		{[]string{"12", "-Ro/r"}, recordOpts{dir: ".", repo: "o/r", target: "12"}},
		{[]string{"--own", "https://github.com/o/r/pull/5"}, recordOpts{own: true, dir: ".", target: "https://github.com/o/r/pull/5"}},
		{[]string{"-C", "/abs", "--own"}, recordOpts{own: true, dir: "/abs"}},
		{nil, recordOpts{dir: "."}},
	}
	for _, tt := range tests {
		if got := recordArgs(tt.args); got != tt.want {
			t.Errorf("recordArgs(%q) = %+v", tt.args, got)
		}
	}
}

func TestRecord(t *testing.T) {
	const (
		u1 = "https://github.com/o/r/pull/1"
		u2 = "https://github.com/o/r/pull/2"
		u3 = "https://github.com/o/r/pull/3"
	)
	app := testApp(t, map[string]github.PR{u1: {Number: 1, State: "MERGED"}, u2: {Number: 2, State: "OPEN"}, u3: {Number: 3, State: "OPEN", Head: "feat/x"}})
	sessions, trails := app.Sessions, app.Sessions.Trails
	writeTrail(t, app, "t", "# t\n\n- [ ] o/r#1\n- [ ] release\n\n## Notes\n")
	writeTrail(t, app, "u", "# u\n\n- [ ] o/r#3\n\n## Notes\n")
	session := "s1"
	if err := sessions.Bind("s1", "t"); err != nil {
		t.Fatal(err)
	}

	if err := record(app, session, recordArgs([]string{"--own", u2})); err != nil {
		t.Fatal(err)
	}
	if got, want := readTrail(t, app, "t"), "# t\n\n- [ ] o/r#1\n- [ ] o/r#2\n- [ ] release\n\n## Notes\n"; got != want {
		t.Errorf("trail:\n%s", got)
	}
	if err := record(app, session, recordArgs([]string{"--own", u2})); err != nil {
		t.Fatal(err)
	}
	if got := sessions.URLs(session); !slices.Equal(got, []string{u2}) {
		t.Errorf("session PRs = %q", got)
	}
	if got := trails.URLs("t"); !slices.Equal(got, []string{u1, u2}) {
		t.Errorf("trail PRs = %q", got)
	}

	if err := record(app, session, recordArgs([]string{u3})); err != nil {
		t.Fatal(err)
	}
	if got := trails.URLs("t"); !slices.Equal(got, []string{u1, u2}) {
		t.Errorf("trail PRs = %q", got)
	}

	session = "s2"
	if err := record(app, session, recordArgs([]string{u3})); err != nil {
		t.Fatal(err)
	}
	if got := sessions.Trail(session); got != "" {
		t.Errorf("session joined %q", got)
	}
	if got := sessions.URLs(session); !slices.Equal(got, []string{u3}) {
		t.Errorf("session PRs = %q", got)
	}

	if err := record(app, session, recordArgs([]string{"--own", u3})); err != nil {
		t.Fatal(err)
	}
	if got := sessions.Trail(session); got != "feat-x" {
		t.Errorf("session trail = %q", got)
	}
	if got := trails.URLs("feat-x"); !slices.Equal(got, []string{u3}) {
		t.Errorf("new trail PRs = %q", got)
	}
	if got := trails.URLs("u"); !slices.Equal(got, []string{u3}) {
		t.Errorf("other trail changed: %q", got)
	}

	session = "s3"
	if err := record(app, session, recordArgs([]string{"--own", "https://github.com/o/r/pull/404"})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sessionFile(app, session+".json")); err == nil {
		t.Error("unknown PR recorded")
	}
	if sessions.Trail(session) != "" {
		t.Error("unknown PR started a trail")
	}
}

func TestRecordFromWorkerWindow(t *testing.T) {
	const url = "https://github.com/acme/api/pull/12"
	app := testApp(t, map[string]github.PR{url: {Number: 12, State: "OPEN", Head: "feat/login"}})
	app.Sessions.Tab = host.Tab
	t.Setenv("REX_BLOCK", "block:b1")
	rex := t.TempDir()
	if err := os.WriteFile(filepath.Join(rex, "rex"), []byte(`#!/bin/sh
case "$1" in
block) echo '{"block":{"window_id":"window:01a1-af47-e30c450b66"}}' ;;
window) echo '{"label":"delegate"}' ;;
esac
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", rex+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := record(app, "s1", recordArgs([]string{"--own", url})); err != nil {
		t.Fatal(err)
	}
	if got := app.Sessions.Trail("s1"); got != "feat-login" {
		t.Errorf("session trail = %q", got)
	}
}

const sample = `# t

- [ ] o/r#1
- [x] release
- [ ] flag on

## Notes

- 11-02 hi
`

func TestAddRefusesUnknownPR(t *testing.T) {
	app := testApp(t, nil)
	writeTrail(t, app, "t", sample)
	err := add(app, "t", []string{"ok", "o/r#404"})
	if err == nil || err.Error() != "o/r#404: no such PR" {
		t.Fatalf("err = %v", err)
	}
	if got := readTrail(t, app, "t"); got != sample {
		t.Errorf("trail changed:\n%s", got)
	}
	if _, ok := app.Cache.Read(trail.URL("o/r#404")); ok {
		t.Error("unknown PR got a cache file")
	}
}

func TestAddPRAgain(t *testing.T) {
	url := trail.URL("o/r#1")
	app := testApp(t, map[string]github.PR{url: {Number: 1, State: "OPEN"}})
	writeTrail(t, app, "t", sample)
	app.Sessions.Bind("s1", "t")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	for _, arg := range []string{"o/r#1", url} {
		if err := run(app, []string{"add", arg}); err != nil {
			t.Fatal(err)
		}
	}
	if got := readTrail(t, app, "t"); got != sample {
		t.Errorf("trail:\n%s", got)
	}
}

func TestCLIErrors(t *testing.T) {
	known := map[string]github.PR{}
	app := testApp(t, known)
	tests := []struct {
		session string
		args    []string
		want    string
	}{
		{"", []string{"show"}, "not in an agent session or a pane"},
		{"s1", []string{"add", "x"}, "this session has no trail; run `cairn use <name>` first"},
		{"s1", []string{"use"}, "usage: cairn use <name>"},
		{"s1", []string{"use", "a b"}, "trail names start with a letter or digit and use letters, digits, '.', '_' and '-'"},
		{"s1", []string{"use", ".hidden"}, "trail names start with a letter or digit and use letters, digits, '.', '_' and '-'"},
		{"", []string{"edit"}, "usage: cairn edit <name>"},
		{"", []string{"nope"}, "unknown command 'nope'; see `cairn --help`"},
	}
	for _, tt := range tests {
		t.Setenv("CLAUDE_CODE_SESSION_ID", tt.session)
		if err := run(app, tt.args); err == nil || err.Error() != tt.want {
			t.Errorf("%q: err = %v, want %q", tt.args, err, tt.want)
		}
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	if err := run(app, []string{"use", "t"}); err != nil {
		t.Fatal(err)
	}
	os.Remove(app.Sessions.Trails.File("t"))
	for _, args := range []string{"done 1", "link 1 o/r#9"} {
		if args == "link 1 o/r#9" {
			known[trail.URL("o/r#9")] = github.PR{Number: 9, State: "OPEN"}
		}
		if err := run(app, strings.Fields(args)); err == nil || err.Error() != "t: no such trail" {
			t.Errorf("%q on a missing trail: %v", args, err)
		}
		if _, err := os.Stat(app.Sessions.Trails.File("t")); err == nil {
			t.Errorf("%q created the trail", args)
		}
	}
	delete(known, trail.URL("o/r#9"))
	os.RemoveAll(app.Cache.Dir)
	run(app, []string{"use", "t"})
	for args, want := range map[string]string{
		"done":          "usage: cairn done <step number | name>",
		"done two args": "usage: cairn done <step number | name>",
		"untick":        "usage: cairn untick <step number | name>",
		"link 1":        "usage: cairn link <step number | name> <owner/repo#n | PR URL>",
		"link x y":      "usage: cairn link <step number | name> <owner/repo#n | PR URL>",
		"link a b o/r":  "usage: cairn link <step number | name> <owner/repo#n | PR URL>",
		"link 1 o/r#9":  "o/r#9: no such PR",
		"note":          "usage: cairn note <text>",
		"add":           "usage: cairn add <owner/repo#n | PR URL | text>...",
		"wait --for":    "usage: cairn wait [--for <seconds>]",
		"wait --for 0":  "usage: cairn wait [--for <seconds>]",
		"wait --for 1m": "usage: cairn wait [--for <seconds>]",
		"wait 5":        "usage: cairn wait [--for <seconds>]",
	} {
		if err := run(app, strings.Fields(args)); err == nil || err.Error() != want {
			t.Errorf("%q: err = %v, want %q", args, err, want)
		}
	}
}

func TestDoneAfterRowsShift(t *testing.T) {
	app := testApp(t, map[string]github.PR{trail.URL("acme/web#45"): {Number: 45, State: "OPEN"}})
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	writeTrail(t, app, "t", "# t\n\n- [ ] enable the flag\n- [x] worker devbox/old\n- [ ] release\n\n## Notes\n")
	if err := run(app, []string{"use", "t"}); err != nil {
		t.Fatal(err)
	}
	if err := app.Sessions.Trails.Add("t", true, "acme/api#12"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"done", "3"}, "step 3 was already ticked: worker devbox/old\n"},
		{[]string{"done", "release"}, "ticked step 4: release\n"},
		{[]string{"untick", "release"}, "unticked step 4: release\n"},
		{[]string{"untick", "release"}, "step 4 was already unticked: release\n"},
		{[]string{"done", "devbox/old"}, "step 3 was already ticked: worker devbox/old\n"},
		{[]string{"link", "enable the flag", "acme/web#45"}, "linked step 2: enable the flag -> acme/web#45\n"},
	} {
		if out, err := output(t, app, tt.args...); err != nil || out != tt.want {
			t.Errorf("%q: %q, %v", tt.args, out, err)
		}
	}
	want := "# t\n\n- [ ] acme/api#12\n- [ ] acme/web#45\n- [x] worker devbox/old\n- [ ] release\n\n## Notes\n"
	if got := readTrail(t, app, "t"); got != want {
		t.Errorf("trail:\n%s", got)
	}
}

func TestStatuslineKeepsPanePointer(t *testing.T) {
	app := testApp(t, nil)
	app.Sessions.NotePane("s2", "rex-p1")
	t.Setenv("REX_BLOCK", "block:p1")
	if err := run(app, []string{"statusline"}); err != nil {
		t.Fatal(err)
	}
	if got := readName(pointerFile(app, "rex-p1")); got != "s2" {
		t.Errorf("pointer = %q after a pane-keyed run", got)
	}
}

func TestSessionSideEffects(t *testing.T) {
	app := testApp(t, nil)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	t.Setenv("REX_BLOCK", "block:p1")
	t.Setenv("EDITOR", "true")
	stdout := os.Stdout
	os.Stdout, _ = os.Open(os.DevNull)
	t.Cleanup(func() { os.Stdout.Close(); os.Stdout = stdout })
	for _, args := range [][]string{{"ls"}, {"--help"}, {"__refresh", "s1"}, {"edit", "t"}} {
		if err := run(app, args); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(pointerFile(app, "rex-p1")); err == nil {
			t.Fatalf("%q pointed the pane at the session", args)
		}
	}
	if err := run(app, []string{"show"}); err != nil {
		t.Fatal(err)
	}
	if readName(pointerFile(app, "rex-p1")) != "s1" {
		t.Error("show did not point the pane at the session")
	}
}

func cairnEnv(t *testing.T, env ...string) []string {
	t.Helper()
	dir := t.TempDir()
	base := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"CAIRN_HOME", "CODEX_THREAD_ID", "CLAUDE_CODE_SESSION_ID", "REX_BLOCK", "HC_TERMINAL_ID"}, k)
	})
	return slices.Concat(base, []string{"CAIRN_HOME=" + dir}, env)
}

func TestShowJSON(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"show", "--json"}, {"--json"}} {
		cmd := exec.Command(bin, args...)
		cmd.Env = cairnEnv(t, "CLAUDE_CODE_SESSION_ID=s1")
		out, err := cmd.Output()
		if err != nil || string(out) != `{"trail":null,"prs":[]}`+"\n" {
			t.Errorf("%q = %q, %v", args, out, err)
		}
	}
}

func TestShowJSONFollowsPane(t *testing.T) {
	app := testApp(t, nil)
	writeTrail(t, app, "t", "# t\n\n- [ ] x\n")
	app.Sessions.Bind("s2", "t")
	app.Sessions.NotePane("s2", "rex-p1")
	t.Setenv("REX_BLOCK", "block:p1")
	out, err := output(t, app, "--json")
	if err != nil || !strings.HasPrefix(out, `{"trail":{"name":"t",`) {
		t.Errorf("--json = %q, %v", out, err)
	}
}

func TestPanel(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "panel")
	cmd.Env = cairnEnv(t)
	out, err := cmd.Output()
	if err != nil || string(out) != "cairn panel: this terminal has no API to open it; run `cairn watch` in a split\n" {
		t.Errorf("panel = %q, %v", out, err)
	}
	cmd = exec.Command(bin, "panel")
	cmd.Env = cairnEnv(t, "REX_BLOCK=block:b1", "REX_BIN_DIR=", "PATH="+t.TempDir())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err = cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 || strings.Count(stderr.String(), "\n") != 1 || !strings.HasPrefix(stderr.String(), "cairn: rex do: ") {
		t.Errorf("panel = %v, stderr %q", err, stderr.String())
	}
}

func folderRepo(t *testing.T, app ui.App) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	for _, args := range [][]string{
		{"init", "-q", "-b", "feat/x", repo},
		{"-C", repo, "remote", "add", "origin", "git@github.com:o/r.git"},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
	}
	writeTrail(t, app, "t", "# t\n\n- [ ] o/r#1\n- [ ] release\n\n## Notes\n")
	url := trail.URL("o/r#1")
	app.Cache.Query = func([]string) (map[string]github.PR, error) {
		return map[string]github.PR{url: {Number: 1, State: "OPEN", Head: "feat/x"}}, nil
	}
	app.Cache.Fetch([]string{url})
	return repo
}

func TestShowJSONVia(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	env := cairnEnv(t, "CLAUDE_CODE_SESSION_ID=s1")
	i := slices.IndexFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "CAIRN_HOME=") })
	app := newApp(strings.TrimPrefix(env[i], "CAIRN_HOME="))
	repo := folderRepo(t, app)
	via := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		var d struct {
			Trail *struct {
				Name string `json:"name"`
			} `json:"trail"`
			Via string `json:"via"`
		}
		if err := json.Unmarshal(out, &d); err != nil {
			t.Fatalf("%q: %s", args, out)
		}
		if d.Trail == nil {
			return "none"
		}
		return d.Trail.Name + " via " + d.Via
	}

	if got := via("show", "--json", "--dir", t.TempDir()); got != "none" {
		t.Errorf("outside a repo: %s", got)
	}
	if got := via("--json", "--dir", repo); got != "t via dir" {
		t.Errorf("--dir: %s", got)
	}
	if app.Sessions.Trail("s1") != "" {
		t.Error("showing the folder's trail joined it")
	}
	app.Sessions.Bind("s1", "mine")
	if got := via("show", "--json", "--dir", repo); got != "mine via session" {
		t.Errorf("own trail: %s", got)
	}
}

func TestWriteErrorsNameFolderTrail(t *testing.T) {
	app := testApp(t, nil)
	repo := folderRepo(t, app)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	t.Chdir(repo)
	for _, args := range []string{"add x", "done 1", "note hi", "link 1 o/r#1"} {
		want := "this session has no trail; this folder's branch feat/x is on trail t, run `cairn use t` to join it"
		if err := run(app, strings.Fields(args)); err == nil || err.Error() != want {
			t.Errorf("%q: %v", args, err)
		}
	}
	t.Chdir(t.TempDir())
	for _, args := range []string{"add x", "done 1", "note hi", "link 1 o/r#1"} {
		if err := run(app, strings.Fields(args)); err == nil || err.Error() != "this session has no trail; run `cairn use <name>` first" {
			t.Errorf("%q outside the repo: %v", args, err)
		}
	}
}

func TestNativePanelExplicitKey(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	mod := filepath.Join(home, "mods", "cairn")
	if err := os.MkdirAll(mod, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main.js", "dock.js", "mod.json", "binary.js"} {
		if err := os.WriteFile(filepath.Join(mod, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$CALL_LOG"
case "$*" in
  status) echo '{}' ;;
  'do mod.open --name cairn') ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "herdr-app"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "panel", "hc-t2.core")
	cmd.Env = cairnEnv(t, "PATH="+dir, "HERDR_APP_HOME="+home, "CALL_LOG="+log)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("panel: %v, %s", err, out)
	}
	calls, err := os.ReadFile(log)
	if err != nil || string(calls) != "status\ndo mod.open --name cairn\n" {
		t.Fatalf("native calls = %q, %v", calls, err)
	}
}
