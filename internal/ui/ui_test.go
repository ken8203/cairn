package ui

import (
	json "encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/ken8203/cairn/internal/github"
	"github.com/ken8203/cairn/internal/session"
	"github.com/ken8203/cairn/internal/trail"
	"github.com/ken8203/cairn/internal/worker"
)

func TestMain(m *testing.M) {
	// Git exports these to hooks and `rebase -x`; left set, the tests' git calls
	// would act on that repository instead of their temp ones (#22).
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX"} {
		os.Unsetenv(k)
	}
	os.Exit(m.Run())
}

// newApp points the views at temp state and cache dirs, with a Rex that knows no titles
// and a GitHub that knows only the PRs given.
func newApp(t *testing.T, known map[string]github.PR) App {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state", "cairn")
	return App{
		Sessions: session.Store{Dir: state, Trails: trail.Store{Dir: filepath.Join(state, "trails")}, Tab: func() string { return "" }, Label: func() string { return "" }},
		Cache: github.Cache{Dir: filepath.Join(dir, "cache", "cairn"), TTL: time.Minute, Query: func(urls []string) (map[string]github.PR, error) {
			got := map[string]github.PR{}
			for _, u := range urls {
				if p, ok := known[u]; ok {
					got[u] = p
				}
			}
			return got, nil
		}},
		Workers: worker.Cache{Dir: filepath.Join(dir, "cache", "cairn"), TTL: time.Minute, Query: func(string, []string) (map[string]worker.Status, error) {
			return nil, errors.New("no Rex")
		}},
		Title: func(string) string { return "" },
	}
}

