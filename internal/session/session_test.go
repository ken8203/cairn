package session

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

func TestMain(m *testing.M) {
	// Git exports these to hooks and `rebase -x`; left set, the tests' git calls
	// would act on that repository instead of their temp ones (#22).
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX"} {
		os.Unsetenv(k)
	}
	os.Exit(m.Run())
}

func newStore(t *testing.T) Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "cairn")
	return Store{Dir: dir, Trails: trail.Store{Dir: filepath.Join(dir, "trails")}, Tab: func() string { return "" }, Label: func() string { return "" }}
}

func TestAgentAndPane(t *testing.T) {
	tests := []struct {
		codex, claude, block, agent, pane string
	}{
		{"", "", "", "", ""},
		{"", "", "block:b1", "", "rex-b1"},
		{"", "c1", "", "c1", ""},
		{"", "c1", "block:b1", "c1", "rex-b1"},
		{"x1", "", "", "x1", ""},
		{"x1", "", "block:b1", "x1", "rex-b1"},
		{"x1", "c1", "", "x1", ""},
		{"x1", "c1", "block:b1", "x1", "rex-b1"},
		{"../x", "c1", "block:../b", "c1", ""},
	}
	for _, k := range []string{"HC_TERMINAL_ID"} {
		t.Setenv(k, "")
	}
	for _, tt := range tests {
		t.Setenv("CODEX_THREAD_ID", tt.codex)
		t.Setenv("CLAUDE_CODE_SESSION_ID", tt.claude)
		t.Setenv("REX_BLOCK", tt.block)
		if agent, pane := Agent(), Pane(); agent != tt.agent || pane != tt.pane {
			t.Errorf("%+v: got %q, %q", tt, agent, pane)
		}
	}
}

