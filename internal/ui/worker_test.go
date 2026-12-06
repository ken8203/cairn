package ui

import (
	json "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/ken8203/cairn/internal/worker"
)

// workerApp has a trail t of worker and text steps on session s1, and a host that says
// status about each worker it names. asked counts the questions to hosts, which come at
// once.
func workerApp(t *testing.T, status map[string]worker.Status) (a App, asked *atomic.Int32) {
	t.Helper()
	a, asked = newApp(t, nil), new(atomic.Int32)
	a.Workers.Query = func(host string, names []string) (map[string]worker.Status, error) {
		asked.Add(1)
		if host != "devbox" {
			return nil, errors.New("unreachable")
		}
		return status, nil
	}
	writeTrail(t, a, "t", "# t\n\n- [x] worker devbox/old\n- [ ] worker devbox/claims\n- [ ] worker devbox/build\n- [ ] worker away/x\n- [ ] release\n")
	a.Sessions.Bind("s1", "t")
	return a, asked
}

func plain(lines []string) string { return ansi.Strip(strings.Join(lines, "\n")) }

// Views answer from the cache and leave the hosts to a background `cairn __refresh`.
func TestWorkersAnswerFromCache(t *testing.T) {
	a, asked := workerApp(t, map[string]worker.Status{"claims": {State: "blocked", Message: "which base branch?"}})
	var spawned [][]string
	a.Spawn = func(args ...string) error { spawned = append(spawned, args); return nil }
	f := a.Find("s1", "", "")
	want := []string{"__refresh", "s1", "worker devbox/old", "worker devbox/claims", "worker devbox/build", "worker away/x"}
	for name, view := range map[string]func() string{
		"statusline": func() string { return ansi.Strip(a.Statusline(f)) },
		"show":       func() string { return plain(a.Show(f, 0)) },
		"data": func() string {
			b, _ := json.Marshal(a.Data(f))
			return string(b)
		},
	} {
		spawned = nil
		if got := view(); !strings.Contains(got, "unknown") || asked.Load() != 0 {
			t.Errorf("%s before any answer: asked %d times, got\n%s", name, asked.Load(), got)
		}
		if len(spawned) != 1 || !slices.Equal(spawned[0], want) {
			t.Errorf("%s spawned %q", name, spawned)
		}
		// One refresh per session at a time.
		view()
		if len(spawned) != 1 {
			t.Errorf("%s spawned %d refreshes at once", name, len(spawned))
		}
		a.Cache.Unlock("s1")
	}

	a.Refresh(want[2:])
	spawned = nil
	if got := ansi.Strip(a.Statusline(f)); got != "t 1/5 · ▶ devbox/claims  blocked: which base branch?" || spawned != nil {
		t.Errorf("statusline = %q, spawned %q", got, spawned)
	}

	// Once stale again, the ticked worker, which has had its answer, is left alone.
	a.Workers.TTL = 0
	a.Statusline(f)
	if want := slices.Delete(slices.Clone(want), 2, 3); len(spawned) != 1 || !slices.Equal(spawned[0], want) {
		t.Errorf("spawned %q, want %q", spawned, want)
	}
}

func TestWorkerViews(t *testing.T) {
	long := "needs a decision" + strings.Repeat(", and another", 10)
	a, _ := workerApp(t, map[string]worker.Status{
		"old":    {State: "gone"},
		"claims": {State: "blocked", Message: "which\x1b]0;pwned\x07 base branch?"},
		"build":  {State: "working", Message: "go test", Since: time.Now().Add(-12*time.Minute - time.Second)},
	})
	f := a.Find("s1", "", "")
	b := a.gather(f, false)
	lines := render(b, 0, nil).lines
	want := "t  ▰▰▱▱▱▱▱▱▱▱  1/5\n\n" +
		"  1   ✓ devbox/old  gone\n" +
		"  2 ▶ ☐ devbox/claims  blocked: which]0;pwned base branch?\n" +
		"  3   ☐ devbox/build  working 12m\n" +
		"  4   ☐ away/x  unknown\n" +
		"  5   ☐ release"
	if got := plain(lines); got != want {
		t.Errorf("show:\n%s\nwant\n%s", got, want)
	}
	// Blocked stands out, in bold; a message can't reach the terminal as control codes.
	if !strings.Contains(lines[3], "\x1b[1;33mblocked: ") || strings.Contains(lines[3], "\x1b]0;") {
		t.Errorf("blocked line %q", lines[3])
	}

	a, _ = workerApp(t, map[string]worker.Status{"claims": {State: "blocked", Message: long}})
	f = a.Find("s1", "", "")
	line := render(a.gather(f, false), 50, nil).lines[3]
	if w := ansi.StringWidth(line); w > 50 || !strings.HasSuffix(ansi.Strip(line), "…") {
		t.Errorf("%d columns: %q", w, line)
	}
	if got := ansi.Strip(a.Statusline(f)); !strings.HasPrefix(got, "t 1/5 · ▶ devbox/claims  blocked: needs a decision") || !strings.HasSuffix(got, "…") || ansi.StringWidth(got) > len("t 1/5 · ▶ ")+statusWorkerWidth {
		t.Errorf("statusline = %q", got)
	}
}

