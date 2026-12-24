package ui

import (
	json "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ken8203/cairn/internal/trail"
	"github.com/ken8203/cairn/internal/worker"
)

func TestNeeds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		blocked := func(name, kind string, since time.Time, ticked bool) step {
			w := trail.Worker{Host: "devbox", Name: name}
			return step{
				Step:   trail.Step{Kind: trail.WorkerStep, Ticked: ticked, Value: w.Step(), Worker: w},
				status: worker.Status{State: "blocked", Kind: kind, Message: name + "?", Since: since},
			}
		}
		b := &board{name: "t", questions: []trail.Question{{Text: "merge?", Since: start}}, steps: []step{
			blocked("branch", "question", start, false),
			blocked("login", "auth", start, false),
			blocked("timeless", "question", time.Time{}, false),
			blocked("ticked", "auth", start, true),
			{Step: trail.Step{Kind: trail.WorkerStep, Value: "worker devbox/broken"}, status: worker.Status{State: "error", Since: start.Add(-time.Hour)}},
		}}
		texts := func() string {
			var out []string
			for _, n := range b.needs(time.Now()) {
				out = append(out, n.text)
			}
			return strings.Join(out, " ")
		}
		if got := texts(); got != "merge? login?" {
			t.Errorf("at once: %q", got)
		}
		time.Sleep(5*time.Minute - time.Second)
		if got := texts(); got != "merge? login?" {
			t.Errorf("before 5 minutes: %q", got)
		}
		time.Sleep(time.Second)
		if got := texts(); got != "merge? branch? login?" {
			t.Errorf("after 5 minutes: %q", got)
		}
		kind, message := blockedWorkers(b.needs(time.Now()))
		if kind != "auth" || message != "branch? (+1 more)" {
			t.Errorf("blockedWorkers = %q, %q", kind, message)
		}
	})
}

const askedTrail = "# t\n\n- [ ] worker devbox/claims\n- [ ] release\n\n## Needs you\n\n- %s may I merge acme/web#45 before the API is out?\n- which design?\n\n## Notes\n"

func needsApp(t *testing.T) App {
	t.Helper()
	a, _ := workerApp(t, map[string]worker.Status{"claims": {
		State: "blocked", Kind: "question", Message: "which\x1b]0;x\x07 branch?", Since: time.Now().Add(-12*time.Minute - time.Second),
	}})
	writeTrail(t, a, "t", strings.ReplaceAll(askedTrail, "%s", time.Now().Add(-2*time.Hour-time.Second).Format(time.RFC3339)))
	a.Sessions.NotePane("s1", "p1")
	a.WorkersRecord = func(kind, message string) string { return "<" + kind + "|" + message + ">" }
	return a
}

func TestNeedsYouViews(t *testing.T) {
	a := needsApp(t)
	f := a.Find("s1", "", "")
	lines := render(a.gather(f, false), 40, nil).lines
	want := "t  ▱▱▱▱▱▱▱▱▱▱  0/2\n\n" +
		"Needs you (3)\n" +
		"      2h  may I merge acme/web#45 before\n" +
		"          the API is out?\n" +
		"          which design?\n" +
		"     12m  devbox/claims  which]0;x\n" +
		"          branch?\n" +
		"\n" +
		"  1 ▶ ☐ devbox/claims  blocked:\n" +
		"        which]0;x branch?\n" +
		"  2   ☐ release"
	if got := plain(lines); got != want {
		t.Errorf("show:\n%s\nwant\n%s", got, want)
	}
	for _, l := range lines[2:8] {
		if !strings.Contains(l, "\x1b[1;33m") {
			t.Errorf("not bold yellow: %q", l)
		}
	}
	if got := ansi.Strip(a.Statusline(f)); !strings.HasPrefix(got, "t 0/2 ⚠ 3 · ▶ devbox/claims") {
		t.Errorf("statusline = %q", got)
	}
	b, _ := json.Marshal(a.Data(f).Trail.NeedsYou[1:2])
	if string(b) != `[{"kind":"question","text":"which design?"}]` {
		t.Errorf("needs_you = %s", b)
	}
}

