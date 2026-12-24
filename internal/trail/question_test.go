package trail

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const asked = "## Needs you\n\n- 2026-11-03T10:00:00+08:00 may I merge acme/web#45?\n\n"

func TestAskAndAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := Store{Dir: t.TempDir()}
		const steps = "# t\n\n- [ ] acme/web#45\n- [ ] release\n\n"
		writeTrail(t, s, "t", steps+"## Notes\n\n- 11-02 hi\n")
		now := time.Now().Format(time.RFC3339)
		ask := func(text string, want bool) {
			t.Helper()
			if got, err := s.Ask("t", text); err != nil || got != want {
				t.Fatalf("Ask(%q) = %v, %v", text, got, err)
			}
		}
		is := func(want string) {
			t.Helper()
			if got := readTrail(t, s, "t"); got != want {
				t.Fatalf("got\n%s\nwant\n%s", got, want)
			}
		}
		ask(" may I\nmerge \x1b acme/web#45?\t", true)
		ask("deploy now?", true)
		both := steps + "## Needs you\n\n- " + now + " may I merge acme/web#45?\n- " + now + " deploy now?\n\n## Notes\n\n- 11-02 hi\n"
		is(both)
		ask("may I merge acme/web#45?", false)
		is(both)

		if q, err := s.Answered("t", "merge"); err != nil || q.Text != "may I merge acme/web#45?" || !q.Since.Equal(time.Now()) {
			t.Fatal(q, err)
		}
		today := time.Now().Format(time.DateOnly)
		is(steps + "## Needs you\n\n- " + now + " deploy now?\n\n## Notes\n\n- 11-02 hi\n- " + today + " asked: may I merge acme/web#45?\n")
		if closed, err := s.AnsweredWhole("t", "deploy"); err != nil || closed {
			t.Fatalf("closed by a part: %v, %v", closed, err)
		}
		if closed, err := s.AnsweredWhole("t", "deploy now?"); err != nil || !closed {
			t.Fatal(closed, err)
		}
		is(steps + "## Notes\n\n- 11-02 hi\n- " + today + " asked: may I merge acme/web#45?\n- " + today + " asked: deploy now?\n")
	})
}

func TestAnsweredErrors(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	content := "# t\n\n## Needs you\n\n- merge the API?\n- merge the web client?\n- merge\n\n## Notes\n"
	writeTrail(t, s, "t", content)
	writeTrail(t, s, "none", "# none\n")
	for _, tt := range []struct{ trail, text, err string }{
		{"t", "merge the", `"merge the" matches several open questions: "merge the API?", "merge the web client?"`},
		{"t", "deploy", `no open question "deploy"; open: "merge the API?", "merge the web client?", "merge"`},
		{"none", "merge", `no open question "merge"`},
		{"gone", "merge", "gone: no such trail"},
	} {
		if _, err := s.Answered(tt.trail, tt.text); err == nil || err.Error() != tt.err {
			t.Errorf("%q: %v", tt.text, err)
		}
	}
	if got := readTrail(t, s, "t"); got != content {
		t.Errorf("changed to\n%s", got)
	}
	if q, err := s.Answered("t", "merge"); err != nil || q.Text != "merge" {
		t.Errorf("the whole text: %+v, %v", q, err)
	}
}

func TestAddKeepsQuestions(t *testing.T) {
	for name, tt := range map[string]struct{ before, want string }{
		"no steps":          {"# t\n\n" + asked + "## Notes\n\n- 11-02 hi\n", "# t\n\n- [ ] release\n\n" + asked + "## Notes\n\n- 11-02 hi\n"},
		"steps":             {"# t\n\n- [ ] flag\n\n" + asked + "## Notes\n", "# t\n\n- [ ] flag\n- [ ] release\n\n" + asked + "## Notes\n"},
		"no steps or notes": {"# t\n\n" + asked, "# t\n\n- [ ] release\n\n" + asked},
	} {
		t.Run(name, func(t *testing.T) {
			s := Store{Dir: t.TempDir()}
			writeTrail(t, s, "t", tt.before)
			if err := s.Add("t", false, "release"); err != nil {
				t.Fatal(err)
			}
			if got := readTrail(t, s, "t"); strings.TrimSpace(got) != strings.TrimSpace(tt.want) {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestHandEditedQuestions(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	writeTrail(t, s, "t", "# t\n\n- [ ] a\n\n## Needs you\n- [ ] which  design?\ndeploy?\n\n- 2026-11-03T10:00:00+08:00 merge?\n\n## Later\n\n- [ ] b\n")
	if steps, notes := s.Load("t"); len(steps) != 2 || steps[1].Value != "b" || notes != nil {
		t.Errorf("steps %+v, notes %q", steps, notes)
	}
	got := s.Read("t").Questions
	at := time.Date(2026, 11, 3, 2, 0, 0, 0, time.UTC)
	if len(got) != 3 || got[0] != (Question{Text: "[ ] which design?"}) || got[1] != (Question{Text: "deploy?"}) || got[2].Text != "merge?" || !got[2].Since.Equal(at) {
		t.Errorf("questions %+v", got)
	}
	if _, err := s.Link("t", "deploy", "acme/api#1"); err == nil {
		t.Error("linked a question")
	}
	if _, _, err := s.SetTicked("t", "which", true); err == nil {
		t.Error("ticked a question")
	}

	writeTrail(t, s, "bare", "# bare\n\n## Needs you\n\n- deploy?\n")
	if err := s.Note("bare", "waiting"); err != nil {
		t.Fatal(err)
	}
	if got := s.Read("bare").Questions; len(got) != 1 || got[0].Text != "deploy?" {
		t.Errorf("questions %+v", got)
	}
	if _, notes := s.Load("bare"); len(notes) != 1 {
		t.Errorf("notes %q", notes)
	}

	writeTrail(t, s, "other", "# other\n\n## Needs your review\n\n- [ ] acme/api#1\n")
	if c := s.Read("other"); len(c.Steps) != 1 || c.Questions != nil {
		t.Errorf("another heading: %+v", c)
	}
}