func writeTrail(t *testing.T, a App, name, content string) {
	t.Helper()
	if err := os.MkdirAll(a.Sessions.Trails.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.Sessions.Trails.File(name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTrail(t *testing.T, a App, name string) string {
	t.Helper()
	b, err := os.ReadFile(a.Sessions.Trails.File(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// touch records PRs the session touched without authoring them.
func touch(t *testing.T, a App, key string, urls ...string) {
	t.Helper()
	for _, u := range urls {
		if err := a.Sessions.Record(key, u, false, "", session.Place{}); err != nil {
			t.Fatal(err)
		}
	}
}

func pointTo(t *testing.T, a App, pane, key string) {
	t.Helper()
	if err := a.Sessions.NotePane(key, pane); err != nil {
		t.Fatal(err)
	}
}

func TestShortRef(t *testing.T) {
	if got := shortRef("o/r#5"); got != "r#5" {
		t.Errorf("shortRef = %q", got)
	}
}

func TestStatuslineFollowsPaneSession(t *testing.T) {
	a := newApp(t, nil)
	writeTrail(t, a, "b", "# b\n\n- [ ] beta\n")
	a.Sessions.Bind("s2", "b")
	a.Sessions.NotePane("s2", "p1")
	if got := a.Statusline(a.Find("", "p1", "")); got != "b 0/1 · ▶ beta" {
		t.Errorf("statusline = %q", got)
	}
}

func TestOwnersAcrossSessions(t *testing.T) {
	url, mine := "https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2"
	a := newApp(t, nil)
	var asked atomic.Int32
	a.Title = func(pane string) string {
		asked.Add(1)
		return map[string]string{"pa": "Pane A", "pb": "Pane B"}[pane]
	}
	for _, s := range []string{"s2", "s3", "s4", "s5"} {
		touch(t, a, s, url)
	}
	touch(t, a, "s1", mine)
	pointTo(t, a, "pa", "s2")
	pointTo(t, a, "pb", "s3")
	pointTo(t, a, "gone", "s4") // a pane its host no longer knows
	pointTo(t, a, "idle", "s9") // a pane whose session touched nothing here
	// s5 last ran in no pane.
	b := &board{key: "s1", touched: []string{mine}, steps: []step{{Step: trail.Step{Kind: trail.PRStep, Value: url}}, {Step: trail.Step{Kind: trail.PRStep, Value: mine}}}}
	a.readOwners(b)
	if got := b.owners[url]; got != "Pane A, Pane B" || b.owners[mine] != "" {
		t.Errorf("owners = %q", b.owners)
	}
	if asked.Load() != 3 {
		t.Errorf("asked for %d titles", asked.Load())
	}

	// With only its own PRs on the trail, nobody is asked.
	asked.Store(0)
	b = &board{key: "s1", touched: []string{mine}, steps: []step{{Step: trail.Step{Kind: trail.PRStep, Value: mine}}}}
	a.readOwners(b)
	if asked.Load() != 0 || b.owners != nil {
		t.Errorf("asked %d times for %q", asked.Load(), b.owners)
	}
}

func TestListCountsSessions(t *testing.T) {
	a := newApp(t, nil)
	writeTrail(t, a, "t", "# t\n\n- [ ] x\n")
	writeTrail(t, a, "u", "# u\n\n- [ ] y\n")
	for _, s := range []string{"s1", "s2"} {
		a.Sessions.Bind(s, "t")
	}
	a.Sessions.Bind("s3", "u")
	touch(t, a, "s4", "https://github.com/o/r/pull/1")
	out := a.List(false)
	if !strings.Contains(out, dim("2 session(s)")) || !strings.Contains(out, dim("1 session(s)")) || strings.Contains(out, "pane") {
		t.Errorf("ls:\n%s", out)
	}
}

func TestListHidesFinished(t *testing.T) {
	a := newApp(t, map[string]github.PR{
		"https://github.com/o/r/pull/1": {Number: 1, State: "MERGED"},
		"https://github.com/o/r/pull/2": {Number: 2, State: "CLOSED"},
	})
	writeTrail(t, a, "shipped", "# shipped\n\n- [ ] o/r#1\n- [ ] o/r#2\n- [x] release\n")
	writeTrail(t, a, "ticked", "# ticked\n\n- [x] release\n")
	writeTrail(t, a, "open", "# open\n\n- [x] release\n- [ ] flag\n")
	writeTrail(t, a, "empty", "# empty\n\n## Notes\n")
	// A PR never fetched, as one GitHub doesn't know, isn't done.
	writeTrail(t, a, "unfetched", "# unfetched\n\n- [ ] o/r#404\n")

	listed := func(out string) []string {
		var names []string
		for line := range strings.Lines(ansi.Strip(out)) {
			if name, _, ok := strings.Cut(line, " "); ok && name != "finished" {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		return names
	}
	out := a.List(false)
	if got := listed(out); !slices.Equal(got, []string{"empty", "open", "unfetched"}) {
		t.Errorf("ls shows %q", got)
	}
	if !strings.HasSuffix(ansi.Strip(out), "\nfinished trails hidden: 2 (`cairn ls --all` shows them)\n") {
		t.Errorf("ls:\n%s", out)
	}
	out = a.List(true)
	if got := listed(out); !slices.Equal(got, []string{"empty", "open", "shipped", "ticked", "unfetched"}) || strings.Contains(out, "hidden") {
		t.Errorf("ls --all:\n%s", out)
	}
}

func TestRenderLinksRefOnly(t *testing.T) {
	base, stacked := "https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2"
	a := newApp(t, map[string]github.PR{
		base:    {Number: 1, State: "OPEN", Head: "api"},
		stacked: {Number: 2, State: "OPEN", Base: "api"},
	})
	writeTrail(t, a, "t", "# t\n\n- [ ] o/r#1\n- [ ] o/r#2\n")
	a.Sessions.Bind("s1", "t")
	line := render(a.gather(a.Find("s1", "", ""), false), 0, nil).lines[3]
	want := "└ \x1b]8;;" + stacked + "\x1b\\\x1b[34;4mr#2\x1b[24;59;39m\x1b]8;;\x1b\\"
	if !strings.Contains(line, want) {
		t.Errorf("got %q, want it to contain %q", line, want)
	}
}

func TestRenderChipsAndFailingCI(t *testing.T) {
	ok, failing := "https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2"
	a := newApp(t, map[string]github.PR{
		ok:      {Number: 1, State: "MERGED", CI: "pass"},
		failing: {Number: 2, State: "OPEN", CI: "fail"},
	})
	writeTrail(t, a, "t", "# t\n\n- [ ] o/r#1\n- [ ] o/r#2\n")
	a.Sessions.Bind("s1", "t")
	lines := render(a.gather(a.Find("s1", "", ""), false), 0, nil).lines
	if !strings.Contains(lines[2], "\x1b[38;2;255;255;255;48;2;130;80;223m merged \x1b[0m ") || !strings.Contains(lines[2], "\x1b[34;4mr#1") {
		t.Errorf("merged row %q", lines[2])
	}
	// A failing CI curls the ref's underline red; the chip, in GitHub's colors, pads to the
	// widest state.
	if !strings.Contains(lines[3], "\x1b[34;4:3;58:5:1mr#2") || !strings.Contains(lines[3], "\x1b[38;2;255;255;255;48;2;31;136;61m open \x1b[0m   ") {
		t.Errorf("failing row %q", lines[3])
	}
}

func TestNoteLines(t *testing.T) {
	url := "https://github.com/acme/web/pull/45"
	got := noteLines("- 2026-11-02 waiting on "+url+" and design review", 34)
	want := []string{
		"  " + dim("11-02") + "  waiting on \x1b]8;;" + url + "\x1b\\\x1b[4:4mweb#45\x1b[24m\x1b]8;;\x1b\\ and",
		"         design review",
	}
	if !slices.Equal(got, want) {
		t.Errorf("noteLines =\n%q\nwant\n%q", got, want)
	}
	if got := noteLines("- loose note", 0); !slices.Equal(got, []string{"  - loose note"}) {
		t.Errorf("undated note = %q", got)
	}
}

func TestRenderWideTitles(t *testing.T) {
	url := "https://github.com/o/r/pull/1"
	a := newApp(t, map[string]github.PR{url: {Number: 1, State: "OPEN", CI: "none", Title: strings.Repeat("修正登入流程", 10)}})
	writeTrail(t, a, "t", "# t\n\n- [ ] o/r#1\n")
	a.Sessions.Bind("s1", "t")
	const width = 60
	line := render(a.gather(a.Find("s1", "", ""), false), width, nil).lines[2]
	if w := ansi.StringWidth(line); w > width || !strings.HasSuffix(line, "…") {
		t.Errorf("%d columns: %q", w, line)
	}
}

func TestData(t *testing.T) {
	const (
		base    = "https://github.com/o/r/pull/1"
		stacked = "https://github.com/o/r/pull/2"
		other   = "https://github.com/o/s/pull/3"
		unknown = "https://github.com/o/s/pull/4"
	)
	a := newApp(t, map[string]github.PR{
		base:    {Number: 1, State: "MERGED", CI: "pass", Title: "Add API", Head: "api"},
		stacked: {Number: 2, State: "OPEN", Draft: true, CI: "pending", Title: "Use API", Base: "api"},
		other:   {Number: 3, State: "OPEN", CI: "fail", Title: "Side fix"},
	})
	var spawned []string
	a.Spawn = func(args ...string) error { spawned = args; return nil }
	a.Cache.Fetch([]string{base, stacked, other})

	writeTrail(t, a, "t", "# t\n\n- [ ] o/r#1\n- [ ] o/r#2\n- [x] release\n- [ ] flag\n\n## Notes\n\n- 11-02 waiting\n")
	a.Sessions.Bind("s1", "t")
	touch(t, a, "s1", stacked, other)
	b, err := json.Marshal(a.Data(a.Find("s1", "", "")))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"trail":{"name":"t","done":2,"total":4,"steps":[` +
		`{"n":1,"kind":"pr","done":true,"ref":"o/r#1","url":"` + base + `","title":"Add API","state":"merged","ci":"pass"},` +
		`{"n":2,"kind":"pr","done":false,"ref":"o/r#2","url":"` + stacked + `","title":"Use API","state":"draft","ci":"pending","stacked_on":"o/r#1"},` +
		`{"n":3,"kind":"text","text":"release","done":true},` +
		`{"n":4,"kind":"text","text":"flag","done":false}],` +
		`"notes":["11-02 waiting"]},"via":"session",` +
		`"prs":[{"ref":"o/s#3","url":"` + other + `","title":"Side fix","state":"open","ci":"fail"}]}`
	if string(b) != want {
		t.Errorf("got\n%s\nwant\n%s", b, want)
	}
	if spawned != nil {
		t.Errorf("refreshed fresh PRs: %q", spawned)
	}

	// Without a trail: null, and the touched PRs, refreshing the one never fetched in the
	// background.
	touch(t, a, "s2", unknown)
	b, _ = json.Marshal(a.Data(a.Find("s2", "", "")))
	if want := `{"trail":null,"prs":[{"ref":"o/s#4","url":"` + unknown + `","state":"unknown","ci":"none"}]}`; string(b) != want {
		t.Errorf("got %s", b)
	}
	if len(spawned) == 0 || spawned[0] != "__refresh" {
		t.Errorf("spawned %q", spawned)
	}
	b, _ = json.Marshal(a.Data(a.Find("s3", "", "")))
	if string(b) != `{"trail":null,"prs":[]}` {
		t.Errorf("got %s", b)
	}
}

func TestShowFoundByFolder(t *testing.T) {
	a := newApp(t, nil)
	writeTrail(t, a, "t", "# t\n\n- [ ] x\n")
	f := session.Found{Key: "s1", Trail: "t", Via: "dir", Place: session.Place{Dir: "/w/cairn", Repo: "o/cairn", Branch: "feat/x"}}
	got := a.Show(f, 0)
	if len(got) < 3 || got[1] != dim("found by folder: cairn on feat/x — `cairn use t` to join") || got[2] != "" {
		t.Errorf("show:\n%s", strings.Join(got, "\n"))
	}
	b, _ := json.Marshal(a.Data(f))
	if !strings.Contains(string(b), `"via":"dir"`) {
		t.Errorf("data = %s", b)
	}
	f.Via = "session"
	if got := a.Show(f, 0); got[1] != "" {
		t.Errorf("own trail says %q", got[1])
	}
}

// When the panel's folder has no trail, as Rex's own folder for an init.lua action, the
// folder of the program in the pane is asked.
func TestFindPaneDir(t *testing.T) {
	url := trail.URL("o/r#1")
	a := newApp(t, map[string]github.PR{url: {Number: 1, State: "OPEN", Head: "feat/x"}})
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
	writeTrail(t, a, "t", "# t\n\n- [ ] o/r#1\n")
	a.Cache.Fetch([]string{url})

	elsewhere := t.TempDir()
	if f := a.findPane("p1", elsewhere); f.Trail != "" {
		t.Errorf("without Dir: %+v", f)
	}
	var asked []string
	a.Dir = func(pane string) string { asked = append(asked, pane); return repo }
	if f := a.findPane("p1", elsewhere); f.Trail != "t" || f.Via != "dir" {
		t.Errorf("from the pane's folder: %+v", f)
	}
	// A trail the panel's folder finds wins, without asking the pane.
	asked = nil
	if f := a.findPane("p1", repo); f.Trail != "t" || len(asked) != 0 {
		t.Errorf("from the panel's folder: %+v, asked %q", f, asked)
	}
}
