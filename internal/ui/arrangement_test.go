package ui

import (
	"maps"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ken8203/cairn/internal/github"
	"github.com/ken8203/cairn/internal/trail"
	"github.com/ken8203/cairn/internal/worker"
)

const longStep = "staging: enable CHECKOUT_V2 for the internal workspace and watch the error rate for a day"

func groupedPanel(t *testing.T, content string, prs map[string]github.PR) *panel {
	t.Helper()
	a := newApp(t, nil)
	a.Cache.TTL = 0
	a.Cache.Query = func([]string) (map[string]github.PR, error) { return maps.Clone(prs), nil }
	a.Workers.Query = func(string, []string) (map[string]worker.Status, error) {
		return map[string]worker.Status{"checkout-ios": {State: "working", Since: time.Now().Add(-12*time.Minute - time.Second)}}, nil
	}
	writeTrail(t, a, "t", content)
	a.Sessions.Bind("s1", "t")
	pointTo(t, a, "p1", "s1")
	m := &panel{app: a, target: "p1", v: &view{}}
	m.Update(tea.WindowSizeMsg{Width: 75, Height: 40})
	return m
}

func body(m *panel) string { return plain(m.v.lines) }

func expect(t *testing.T, when, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n%s\nwant\n%s", when, got, want)
	}
}

func TestPanelGroups(t *testing.T) {
	base, web, docs := trail.URL("acme/web#44"), trail.URL("acme/web#45"), trail.URL("acme/web#9")
	m := groupedPanel(t, "# t\n\n- [ ] acme/web#44\n- [x] plan\n- [ ] "+longStep+"\n- [ ] acme/web#45\n- [ ] acme/web#9\n- [ ] worker devbox/checkout-ios\n"+
		"\n## Notes\n\n- 2026-12-08 first\n- 2026-12-09 second\n- 2026-12-09 checkout-ios answered: iOS 18\n",
		map[string]github.PR{
			base: {Number: 44, State: "MERGED", Title: "Retry", Head: "api"},
			web:  {Number: 45, State: "OPEN", Draft: true, CI: "pass", Title: "Checkout v2 web UI", Base: "api"},
			docs: {Number: 9, State: "UNKNOWN"},
		})
	m.Update(m.refresh(false)())
	head := "t  ▰▰▰▱▱▱▱▱▱▱  2/6\n\n" +
		"In progress\n" +
		"  1   ● └ web#45  draft   Checkout v2 web UI  base merged, retarget\n" +
		"  2   ☐ devbox/checkout-ios  working 12m\n\n" +
		"Next\n" +
		"  3 ▶ ☐ staging: enable CHECKOUT_V2 for the internal workspace and watch\n" +
		"        the error rate for a day\n" +
		"  4     web#9     …       \n\n"
	expect(t, "folded", body(m), head+"✓ 2 done  d show\n\nNotes\n  12-09  checkout-ios answered: iOS 18\n         2 older  n show")
	press(m, "d")
	press(m, "n")
	expect(t, "unfolded", body(m), head+"✓ 2 done  d hide\n"+
		"  5   ✓ web#44    merged  Retry\n"+
		"  6   ✓ plan\n\n"+
		"Notes\n  12-08  first\n  12-09  second\n  12-09  checkout-ios answered: iOS 18")
	press(m, "6")
	if !strings.Contains(readTrail(t, m.app, "t"), "- [ ] plan\n") {
		t.Errorf("key 6 did not untick plan:\n%s", readTrail(t, m.app, "t"))
	}
	if !strings.Contains(body(m), "✓ 1 done  d hide\n  5   ✓ web#44    merged  Retry\n  6 ▶ ☐ plan\n") {
		t.Errorf("the unticked step left its row:\n%s", body(m))
	}
	press(m, "d")
	press(m, "n")
	if got := body(m); !strings.Contains(got, "Next\n  3 ▶ ☐ plan\n") || !strings.HasSuffix(got, "✓ 1 done  d show\n\nNotes\n  12-09  checkout-ios answered: iOS 18\n         2 older  n show") {
		t.Errorf("folded again:\n%s", got)
	}
}

func TestPanelOneNote(t *testing.T) {
	m := groupedPanel(t, "# t\n\n- [x] plan\n\n## Notes\n\n- 2026-12-09 only\n", nil)
	m.Update(m.refresh(false)())
	expect(t, "one note", body(m), "t  ▰▰▰▰▰▰▰▰▰▰  1/1\n\n✓ 1 done  d show\n\nNotes\n  12-09  only")
}