func TestPanelQuestionKeys(t *testing.T) {
	a := needsApp(t)
	var open int
	a.ClearMarks = func(name string) error { open = len(a.Sessions.Trails.Read(name).Questions); return nil }
	m := &panel{app: a, target: "p1", v: &view{}}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	m.Update(m.refresh(false)())
	if c := plain(lines(m)); !strings.Contains(c, "  1   2h  may I") || !strings.Contains(c, "  2       which design?") || !strings.Contains(c, "  3 ▶ ☐ devbox/claims") {
		t.Fatalf("rows:\n%s", c)
	}
	if m.reported != "<question|which]0;x branch?>" {
		t.Errorf("reported %q", m.reported)
	}
	if m.report() != nil {
		t.Error("reported the same again")
	}

	content := strings.Replace(readTrail(t, a, "t"), "- which design?", "- which design?\n- which design? really", 1)
	writeTrail(t, a, "t", content)
	press(m, "2")
	if m.clearing.Wait(); open != 2 {
		t.Errorf("cleared marks with %d open", open)
	}
	after := readTrail(t, a, "t")
	if strings.Contains(after, "- which design?\n") || !strings.Contains(after, "- which design? really\n") || !strings.HasSuffix(after, " asked: which design?\n") {
		t.Errorf("after key 2:\n%s", after)
	}
	m.Update(m.refresh(false)())
	writeTrail(t, a, "t", strings.Replace(after, "- which design? really\n", "", 1))
	gone := readTrail(t, a, "t")
	if press(m, "2"); readTrail(t, a, "t") != gone {
		t.Errorf("a key for a closed question changed\n%s", readTrail(t, a, "t"))
	}

	writeTrail(t, a, "t", "# t\n\n- [x] worker devbox/claims\n")
	m.Update(m.refresh(false)())
	if m.reported != "" {
		t.Errorf("still reported %q", m.reported)
	}
}

func TestPanelClearsReport(t *testing.T) {
	m := &panel{app: needsApp(t), b: &board{name: "t"}, reported: "<question|x>"}
	if raw, ok := m.report()().(tea.RawMsg); !ok || raw.Msg != "<|>" {
		t.Errorf("sent %+v", raw)
	}
	if m.report() != nil {
		t.Error("cleared twice")
	}
}

func TestPanelWorkerKeys(t *testing.T) {
	a := needsApp(t)
	var opened []trail.Worker
	var failure error
	a.OpenWorker = func(w trail.Worker) error { opened = append(opened, w); return failure }
	m := &panel{app: a, target: "p1", v: &view{}}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	m.Update(m.refresh(false)())
	footer := func() string { l := lines(m); return ansi.Strip(l[len(l)-1]) }
	claims := trail.Worker{Host: "devbox", Name: "claims"}

	if c := plain(lines(m)); !strings.Contains(c, "  3  12m  devbox/claims") || !strings.Contains(c, "  3 ▶ ☐ devbox/claims") || !strings.Contains(c, "  4   ☐ release") {
		t.Fatalf("rows:\n%s", c)
	}
	cmd := press(m, "3")
	if footer() != "opening devbox/claims…" {
		t.Errorf("footer while it opens: %q", footer())
	}
	m.Update(cmd())
	if !slices.Equal(opened, []trail.Worker{claims}) || footer() != keysHelp {
		t.Errorf("opened %v, footer %q", opened, footer())
	}
	failure = errors.New("no worker claims on devbox")
	m.Update(press(m, "3")())
	if footer() != failure.Error() {
		t.Errorf("footer = %q", footer())
	}

	press(m, "x")
	if footer() != tickHelp {
		t.Errorf("footer after x = %q", footer())
	}
	if cmd := press(m, "1"); cmd != nil || len(a.Sessions.Trails.Read("t").Questions) != 2 {
		t.Error("x then a question's key closed it")
	}
	press(m, "x")
	press(m, "j")
	press(m, "3")
	if strings.Contains(readTrail(t, a, "t"), "[x]") {
		t.Error("a key after x and another one ticked")
	}
	press(m, "x")
	press(m, "3")
	if !strings.Contains(readTrail(t, a, "t"), "- [x] worker devbox/claims\n") {
		t.Errorf("x 3 did not tick the worker:\n%s", readTrail(t, a, "t"))
	}
	if c := plain(lines(m)); !strings.Contains(c, "Needs you (2)") || !strings.Contains(c, "  3   ✓ devbox/claims") || !strings.Contains(c, "  4 ▶ ☐ release") {
		t.Errorf("rows shifted as the worker left Needs you:\n%s", c)
	}
}