func TestWorkerData(t *testing.T) {
	since := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	a, _ := workerApp(t, map[string]worker.Status{
		"old":    {State: "gone"},
		"claims": {State: "blocked", Message: "which\x07 base branch?", Since: since},
		"build":  {State: "idle"},
	})
	a.gather(a.Find("s1", "", ""), false)
	b, err := json.Marshal(a.Data(a.Find("s1", "", "")))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"trail":{"name":"t","done":1,"total":5,"steps":[` +
		`{"n":1,"kind":"worker","text":"devbox/old  gone","done":true,"state":"gone","host":"devbox","name":"old"},` +
		`{"n":2,"kind":"worker","text":"devbox/claims  blocked: which base branch?","done":false,"state":"blocked","host":"devbox","name":"claims","message":"which base branch?","since":"2026-12-01T10:30:00Z"},` +
		`{"n":3,"kind":"worker","text":"devbox/build  idle","done":false,"state":"idle","host":"devbox","name":"build"},` +
		`{"n":4,"kind":"worker","text":"away/x  unknown","done":false,"state":"unknown","host":"away","name":"x"},` +
		`{"n":5,"kind":"text","text":"release","done":false}],` +
		`"notes":[]},"via":"session","prs":[]}`
	if string(b) != want {
		t.Errorf("got\n%s\nwant\n%s", b, want)
	}
}

// The panel reads again sooner while its trail follows a worker, and r asks about all of
// them however fresh.
func TestPanelWorkers(t *testing.T) {
	a, asked := workerApp(t, nil)
	a.Workers.TTL = 15 * time.Second
	m := &panel{app: a, target: "p1", v: &view{}}
	a.Sessions.NotePane("s1", "p1")
	m.Update(m.refresh(false)())
	if m.interval() != a.Workers.TTL || asked.Load() != 2 {
		t.Errorf("interval %v after asking %d hosts", m.interval(), asked.Load())
	}
	m.Update(m.refresh(false)())
	if asked.Load() != 2 {
		t.Errorf("asked again about fresh workers: %d", asked.Load())
	}
	m.Update(m.key("r")())
	if asked.Load() != 4 {
		t.Errorf("r asked %d times in all", asked.Load())
	}

	// With every worker ticked there is nothing to hurry for, and nobody to ask until r.
	writeTrail(t, a, "t", "# t\n\n- [x] worker devbox/old\n- [x] worker away/x\n- [ ] release\n")
	m.app.Workers.TTL = 0
	m.Update(m.refresh(false)())
	if m.interval() != a.Cache.TTL || asked.Load() != 4 {
		t.Errorf("ticked: interval %v, asked %d times", m.interval(), asked.Load())
	}
	m.Update(m.key("r")())
	if asked.Load() != 6 {
		t.Errorf("r on ticked workers asked %d times in all", asked.Load())
	}
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Minute:                  "0m",
		59 * time.Second:              "0m",
		59 * time.Minute:              "59m",
		time.Hour:                     "1h",
		23*time.Hour + 59*time.Minute: "23h",
		50 * time.Hour:                "2d",
	} {
		if got := age(d); got != want {
			t.Errorf("age(%v) = %q, want %q", d, got, want)
		}
	}
}