func TestNotePane(t *testing.T) {
	s := newStore(t)
	if err := s.NotePane("s1", "p1"); err != nil {
		t.Fatal(err)
	}
	if got := readName(s.pointerFile("p1")); got != "s1" {
		t.Fatalf("pointer = %q", got)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(s.pointerFile("p1"), old, old)
	if err := s.NotePane("s1", "p1"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(s.pointerFile("p1")); !fi.ModTime().Equal(old) {
		t.Error("rewrote a current pointer")
	}

	s.NotePane("s2", "p1")
	if got := readName(s.pointerFile("p1")); got != "s2" {
		t.Errorf("pointer = %q after a new session", got)
	}

	s.NotePane("s3", "")
	if files := s.pointers(); len(files) != 1 {
		t.Errorf("pointers = %q outside a pane", files)
	}
}

func TestNoteHooked(t *testing.T) {
	s := newStore(t)
	if s.Hooked("s1") {
		t.Fatal("hooked before the hook ran")
	}
	expired := time.Now().Add(-stateTTL - time.Hour)
	for _, key := range []string{"old", "s1"} {
		if err := s.NoteHooked(key); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(filepath.Join(s.hookedDir(), key), expired, expired)
	}

	for _, key := range []string{"s1", "s2"} {
		if err := s.NoteHooked(key); err != nil {
			t.Fatal(err)
		}
	}
	if s.Hooked("old") || !s.Hooked("s1") || !s.Hooked("s2") {
		t.Errorf("old %v, s1 %v, s2 %v", s.Hooked("old"), s.Hooked("s1"), s.Hooked("s2"))
	}
}

func TestNotePaneExpires(t *testing.T) {
	s := newStore(t)
	for _, p := range []string{"old", "kept", "recent"} {
		s.NotePane("s1", p)
	}
	expired := time.Now().Add(-stateTTL - time.Hour)
	os.Chtimes(s.pointerFile("old"), expired, expired)
	os.Chtimes(s.pointerFile("kept"), expired, expired)

	if err := s.NotePane("s1", "kept"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(s.pointerFile("kept")); time.Since(fi.ModTime()) > time.Minute {
		t.Error("a pointer in use was not touched")
	}
	if _, err := os.Stat(s.pointerFile("old")); err != nil {
		t.Error("expired before any pointer was written")
	}

	if err := s.NotePane("s2", "new"); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range s.pointers() {
		got = append(got, filepath.Base(f))
	}
	if !slices.Equal(got, []string{"kept", "new", "recent"}) {
		t.Errorf("pointers = %q", got)
	}
}

func TestSessionFile(t *testing.T) {
	s := newStore(t)
	if err := s.Record("s1", "https://github.com/o/r/pull/1", false, "", Place{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(s.sessionFile("s1"))
	if !regexp.MustCompile(`^\{"trail":null,"prs":\["https://github.com/o/r/pull/1"\],"places":\[\],"updated":"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}(Z|[+-][0-9:]{5})"\}\n$`).Match(b) {
		t.Errorf("file = %s", b)
	}
	if err := s.Bind("s1", "t"); err != nil {
		t.Fatal(err)
	}
	if got, urls := s.Trail("s1"), s.URLs("s1"); got != "t" || !slices.Equal(urls, []string{"https://github.com/o/r/pull/1"}) {
		t.Errorf("trail %q, prs %q", got, urls)
	}
	if s.Trail("nobody") != "" || s.URLs("nobody") != nil {
		t.Error("a session without a file has state")
	}
}

func TestSessionConcurrentWrites(t *testing.T) {
	s := newStore(t)
	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			if err := s.Record("s1", fmt.Sprintf("https://github.com/o/r/pull/%d", i), false, "", Place{}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Go(func() {
		if err := s.Bind("s1", "t"); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	if got := len(s.URLs("s1")); got != n || s.Trail("s1") != "t" {
		t.Errorf("%d PRs, trail %q", got, s.Trail("s1"))
	}
}

func TestClaim(t *testing.T) {
	s := newStore(t)
	const key = "0123456789abcdef"
	label := " My Session: v2! "
	s.Label = func() string { return label }

	for _, want := range []string{"My-Session-v2", "My-Session-v2-2", "My-Session-v2-3"} {
		got, err := s.claim(key, "")
		if err != nil || got != want {
			t.Errorf("claim = %q, %v; want %q", got, err, want)
		}
	}

	if got, _ := s.claim(key, "jay/checkout"); got != "jay-checkout" {
		t.Errorf("branch over label = %q", got)
	}
	tab := "Checkout v2"
	s.Tab = func() string { return tab }
	if got, _ := s.claim(key, "jay/checkout"); got != "Checkout-v2" {
		t.Errorf("tab over branch = %q", got)
	}
	tab = ""

	label = "///"
	os.WriteFile(s.Trails.File("jay-fix-it"), []byte("# jay-fix-it\n"), 0o644)
	if got, _ := s.claim(key, "jay/fix: it"); got != "jay-fix-it-2" {
		t.Errorf("branch name = %q", got)
	}

	if got, _ := s.claim(key, ""); got != "trail-01234567" {
		t.Errorf("key name = %q", got)
	}

	tab = ".env: fix"
	if got, _ := s.claim(key, ""); got != "env-fix" {
		t.Errorf("tab led by a dot = %q", got)
	}
	tab = "..."
	if got, _ := s.claim(key, "_wip"); got != "wip" {
		t.Errorf("branch led by an underscore = %q", got)
	}
}

func gitRepo(t *testing.T, origin, branch string) (repo, worktree string) {
	t.Helper()
	dir := t.TempDir()
	repo, worktree = filepath.Join(dir, "repo"), filepath.Join(dir, "wt")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", branch, repo)
	run("-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	if origin != "" {
		run("-C", repo, "remote", "add", "origin", origin)
	}
	run("-C", repo, "worktree", "add", "-q", "-b", "wt-branch", worktree)
	// Temp dirs may sit behind a symlink, which git resolves.
	repo, _ = filepath.EvalSymlinks(repo)
	worktree, _ = filepath.EvalSymlinks(worktree)
	return repo, worktree
}

func TestWhere(t *testing.T) {
	repo, wt := gitRepo(t, "git@github.com:o/r.git", "feat/x")
	os.MkdirAll(filepath.Join(repo, "sub"), 0o755)
	for dir, want := range map[string]Place{
		repo:                       {repo, "o/r", "feat/x"},
		filepath.Join(repo, "sub"): {repo, "o/r", "feat/x"},
		wt:                         {wt, "o/r", "wt-branch"},
	} {
		if got, ok := Where(dir); !ok || got != want {
			t.Errorf("Where(%q) = %+v, %v", dir, got, ok)
		}
	}
	for _, dir := range []string{t.TempDir(), "", filepath.Join(repo, "missing")} {
		if got, ok := Where(dir); ok {
			t.Errorf("Where(%q) = %+v", dir, got)
		}
	}

	bare, _ := gitRepo(t, "", "main")
	if got, _ := Where(bare); got.Repo != "" || got.Branch != "main" {
		t.Errorf("without origin: %+v", got)
	}
}

func TestRemoteRepo(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/o/r.git":    "o/r",
		"https://github.com/o/r":        "o/r",
		"https://github.com/o/r/":       "o/r",
		"git@github.com:o/r.git":        "o/r",
		"ssh://git@github.com/o/r.git":  "o/r",
		"ssh://git@github.com:22/o/r":   "o/r",
		"https://ghe.example.com/a/o/r": "o/r",
		"/local/path":                   "",
		"https://github.com/o":          "",
		"":                              "",
	} {
		if got := remoteRepo(url); got != want {
			t.Errorf("remoteRepo(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestRecordPlaces(t *testing.T) {
	s := newStore(t)
	a, b := Place{"/w/a", "o/r", "x"}, Place{"/w/a", "o/r", "y"}
	for _, at := range []Place{a, b, a, {}} {
		if err := s.Record("s1", "https://github.com/o/r/pull/1", false, "", at); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.load("s1").Places; !slices.Equal(got, []Place{a, b}) {
		t.Errorf("places = %+v", got)
	}
}

func TestResolveDir(t *testing.T) {
	repo, wt := gitRepo(t, "git@github.com:o/r.git", "feat/x")
	s := newStore(t)
	heads := map[string]string{}
	head := func(url string) string { return heads[url] }
	write := func(name, content string, age time.Duration) {
		t.Helper()
		os.MkdirAll(s.Trails.Dir, 0o755)
		os.WriteFile(s.Trails.File(name), []byte(content), 0o644)
		at := time.Now().Add(-age)
		os.Chtimes(s.Trails.File(name), at, at)
	}
	resolve := func(dir string) string {
		t.Helper()
		name, _ := s.ResolveDir(dir, head)
		return name
	}

	if got := resolve(repo); got != "" {
		t.Errorf("without trails: %q", got)
	}

	write("old", "# old\n\n- [ ] O/R#1\n", 2*time.Hour)
	write("other-repo", "# other-repo\n\n- [ ] o/s#2\n", 0)
	heads["https://github.com/o/s/pull/2"] = "feat/x"
	if got := resolve(repo); got != "" {
		t.Errorf("unknown head: %q", got)
	}
	heads["https://github.com/O/R/pull/1"] = "feat/x"
	if got := resolve(filepath.Join(repo)); got != "old" {
		t.Errorf("by PR head = %q", got)
	}

	write("new", "# new\n\n- [ ] free\n- [ ] o/r#3\n", time.Hour)
	heads["https://github.com/o/r/pull/3"] = "feat/x"
	if got := resolve(repo); got != "new" {
		t.Errorf("several = %q", got)
	}

	if got := resolve(wt); got != "" {
		t.Errorf("worktree without a match: %q", got)
	}
	write("w", "# w\n\n- [ ] o/q#9\n", 0)
	s.Record("s2", "https://github.com/o/q/pull/9", false, "", Place{wt, "o/r", "wt-branch"})
	if got := resolve(wt); got != "" {
		t.Errorf("a session without a trail: %q", got)
	}
	s.Record("s1", "https://github.com/o/q/pull/9", false, "", Place{wt, "o/r", "wt-branch"})
	s.Bind("s1", "w")
	if got := resolve(wt); got != "w" {
		t.Errorf("by place = %q", got)
	}
	s.Record("s1", "https://github.com/o/q/pull/9", false, "", Place{repo, "o/r", "feat/x"})
	if got := resolve(repo); got != "new" {
		t.Errorf("PR head vs place = %q", got)
	}

	if got := resolve(t.TempDir()); got != "" {
		t.Errorf("outside a repo: %q", got)
	}
}

func TestFind(t *testing.T) {
	repo, _ := gitRepo(t, "https://github.com/o/r.git", "feat/x")
	s := newStore(t)
	os.MkdirAll(s.Trails.Dir, 0o755)
	os.WriteFile(s.Trails.File("folder"), []byte("# folder\n\n- [ ] o/r#1\n"), 0o644)
	head := func(string) string { return "feat/x" }

	tests := []struct {
		name, agent, pane, dir string
		setup                  func()
		want                   Found
	}{
		{"nothing", "a1", "", "", nil, Found{Key: "a1"}},
		{"folder", "a1", "", repo, nil, Found{Key: "a1", Trail: "folder", Via: "dir", Place: Place{repo, "o/r", "feat/x"}}},
		{"pane's session", "", "p1", repo, func() { s.Bind("a2", "theirs"); s.NotePane("a2", "p1") }, Found{Key: "a2", Trail: "theirs", Via: "pane"}},
		{"pane as a session", "", "p2", repo, func() { s.Bind("p2", "human") }, Found{Key: "p2", Trail: "human", Via: "session"}},
		{"agent beats the pane", "a1", "p1", repo, func() { s.Bind("a1", "mine") }, Found{Key: "a1", Trail: "mine", Via: "session"}},
		{"agent without a trail follows the pane", "a3", "p1", repo, nil, Found{Key: "a2", Trail: "theirs", Via: "pane"}},
		{"no pane nor agent", "", "", repo, nil, Found{Trail: "folder", Via: "dir", Place: Place{repo, "o/r", "feat/x"}}},
	}
	for _, tt := range tests {
		if tt.setup != nil {
			tt.setup()
		}
		if got := s.Find(tt.agent, tt.pane, tt.dir, head); got != tt.want {
			t.Errorf("%s: got %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

func TestNotePaneHolds(t *testing.T) {
	s := newStore(t)
	s.NotePane("s1", "p1")
	var asked []string
	s.Holds = func(pane string) bool { asked = append(asked, pane); return false }
	s.NotePane("s2", "p1")
	s.NotePane("s2", "p2")
	if got := readName(s.pointerFile("p1")); got != "s1" {
		t.Errorf("p1 points at %q", got)
	}
	if _, err := os.Stat(s.pointerFile("p2")); err == nil {
		t.Error("p2 got a pointer")
	}
	s.NotePane("s1", "p1")
	old := time.Now().Add(-touchAge - time.Hour)
	os.Chtimes(s.pointerFile("p1"), old, old)
	s.NotePane("s1", "p1")
	if fi, _ := os.Stat(s.pointerFile("p1")); !fi.ModTime().Equal(old) {
		t.Error("touched a pointer its pane doesn't hold")
	}
	if want := []string{"p1", "p2", "p1"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
}

func TestRemove(t *testing.T) {
	s := newStore(t)
	for key, name := range map[string]string{"s1": "old", "s2": "old", "s3": "other"} {
		if err := s.Bind(key, name); err != nil {
			t.Fatal(err)
		}
	}
	const url = "https://github.com/acme/api/pull/1"
	at := Place{Dir: "/code/api", Repo: "acme/api", Branch: "feat/x"}
	if err := s.Record("s1", url, false, "feat/x", at); err != nil {
		t.Fatal(err)
	}
	var caches []string
	for _, kind := range []string{"reported", "asks"} {
		dir := filepath.Join(s.Dir, "cache", kind)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"old.json", ".old.lock", "other.json"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("[]"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		caches = append(caches, filepath.Join(dir, "old.json"), filepath.Join(dir, ".old.lock"))
	}
	exists := func(file string) bool { _, err := os.Stat(file); return err == nil }
	var unmarked []string
	unmark := func(name string) error { unmarked = append(unmarked, name); return nil }

	refused := errors.New("no")
	if err := s.Remove("old", func(trail.Content) error { return refused }, unmark); !errors.Is(err, refused) {
		t.Fatalf("refused: %v", err)
	}
	if s.Trail("s1") != "old" || !exists(s.Trails.File("old")) || !exists(caches[0]) || unmarked != nil {
		t.Fatal("a refused removal changed something")
	}

	allow := func(trail.Content) error { return nil }
	if err := s.Remove("old", allow, func(string) error { return refused }); !errors.Is(err, refused) || !exists(s.Trails.File("old")) {
		t.Fatalf("a removal that fails partway must leave the trail to run again: %v", err)
	}
	if err := s.Remove("old", allow, unmark); err != nil {
		t.Fatal(err)
	}
	for _, file := range append(caches, s.Trails.File("old")) {
		if exists(file) {
			t.Errorf("left %s", file)
		}
	}
	for _, kind := range []string{"reported", "asks"} {
		if !exists(filepath.Join(s.Dir, "cache", kind, "other.json")) {
			t.Errorf("removed another trail's %s", kind)
		}
	}
	if !slices.Equal(unmarked, []string{"old"}) {
		t.Errorf("unmarked %q", unmarked)
	}
	if got := s.Attached(); !maps.Equal(got, map[string]int{"other": 1}) {
		t.Errorf("attached = %v", got)
	}
	if st := s.load("s1"); st.Trail != nil || !slices.Equal(st.PRs, []string{url}) || !slices.Equal(st.Places, []Place{at}) {
		t.Errorf("detached session = %+v", st)
	}
	if b, err := os.ReadFile(s.sessionFile("s2")); err != nil || !strings.Contains(string(b), `"trail":null`) {
		t.Errorf("session file = %s, %v", b, err)
	}

	for _, name := range []string{"old", "../sessions/s3", ""} {
		if err := s.Remove(name, allow, unmark); err == nil || err.Error() != name+": no such trail" {
			t.Errorf("%q: %v", name, err)
		}
	}
	if exists(filepath.Join(s.Dir, "cache", "reported", ".old.lock")) {
		t.Error("a name that is no trail left a lock")
	}
	s.Tab = func() string { return "old" }
	if err := s.Record("s1", url, true, "", at); err != nil {
		t.Fatal(err)
	}
	if got := s.Trail("s1"); got != "old" {
		t.Errorf("new trail = %q, want the freed name", got)
	}
}

func TestRemoveWithAWriterWaiting(t *testing.T) {
	const url = "https://github.com/acme/api/pull/1"
	for name, write := range map[string]func(Store) error{
		"use":    func(s Store) error { return s.Bind("s1", "t") },
		"record": func(s Store) error { return s.Trails.Add("t", true, url) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			if _, err := s.Trails.Create("t"); err != nil {
				t.Fatal(err)
			}
			wrote := make(chan error, 1)
			during := func(trail.Content) error {
				go func() { wrote <- write(s) }()
				time.Sleep(50 * time.Millisecond) // let the writer reach the trail
				return nil
			}
			if err := s.Remove("t", during, func(string) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if err := <-wrote; err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(s.Trails.File("t")); err != nil {
				t.Fatalf("the writer's trail: %v", err)
			}
			if name == "use" && s.Trail("s1") != "t" {
				t.Errorf("session on %q", s.Trail("s1"))
			}
			if name == "record" && !slices.Equal(s.Trails.URLs("t"), []string{url}) {
				t.Errorf("trail PRs = %q", s.Trails.URLs("t"))
			}
		})
	}
}
