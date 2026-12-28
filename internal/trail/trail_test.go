package trail

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func writeTrail(t *testing.T, s Store, name, content string) {
	t.Helper()
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.File(name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTrail(t *testing.T, s Store, name string) string {
	t.Helper()
	b, err := os.ReadFile(s.File(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const sample = `# t

- [ ] o/r#1
- [x] release
- [ ] flag on

## Notes

- 11-02 hi
`

func TestAdd(t *testing.T) {
	tests := []struct {
		name, before string
		next         bool
		args         []string
		want         string
	}{
		{"at the end", sample, false, []string{"deploy"},
			"# t\n\n- [ ] o/r#1\n- [x] release\n- [ ] flag on\n- [ ] deploy\n\n## Notes\n\n- 11-02 hi\n"},
		{"next ahead of the first unfinished step", sample, true, []string{"o/r#9"},
			"# t\n\n- [ ] o/r#1\n- [x] release\n- [ ] o/r#9\n- [ ] flag on\n\n## Notes\n\n- 11-02 hi\n"},
		{"next behind an open PR, ahead of planned work", "# t\n\n- [ ] o/r#9\n- [ ] plan\n", true, []string{"o/r#10"},
			"# t\n\n- [ ] o/r#9\n- [ ] o/r#10\n- [ ] plan\n"},
		{"next with no planned work at the end", "# t\n\n- [ ] o/r#9\n", true, []string{"o/r#10"},
			"# t\n\n- [ ] o/r#9\n- [ ] o/r#10\n"},
		{"before notes", "# t\n\n## Notes\n\n- 11-02 hi\n", false, []string{"a", "b"},
			"# t\n\n- [ ] a\n- [ ] b\n\n## Notes\n\n- 11-02 hi\n"},
		{"other text before notes is kept", "# t\n\nfor the v2 launch\n\n## Notes\n", false, []string{"a"},
			"# t\n\nfor the v2 launch\n\n- [ ] a\n\n## Notes\n"},
		{"no steps and no notes", "# t\n", false, []string{"a"},
			"# t\n\n- [ ] a\n"},
		{"a PR the trail has is not added again", sample, false, []string{"o/r#1", "https://github.com/o/r/pull/1/files", "release", "o/r#9", "o/r#9"},
			"# t\n\n- [ ] o/r#1\n- [x] release\n- [ ] flag on\n- [ ] release\n- [ ] o/r#9\n\n## Notes\n\n- 11-02 hi\n"},
		{"URL as a ref, control characters stripped", sample, false, []string{"https://github.com/o/r/pull/9/files", "be\x07ll\x1b"},
			"# t\n\n- [ ] o/r#1\n- [x] release\n- [ ] flag on\n- [ ] o/r#9\n- [ ] bell\n\n## Notes\n\n- 11-02 hi\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Store{Dir: t.TempDir()}
			writeTrail(t, s, "t", tt.before)
			if err := s.Add("t", tt.next, tt.args...); err != nil {
				t.Fatal(err)
			}
			if got := readTrail(t, s, "t"); got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestAddNothingNew(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	writeTrail(t, s, "t", sample)
	before := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(s.File("t"), before, before); err != nil {
		t.Fatal(err)
	}
	if err := s.Add("t", false, "o/r#1"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(s.File("t"))
	if err != nil || !fi.ModTime().Equal(before) || readTrail(t, s, "t") != sample {
		t.Errorf("rewritten at %v: %q", fi.ModTime(), readTrail(t, s, "t"))
	}
}

func TestAddCreatesTrail(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Add("new", false, "first"); err != nil {
		t.Fatal(err)
	}
	if got, want := readTrail(t, s, "new"), "# new\n\n- [ ] first\n\n## Notes\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestAddConcurrently(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	writeTrail(t, s, "t", sample)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if err := s.Add("t", false, fmt.Sprintf("step %d", i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got := readTrail(t, s, "t")
	for i := range 20 {
		if !strings.Contains(got, fmt.Sprintf("- [ ] step %d\n", i)) {
			t.Errorf("step %d lost", i)
		}
	}
}

func TestSetTicked(t *testing.T) {
	rows := []string{
		"[ ] o/r#1",
		"[x] release",
		"[ ] release",
		"[ ] write the release notes",
		"[ ] enable FLAG on staging",
		"[ ] enable FLAG on production",
		"[x] worker devbox/flags",
		"[ ] worker devbox/flags",
		"[ ] worker devbox/api",
	}
	content := func(rows []string) string { return "# t\n\n- " + strings.Join(rows, "\n- ") + "\n\n## Notes\n" }
	for _, tt := range []struct {
		step    string
		ticked  bool
		row     int
		changed bool
		err     string
	}{
		{step: "3", ticked: true, row: 3, changed: true},
		{step: "2", ticked: true, row: 2},
		{step: "2", ticked: false, row: 2, changed: true},
		{step: "3", ticked: false, row: 3},
		{step: "release", ticked: true, row: 3, changed: true},
		{step: "release", ticked: false, row: 2, changed: true},
		{step: "notes", ticked: true, row: 4, changed: true},
		{step: "on staging", ticked: true, row: 5, changed: true},
		{step: "devbox/flags", ticked: true, row: 8, changed: true},
		{step: "devbox/flags", ticked: false, row: 7, changed: true},
		{step: "devbox/api", ticked: false, row: 9},
		{step: "FLAG", ticked: true, err: `"FLAG" matches several steps: 5 "enable FLAG on staging", 6 "enable FLAG on production"`},
		{step: "api", ticked: true, err: `no step "api"; name a worker as <host>/<name>: 9 "worker devbox/api"`},
		{step: "worker devbox/api", ticked: true, err: `no step "worker devbox/api"; name a worker as <host>/<name>: 9 "worker devbox/api"`},
		{step: "o/r#1", ticked: true, err: `no step "o/r#1"`},
		{step: "Release", ticked: true, err: `no step "Release"`},
		{step: "1", ticked: true, err: "step 1 is a PR; it ticks itself once merged"},
		{step: "1", ticked: false, err: "step 1 is a PR; it ticks itself once merged"},
		{step: "0", ticked: true, err: "no step 0"},
		{step: "10", ticked: true, err: "no step 10"},
		{step: "99999999999999999999", ticked: true, err: "no step 99999999999999999999"},
	} {
		s := Store{Dir: t.TempDir()}
		writeTrail(t, s, "t", content(rows))
		row, changed, err := s.SetTicked("t", tt.step, tt.ticked)
		want := slices.Clone(rows)
		if tt.err != "" {
			if err == nil || err.Error() != tt.err {
				t.Errorf("%q: err = %v, want %q", tt.step, err, tt.err)
			}
		} else {
			text := rows[tt.row-1][len("[ ] "):]
			if err != nil || row != (Row{N: tt.row, Text: text}) || changed != tt.changed {
				t.Errorf("%q: got %+v, %v, %v", tt.step, row, changed, err)
			}
			if tt.ticked {
				want[tt.row-1] = "[x] " + text
			} else {
				want[tt.row-1] = "[ ] " + text
			}
		}
		if got := readTrail(t, s, "t"); got != content(want) {
			t.Errorf("%q %v:\n%s", tt.step, tt.ticked, got)
		}
	}
}

func TestSetStep(t *testing.T) {
	const twins = "- [ ] o/r#1\n- [ ] smoke test\n- [x] release\n- [ ] smoke test\n- [ ] worker devbox/a"
	for _, tt := range []struct {
		id     StepID
		ticked bool
		want   string
	}{
		{StepID{"smoke test", 0}, true, "- [ ] o/r#1\n- [x] smoke test\n- [x] release\n- [ ] smoke test\n- [ ] worker devbox/a"},
		{StepID{"smoke test", 1}, true, "- [ ] o/r#1\n- [ ] smoke test\n- [x] release\n- [x] smoke test\n- [ ] worker devbox/a"},
		{StepID{"release", 0}, false, "- [ ] o/r#1\n- [ ] smoke test\n- [ ] release\n- [ ] smoke test\n- [ ] worker devbox/a"},
		{StepID{"worker devbox/a", 0}, true, "- [ ] o/r#1\n- [ ] smoke test\n- [x] release\n- [ ] smoke test\n- [x] worker devbox/a"},
		{StepID{"release", 0}, true, twins},
		{StepID{"smoke test", 2}, true, twins},
		{StepID{"smoke", 0}, true, twins},
		{StepID{"https://github.com/o/r/pull/1", 0}, true, twins},
	} {
		s := Store{Dir: t.TempDir()}
		writeTrail(t, s, "t", "# t\n\n"+twins+"\n\n## Notes\n")
		if err := s.SetStep("t", tt.id, tt.ticked); err != nil {
			t.Fatal(err)
		}
		if got := readTrail(t, s, "t"); got != "# t\n\n"+tt.want+"\n\n## Notes\n" {
			t.Errorf("%+v %v:\n%s", tt.id, tt.ticked, got)
		}
	}
}

func TestLink(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	writeTrail(t, s, "t", "# t\n\n- [x] open the PR\n- [ ] release\n- [ ] o/r#7\n\n## Notes\n")
	if row, err := s.Link("t", "1", "o/r#7"); err != nil || row != (Row{N: 1, Text: "open the PR"}) {
		t.Fatal(row, err)
	}
	if got, want := readTrail(t, s, "t"), "# t\n\n- [ ] o/r#7\n- [ ] release\n\n## Notes\n"; got != want {
		t.Errorf("got\n%s", got)
	}
	for step, want := range map[string]string{
		"1":           "step 1 is already a PR",
		"5":           "no step 5",
		"open the PR": `no step "open the PR"`,
	} {
		if _, err := s.Link("t", step, "o/r#8"); err == nil || err.Error() != want {
			t.Errorf("%q: %v", step, err)
		}
	}

	writeTrail(t, s, "u", "# u\n\n- [ ] o/r#8\n- [x] ship it\n- [ ] worker devbox/a\n\n## Notes\n")
	if row, err := s.Link("u", "ship it", "o/r#8"); err != nil || row != (Row{N: 1, Text: "ship it"}) {
		t.Fatal(row, err)
	}
	if row, err := s.Link("u", "devbox/a", "o/r#9"); err != nil || row != (Row{N: 2, Text: "worker devbox/a"}) {
		t.Fatal(row, err)
	}
	if got, want := readTrail(t, s, "u"), "# u\n\n- [ ] o/r#8\n- [ ] o/r#9\n\n## Notes\n"; got != want {
		t.Errorf("got\n%s", got)
	}
}

func TestLinkRunTwice(t *testing.T) {
	for _, tt := range []struct {
		rows, after, err string
	}{
		{
			rows:  "- [ ] release\n- [ ] announce release",
			after: "- [ ] o/r#7\n- [ ] announce release",
			err:   `no step "release"; link takes a step's whole text: 2 "announce release"`,
		},
		{
			rows:  "- [x] release\n- [ ] release",
			after: "- [x] release\n- [ ] release",
			err:   `"release" is on several steps, link one by its number: 1 "release", 2 "release"`,
		},
	} {
		s := Store{Dir: t.TempDir()}
		writeTrail(t, s, "t", "# t\n\n"+tt.rows+"\n\n## Notes\n")
		s.Link("t", "release", "o/r#7")
		if _, err := s.Link("t", "release", "o/r#7"); err == nil || err.Error() != tt.err {
			t.Errorf("%q: err = %v", tt.rows, err)
		}
		if got, want := readTrail(t, s, "t"), "# t\n\n"+tt.after+"\n\n## Notes\n"; got != want {
			t.Errorf("%q:\n%s", tt.rows, got)
		}
	}
}

func TestMissingTrail(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	_, _, tick := s.SetTicked("t", "1", true)
	_, link := s.Link("t", "1", "o/r#9")
	for name, err := range map[string]error{"tick": tick, "link": link} {
		if err == nil || err.Error() != "t: no such trail" {
			t.Errorf("%s on a missing trail: %v", name, err)
		}
	}
	if _, err := os.Stat(s.File("t")); err == nil {
		t.Error("created the trail")
	}
}

func TestNote(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	writeTrail(t, s, "t", "# t\n\n## Notes\n")
	for _, n := range []string{"2026-11-05 dated", "11-05 old", "12-01", "plain\x1b[31m", "1-2 not a date", "26-11-05 short year"} {
		if err := s.Note("t", n); err != nil {
			t.Fatal(err)
		}
	}
	today := time.Now().Format(time.DateOnly)
	want := "# t\n\n## Notes\n- 2026-11-05 dated\n- 11-05 old\n- 12-01\n- " + today + " plain[31m\n- " + today + " 1-2 not a date\n- " + today + " 26-11-05 short year\n"
	if got := readTrail(t, s, "t"); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestStepsAndNotes(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	writeTrail(t, s, "t", "# t\n\n- [ ] o/r#1 with words\n- [X] done\nnot a step\n- [ ] \x07bell\n\n## Notes\n\n- a\x07\n  \n- b\n")
	want := []Step{
		{Kind: PRStep, Value: "https://github.com/o/r/pull/1"},
		{Kind: TextStep, Ticked: true, Value: "done"},
		{Kind: TextStep, Value: "\x07bell"},
	}
	steps, notes := s.Load("t")
	if !slices.Equal(steps, want) {
		t.Errorf("steps = %+v", steps)
	}
	if !slices.Equal(notes, []string{"- a", "- b"}) {
		t.Errorf("notes = %q", notes)
	}
}

func TestWorkerSteps(t *testing.T) {
	for line, want := range map[string]Worker{
		"worker outpost/ds-claims":     {Host: "outpost", Name: "ds-claims"},
		"worker dev.box_1/fix.login_2": {Host: "dev.box_1", Name: "fix.login_2"},
	} {
		if got, ok := ParseWorker(line); !ok || got != want || got.Step() != line {
			t.Errorf("ParseWorker(%q) = %+v, %v", line, got, ok)
		}
	}
	s := Store{Dir: t.TempDir()}
	text := []string{
		"worker outpost", "worker outpost/", "worker /x", "worker outpost/a/b",
		"worker outpost/x y", "worker outpost/x ", "worker  outpost/x", "Worker outpost/x",
		"ask worker outpost/x", "worker me@outpost/x", "worker outpost:7297/x",
	}
	writeTrail(t, s, "t", "# t\n\n- [x] worker outpost/ds\n- [ ] "+strings.Join(text, "\n- [ ] ")+"\n")
	steps, _ := s.Load("t")
	want := Step{Kind: WorkerStep, Ticked: true, Value: "worker outpost/ds", Worker: Worker{Host: "outpost", Name: "ds"}}
	if len(steps) != len(text)+1 || steps[0] != want {
		t.Fatalf("steps = %+v", steps)
	}
	for _, st := range steps[1:] {
		if st.Kind != TextStep {
			t.Errorf("%q is a %s step", st.Value, st.Kind)
		}
	}
	if _, _, err := s.SetTicked("t", "1", false); err != nil {
		t.Fatal(err)
	}
	if steps, _ := s.Load("t"); steps[0].Ticked {
		t.Errorf("still ticked: %+v", steps[0])
	}
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"checkout-v2": true,
		"1.4_release": true,
		"a":           true,
		"-flag":       false,
		".hidden":     false,
		"_wip":        false,
		"..":          false,
		"a b":         false,
		"a/b":         false,
		"":            false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v", name, got)
		}
	}
}

func TestLeadingURLs(t *testing.T) {
	const a, b = "https://github.com/acme/api/pull/1", "https://github.com/acme/web/pull/2"
	for in, want := range map[string][]string{
		a:                      {a},
		a + " " + b + ": done": {a, b},
		b + ", " + a:           {b, a},
		a + "," + b:            {a, b},
		a + " @ 3f2a1c9, " + b: {a},
		a + "/files " + b:      {a},
		a + b:                  {a},
		"see " + a:             nil,
		"":                     nil,
	} {
		if got := LeadingURLs(in); !slices.Equal(got, want) {
			t.Errorf("LeadingURLs(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRefs(t *testing.T) {
	for in, want := range map[string]string{
		"o/r#12":                                 "o/r#12",
		"o.x/r-y_z#3 trailing":                   "o.x/r-y_z#3",
		"https://github.com/o/r/pull/5":          "o/r#5",
		"https://github.com/o/r/pull/5/files":    "o/r#5",
		"https://gitlab.com/o/r/pull/5":          "",
		"#12":                                    "",
		"o/r":                                    "",
		"release api":                            "",
		"https://github.com/o/r/issues/5":        "",
		"https://github.com/o/r/pull/notanumber": "",
	} {
		if got := ParseRef(in); got != want {
			t.Errorf("ParseRef(%q) = %q, want %q", in, got, want)
		}
	}
	if got := URL("o/r#5"); got != "https://github.com/o/r/pull/5" {
		t.Errorf("URL = %q", got)
	}
	if got := Ref("https://github.com/o/r/pull/5"); got != "o/r#5" {
		t.Errorf("Ref = %q", got)
	}
}

func TestLockOutlivesRemoval(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".t.lock")
	unlock, err := Lock(file)
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan func(), 1)
	go func() {
		u, err := Lock(file)
		if err != nil {
			t.Error(err)
		}
		waited <- u
	}()
	time.Sleep(50 * time.Millisecond) // let it block on the file about to go
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	unlock()
	defer (<-waited)()
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Errorf("a later locker got in beside the waiter: %v", err)
	}
}