func TestPanelRowsKeepTheirGroup(t *testing.T) {
	one, two := trail.URL("acme/api#1"), trail.URL("acme/api#2")
	prs := map[string]github.PR{one: {Number: 1, State: "OPEN", Title: "One"}}
	const steps = "# t\n\n- [ ] release\n- [ ] acme/api#1\n- [ ] acme/api#2\n"
	m := groupedPanel(t, steps, prs)
	m.Update(m.cached()())
	cached := "t  ▱▱▱▱▱▱▱▱▱▱  0/3\n\nNext\n  1 ▶ ☐ release\n  2     api#1    …       \n  3     api#2    …       "
	expect(t, "on the cache", body(m), cached)

	m.Update(m.refresh(false)())
	expect(t, "after the first refresh", body(m), "t  ▱▱▱▱▱▱▱▱▱▱  0/3\n\n"+
		"In progress\n  1     api#1    open    One\n\nNext\n  2 ▶ ☐ release\n  3     api#2    …       ")

	prs[one] = github.PR{Number: 1, State: "MERGED", Title: "One"}
	prs[two] = github.PR{Number: 2, State: "OPEN", Title: "Two"}
	m.Update(m.refresh(false)())
	expect(t, "after states changed", body(m), "t  ▰▰▰▱▱▱▱▱▱▱  1/3\n\n"+
		"In progress\n  1   ✓ api#1    merged  One\n  2     api#2    open    Two\n\nNext\n  3 ▶ ☐ release")

	press(m, "d")
	press(m, "d")
	expect(t, "after d folded", body(m), "t  ▰▰▰▱▱▱▱▱▱▱  1/3\n\n"+
		"In progress\n  1     api#2    open    Two\n\nNext\n  2 ▶ ☐ release\n\n✓ 1 done  d show")
}

func TestPanelFoldsPRsFoundMerged(t *testing.T) {
	url := trail.URL("acme/api#1")
	m := groupedPanel(t, "# t\n\n- [ ] acme/api#1\n- [ ] release\n", map[string]github.PR{url: {Number: 1, State: "MERGED", Title: "One"}})
	m.Update(m.cached()())
	m.Update(m.refresh(false)())
	expect(t, "merged before the panel opened", body(m), "t  ▰▰▰▰▰▱▱▱▱▱  1/2\n\nNext\n  1 ▶ ☐ release\n\n✓ 1 done  d show")
}

func TestPanelRegroupsOnAnotherTrail(t *testing.T) {
	m := groupedPanel(t, "# t\n\n- [x] release\n", nil)
	m.Update(m.refresh(false)())
	press(m, "d")
	writeTrail(t, m.app, "u", "# u\n\n- [ ] release\n")
	m.app.Sessions.Bind("s1", "u")
	m.Update(m.refresh(false)())
	expect(t, "on the other trail", body(m), "u  ▱▱▱▱▱▱▱▱▱▱  0/1\n\nNext\n  1 ▶ ☐ release")
}

func TestPanelLatestNoteOverSeveralLines(t *testing.T) {
	m := groupedPanel(t, "# t\n\n- [ ] release\n\n## Notes\n\n- 2026-12-08 first\n- 2026-12-09 rollout plan:\n  - staging\n  - production\n", nil)
	m.Update(m.refresh(false)())
	if got := body(m); !strings.Contains(got, "Notes\n  12-09  rollout plan:\n") || !strings.Contains(got, "staging\n") || !strings.HasSuffix(got, "production\n         1 older  n show") {
		t.Errorf("notes:\n%s", got)
	}
}

func TestPanelFirstRefreshKeepsFinishedRows(t *testing.T) {
	m := groupedPanel(t, "# t\n\n- [ ] build\n- [ ] release\n", nil)
	m.Update(m.cached()())
	refreshed := press(m, "1")
	m.Update(refreshed())
	expect(t, "ticked before the first refresh", body(m), "t  ▰▰▰▰▰▱▱▱▱▱  1/2\n\nNext\n  1   ✓ build\n  2 ▶ ☐ release")
}

func TestShowKeepsTrailOrder(t *testing.T) {
	url := trail.URL("acme/api#1")
	a := newApp(t, map[string]github.PR{url: {Number: 1, State: "OPEN", Title: "One"}})
	writeTrail(t, a, "t", "# t\n\n- [x] plan\n- [ ] "+longStep+"\n- [ ] acme/api#1\n\n## Notes\n\n- 2026-12-08 first\n- 2026-12-09 second\n")
	a.Sessions.Bind("s1", "t")
	expect(t, "show", plain(a.Show(a.Find("s1", "", ""), 75)), "t  ▰▰▰▱▱▱▱▱▱▱  1/3\n\n"+
		"  1   ✓ plan\n"+
		"  2 ▶ ☐ staging: enable CHECKOUT_V2 for the internal workspace and watch\n"+
		"        the error rate for a day\n"+
		"  3     api#1    open    One\n\n"+
		"Notes\n  12-08  first\n  12-09  second")
}
