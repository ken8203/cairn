package worker

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

type fakeHosts struct {
	mu    sync.Mutex
	by    map[string]Status
	asked []string
}

func (h *fakeHosts) set(worker string, s Status) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.by[worker] = s
}

func (h *fakeHosts) drop(worker string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.by, worker)
}

func (h *fakeHosts) query(host string, names []string) (map[string]Status, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, host+": "+strings.Join(names, " "))
	got := map[string]Status{}
	for _, name := range names {
		if s, ok := h.by[host+"/"+name]; ok {
			got[name] = s
		}
	}
	if len(got) == 0 {
		return nil, errors.New("unreachable")
	}
	return got, nil
}

func waiter(t *testing.T, content string) (Cache, trail.Store, *fakeHosts) {
	t.Helper()
	hosts := &fakeHosts{by: map[string]Status{}}
	trails := trail.Store{Dir: t.TempDir()}
	if err := os.WriteFile(trails.File("t"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return Cache{Dir: t.TempDir(), TTL: time.Minute, Query: hosts.query}, trails, hosts
}

const oneWorker = "# t\n\n- [ ] worker devbox/a\n\n## Notes\n"

func next(c Cache, trails trail.Store, limit time.Duration) (got Outcome, err error) {
	err = c.Wait(trails, "t", limit, func(o Outcome) error {
		got = o
		return nil
	})
	return got, err
}

func peek(t *testing.T, c Cache, trails trail.Store, limit time.Duration) Outcome {
	t.Helper()
	o, err := next(c, trails, limit)
	if err != nil && !errors.Is(err, ErrTimeout) && !errors.Is(err, errNoneUnderway) {
		t.Fatal(err)
	}
	return o
}

func reporting(r Report) Status {
	return Status{State: r.State, Message: r.Message, Since: r.Since, Reports: []Report{r}}
}

func TestWaitOutcomes(t *testing.T) {
	tests := []struct {
		name   string
		status func(now time.Time) Status
		want   Outcome
		after  time.Duration
	}{
		{"done with a message, under a working agent", func(now time.Time) Status {
			return Status{State: "working", Since: now, Reports: []Report{{State: "working", Since: now}, {State: "done", Message: "green", Since: now}}}
		}, Outcome{Status: "done", Message: "green"}, 0},
		{"done titled partial", func(now time.Time) Status {
			return reporting(Report{State: "done", Title: "partial", Message: "half", Since: now})
		}, Outcome{Status: "partial", Message: "half"}, 0},
		{"a question at once", func(now time.Time) Status {
			return reporting(Report{State: "blocked", Kind: "question", Message: "which?", Since: now})
		}, Outcome{Status: "blocked", Kind: "question", Message: "which?"}, 0},
		{"a permission block once it has stood", func(now time.Time) Status {
			return reporting(Report{State: "blocked", Kind: "permission", Since: now})
		}, Outcome{Status: "blocked", Kind: "permission"}, 30 * time.Second},
		{"a block of no kind once it has stood", func(now time.Time) Status {
			return reporting(Report{State: "blocked", Since: now})
		}, Outcome{Status: "blocked"}, 30 * time.Second},
		{"a block already standing", func(now time.Time) Status {
			return reporting(Report{State: "blocked", Since: now.Add(-25 * time.Second)})
		}, Outcome{Status: "blocked"}, 5 * time.Second},
		{"an error", func(now time.Time) Status {
			return reporting(Report{State: "error", Message: "boom", Since: now})
		}, Outcome{Status: "error", Message: "boom"}, 0},
		{"an ended session", func(time.Time) Status { return Status{State: "exited"} },
			Outcome{Status: "exited"}, 0},
		{"no such session", func(time.Time) Status { return Status{State: "gone"} },
			Outcome{Status: "gone"}, 0},
		{"a turn ended without a message", func(now time.Time) Status {
			return reporting(Report{State: "done", Since: now})
		}, Outcome{Status: "stalled"}, 5 * time.Minute},
		{"idle", func(now time.Time) Status {
			return reporting(Report{State: "idle", Since: now})
		}, Outcome{Status: "stalled"}, 5 * time.Minute},
		{"working for an hour", func(now time.Time) Status {
			return reporting(Report{State: "working", Message: "make test", Since: now.Add(-59 * time.Minute)})
		}, Outcome{Status: "stalled", Message: "make test"}, time.Minute},
		{"working, with a later report that says less", func(now time.Time) Status {
			old := Report{State: "working", Message: "make test", Since: now.Add(-2 * time.Hour)}
			late := Report{State: "working", Since: now.Add(-59 * time.Minute)}
			return Status{State: "working", Message: old.Message, Since: old.Since, Reports: []Report{old, late}}
		}, Outcome{Status: "stalled", Message: "make test"}, time.Minute},
		{"working, reported lately", func(now time.Time) Status {
			return reporting(Report{State: "working", Since: now})
		}, Outcome{}, 0},
		{"idle with nothing reported", func(time.Time) Status { return Status{State: "idle"} }, Outcome{}, 0},
		{"a state Rex can't tell", func(time.Time) Status { return Status{State: Unknown} },
			Outcome{Status: "unreachable"}, 5 * time.Minute},
		{"a host that can't be reached", nil, Outcome{Status: "unreachable"}, 5 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, trails, hosts := waiter(t, oneWorker)
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				if tt.status != nil {
					hosts.set("devbox/a", tt.status(start))
				}
				const limit = 20 * time.Minute
				got, err := next(c, trails, limit)
				if tt.want == (Outcome{}) {
					if !errors.Is(err, ErrTimeout) || err.Error() != "nothing new within 1200s" || time.Since(start) != limit {
						t.Errorf("got %+v, %v after %v", got, err, time.Since(start))
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				want := tt.want
				want.Worker, want.Host, want.Name = "devbox/a", "devbox", "a"
				got.Since = time.Time{}
				if got != want || time.Since(start) != tt.after {
					t.Errorf("got %+v after %v, want %+v after %v", got, time.Since(start), want, tt.after)
				}
			})
		})
	}
}

func TestWaitOnce(t *testing.T) {
	c, trails, hosts := waiter(t, "# t\n\n- [ ] worker devbox/a\n- [ ] worker devbox/b\n\n## Notes\n")
	synctest.Test(t, func(t *testing.T) {
		first := time.Now()
		hosts.set("devbox/a", reporting(Report{State: "done", Message: "round 1", Since: first}))
		hosts.set("devbox/b", Status{State: "exited"})
		next := func() string {
			t.Helper()
			o := peek(t, c, trails, time.Minute)
			if o == (Outcome{}) {
				return ""
			}
			if o.Status == "done" && o.Since.IsZero() {
				t.Errorf("no since: %+v", o)
			}
			return o.Name + " " + o.Status + " " + o.Message
		}
		for _, want := range []string{"a done round 1", "b exited ", ""} {
			if got := next(); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
		time.Sleep(time.Second)
		hosts.set("devbox/a", reporting(Report{State: "done", Message: "round 2", Since: time.Now()}))
		for _, want := range []string{"a done round 2", ""} {
			if got := next(); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
		time.Sleep(time.Second)
		hosts.set("devbox/a", reporting(Report{State: "error", Message: "boom", Since: time.Now()}))
		got := make(chan string, 2)
		for range 2 {
			go func() { got <- next() }()
		}
		both := []string{<-got, <-got}
		slices.Sort(both)
		if !slices.Equal(both, []string{"", "a error boom"}) {
			t.Errorf("two waits got %q", both)
		}
	})
}

type look struct {
	status Status
	want   string
}

func watch(t *testing.T, looks []look) {
	t.Helper()
	c, trails, hosts := waiter(t, oneWorker)
	synctest.Test(t, func(t *testing.T) {
		for i, l := range looks {
			if l.status.State == "" {
				hosts.drop("devbox/a")
			} else {
				hosts.set("devbox/a", l.status)
			}
			o := peek(t, c, trails, time.Second)
			if o.Status != l.want {
				t.Errorf("look %d, %q: got %q, want %q", i, l.status.State, o.Status, l.want)
			}
		}
	})
}

func TestWaitEndsAgain(t *testing.T) {
	watch(t, []look{
		{Status{State: "gone"}, "gone"},
		{Status{State: "gone"}, ""},
		{Status{}, ""},
		{Status{State: "gone"}, ""},
		{Status{State: "working"}, ""},
		{Status{State: "gone"}, "gone"},
		{Status{State: "exited"}, "exited"},
		{Status{State: "idle"}, ""},
		{Status{State: "exited"}, "exited"},
	})
}

func TestWaitAfterDelivery(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	green := Report{State: "done", Message: "green", Since: at}
	half := Report{State: "done", Title: "partial", Message: "half", Since: at}
	boom := Report{State: "error", Message: "boom", Since: at}
	with := func(state string, reports ...Report) Status { return Status{State: state, Reports: reports} }
	gone, exited, unreachable := with("gone"), with("exited"), Status{}
	for name, looks := range map[string][]look{
		"its host reboots":       {{with("done", green), "done"}, {gone, ""}, {exited, ""}},
		"exited in one look":     {{with("exited", green), "done"}, {with("exited", green), ""}, {gone, ""}},
		"still working":          {{with("working", green), "done"}, {with("working", green), ""}, {gone, ""}},
		"unreachable in between": {{with("done", green), "done"}, {unreachable, ""}, {gone, ""}},
		"partial":                {{with("idle", half), "partial"}, {exited, ""}},
		"a follow-up round": {
			{with("done", green), "done"}, {with("working"), ""}, {gone, "gone"},
		},
		"the same report seen again": {
			{with("done", green), "done"}, {with("working"), ""}, {with("done", green), ""}, {gone, ""},
		},
		"a done not yet reported": {{with("working", boom, green), "error"}, {gone, "gone"}},
	} {
		t.Run(name, func(t *testing.T) { watch(t, looks) })
	}
}

func TestWaitStaysQuietPastAnotherWorker(t *testing.T) {
	c, trails, hosts := waiter(t, "# t\n\n- [ ] worker devbox/b\n- [ ] worker devbox/a\n\n## Notes\n")
	synctest.Test(t, func(t *testing.T) {
		look := func() string {
			t.Helper()
			o := peek(t, c, trails, time.Second)
			return o.Worker + " " + o.Status
		}
		working := reporting(Report{State: "working", Since: time.Now()})
		hosts.set("devbox/b", working)
		hosts.set("devbox/a", Status{State: "working", Reports: []Report{{State: "done", Message: "green", Since: time.Now()}}})
		if got := look(); got != "devbox/a done" {
			t.Fatal(got)
		}
		hosts.set("devbox/b", reporting(Report{State: "error", Since: time.Now()}))
		if got := look(); got != "devbox/b error" {
			t.Fatal(got)
		}
		hosts.set("devbox/a", Status{State: "gone"})
		if got := look(); got != " " {
			t.Errorf("got %q", got)
		}
	})
}

func TestWaitRecords(t *testing.T) {
	const pr = "https://github.com/o/r/pull/12"
	c, trails, hosts := waiter(t, "# t\n\n- [ ] worker devbox/a\n- [ ] release\n\n## Notes\n")
	synctest.Test(t, func(t *testing.T) {
		today := time.Now().Format(time.DateOnly)
		round := func(r Report) Outcome {
			t.Helper()
			time.Sleep(time.Second)
			r.Since = time.Now().Add(-time.Hour)
			hosts.set("devbox/a", reporting(r))
			o, err := next(c, trails, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			return o
		}
		trailIs := func(want string) {
			t.Helper()
			if b, err := os.ReadFile(trails.File("t")); err != nil || string(b) != want {
				t.Errorf("trail:\n%s%v\nwant:\n%s", b, err, want)
			}
		}
		round(Report{State: "done", Message: "see " + pr})
		round(Report{State: "error", Message: pr})
		trailIs("# t\n\n- [ ] worker devbox/a\n- [ ] release\n\n## Notes\n")
		round(Report{State: "done", Message: pr + " @ 3f2a1c9: green"})
		with := "# t\n\n- [ ] o/r#12\n- [ ] worker devbox/a\n- [ ] release\n\n## Notes\n"
		trailIs(with)
		round(Report{State: "done", Title: "partial", Message: pr + "/files: half"})
		trailIs(with)
		o := round(Report{State: "blocked", Kind: "question\x1b", Message: "which\n- [ ] o/r#6\x1b[2J branch?"})
		if want := "which- [ ] o/r#6[2J branch?"; o.Message != want || o.Kind != "question" {
			t.Errorf("outcome %q, kind %q", o.Message, o.Kind)
		}
		asked := with + "- " + today + " a asks: which- [ ] o/r#6[2J branch?\n"
		trailIs(asked)
		round(Report{State: "blocked", Kind: "permission"})
		round(Report{State: "idle"})
		trailIs(asked)
	})
}

func TestWaitRereadsTrail(t *testing.T) {
	c, trails, hosts := waiter(t, "# t\n\n- [ ] worker devbox/a\n- [x] worker devbox/old\n\n## Notes\n")
	synctest.Test(t, func(t *testing.T) {
		hosts.set("devbox/a", reporting(Report{State: "working", Since: time.Now()}))
		hosts.set("devbox/old", Status{State: "gone"})
		type result struct {
			o   Outcome
			err error
		}
		wait := func() <-chan result {
			done := make(chan result, 1)
			go func() {
				o, err := next(c, trails, 0)
				done <- result{o, err}
			}()
			return done
		}

		start := time.Now()
		done := wait()
		time.Sleep(12 * time.Second)
		hosts.set("other/b", Status{State: "gone"})
		if err := trails.Add("t", false, "worker other/b"); err != nil {
			t.Fatal(err)
		}
		if r := <-done; r.err != nil || r.o.Worker != "other/b" || time.Since(start) != 15*time.Second {
			t.Errorf("added mid-wait: %+v after %v", r, time.Since(start))
		}

		hosts.mu.Lock()
		asked := slices.Clone(hosts.asked)
		hosts.mu.Unlock()
		slices.Sort(asked)
		if got := slices.Compact(slices.Clone(asked)); !slices.Equal(got, []string{"devbox: a", "other: b"}) || len(asked) != 5 {
			t.Errorf("asked %q", asked)
		}
		if got := c.Status(trail.Worker{Host: "devbox", Name: "a"}); got.State != "working" {
			t.Errorf("cached %+v", got)
		}

		done = wait()
		time.Sleep(7 * time.Second)
		for _, n := range []string{"1", "3"} {
			if _, _, err := trails.SetTicked("t", n, true); err != nil {
				t.Fatal(err)
			}
		}
		if r := <-done; r.err == nil || r.err.Error() != "no workers to wait for" {
			t.Errorf("all ticked mid-wait: %+v", r)
		}
		start = time.Now()
		if r := <-wait(); r.err == nil || r.err.Error() != "no workers to wait for" || time.Since(start) != 0 {
			t.Errorf("none to follow: %+v after %v", r, time.Since(start))
		}
	})
}

func TestWaitStalledOncePerReport(t *testing.T) {
	c, trails, hosts := waiter(t, oneWorker)
	synctest.Test(t, func(t *testing.T) {
		report := func() {
			hosts.set("devbox/a", reporting(Report{State: "working", Since: time.Now()}))
		}
		look := func(want string, after time.Duration) {
			t.Helper()
			start := time.Now()
			o := peek(t, c, trails, 2*time.Hour)
			if o.Status != want || time.Since(start) != after {
				t.Errorf("got %q after %v, want %q after %v", o.Status, time.Since(start), want, after)
			}
		}
		report()
		look("stalled", time.Hour)
		look("", 2*time.Hour)
		report()
		look("stalled", time.Hour)
	})
}

func TestWaitUnreachableOncePerOutage(t *testing.T) {
	c, trails, hosts := waiter(t, oneWorker)
	synctest.Test(t, func(t *testing.T) {
		worker := trail.Worker{Host: "devbox", Name: "a"}
		down := time.Now()
		c.Refresh(true, []trail.Worker{worker})
		if s := c.Status(worker); s.State != Unknown || !s.Since.IsZero() {
			t.Errorf("views see %+v", s)
		}
		time.Sleep(4 * time.Minute)
		o := peek(t, c, trails, time.Hour)
		want := Outcome{Worker: "devbox/a", Host: "devbox", Name: "a", Status: "unreachable", Since: o.Since}
		if o != want || !o.Since.Equal(down) || time.Since(down) != 5*time.Minute {
			t.Errorf("got %+v, %v into an outage from %v", o, time.Since(down), down)
		}
		if o := peek(t, c, trails, time.Hour); o.Status != "" {
			t.Errorf("same outage: %+v", o)
		}

		hosts.set("devbox/a", reporting(Report{State: "working", Since: time.Now()}))
		c.Refresh(true, []trail.Worker{worker})
		hosts.drop("devbox/a")
		time.Sleep(time.Minute)
		down = time.Now()
		if o := peek(t, c, trails, time.Hour); o.Status != "unreachable" || !o.Since.Equal(down) || time.Since(down) != 5*time.Minute {
			t.Errorf("next outage: %+v, %v in", o, time.Since(down))
		}
	})
}

func TestWaitEndsWithNoWorkerUnderway(t *testing.T) {
	const two = "# t\n\n- [ ] worker devbox/checkout-ios\n- [ ] worker devbox/flag-research\n\n## Notes\n"
	delivered := func(title string) Status {
		return Status{State: "done", Message: "green", Reports: []Report{{State: "done", Title: title, Message: "green"}}}
	}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		first, second Status
		want          string
	}{
		"delivered and exited": {delivered(""), Status{State: "exited"},
			"no worker is underway: devbox/checkout-ios done, devbox/flag-research exited"},
		"partial and gone": {delivered("partial"), Status{State: "gone"},
			"no worker is underway: devbox/checkout-ios partial, devbox/flag-research gone"},
		"delivered before its host went": {Status{State: "exited", Reports: delivered("").Reports}, delivered(""),
			"no worker is underway: devbox/checkout-ios done, devbox/flag-research done"},
		"delivered, then errored": {Status{State: "error", Reports: []Report{{State: "error", Since: at}, {State: "done", Message: "green"}}}, Status{State: "exited"}, ""},
		"delivered, then asking":  {Status{State: "blocked", Reports: []Report{{State: "blocked", Kind: "question", Since: at}, {State: "done", Message: "green"}}}, Status{State: "exited"}, ""},
		"one blocked":             {delivered(""), reporting(Report{State: "blocked", Kind: "question", Since: at}), ""},
		"one errored":             {delivered(""), reporting(Report{State: "error", Since: at}), ""},
		"one stalled":             {delivered(""), Status{State: "idle", Since: at}, ""},
		"one working":             {delivered(""), Status{State: "working"}, ""},
		"one idle":                {delivered(""), Status{State: "idle"}, ""},
		"one unknown":             {delivered(""), Status{State: Unknown}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			c, trails, hosts := waiter(t, two)
			synctest.Test(t, func(t *testing.T) {
				hosts.set("devbox/checkout-ios", tt.first)
				hosts.set("devbox/flag-research", tt.second)
				var err error
				for err == nil {
					_, err = next(c, trails, time.Second)
				}
				start := time.Now()
				_, err = next(c, trails, time.Minute)
				switch {
				case tt.want == "" && !errors.Is(err, ErrTimeout):
					t.Errorf("got %v, want it to keep waiting", err)
				case tt.want != "" && (err.Error() != tt.want || time.Since(start) != 0):
					t.Errorf("got %v after %v", err, time.Since(start))
				}
			})
		})
	}
}

func TestWaitSeesAPromptAfterDelivery(t *testing.T) {
	c, trails, hosts := waiter(t, oneWorker)
	synctest.Test(t, func(t *testing.T) {
		green := Report{State: "done", Message: "green", Since: time.Now()}
		hosts.set("devbox/a", reporting(green))
		if o := peek(t, c, trails, time.Minute); o.Status != "done" {
			t.Fatalf("got %+v", o)
		}
		held := Report{State: "blocked", Kind: "permission", Since: time.Now()}
		hosts.set("devbox/a", Status{State: "blocked", Since: held.Since, Reports: []Report{held, green}})
		start := time.Now()
		if o := peek(t, c, trails, time.Minute); o.Status != "blocked" || time.Since(start) != blockedAfter {
			t.Errorf("got %+v after %v", o, time.Since(start))
		}
	})
}

func TestWaitTellsBeforeRecording(t *testing.T) {
	const pr = "https://github.com/acme/api/pull/12"
	c, trails, hosts := waiter(t, oneWorker)
	synctest.Test(t, func(t *testing.T) {
		hosts.set("devbox/a", reporting(Report{State: "done", Message: pr, Since: time.Now()}))
		broken := errors.New("broken pipe")
		if err := c.Wait(trails, "t", 0, func(Outcome) error { return broken }); !errors.Is(err, broken) {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(trails.File("t")); string(b) != oneWorker {
			t.Errorf("recorded an outcome nobody was told:\n%s", b)
		}
		if o, err := next(c, trails, time.Minute); err != nil || o.Status != "done" {
			t.Errorf("told again: %+v, %v", o, err)
		}
		if got := trails.URLs("t"); !slices.Equal(got, []string{pr}) {
			t.Errorf("PRs %q", got)
		}
	})
}

func TestWaitRecordsEveryLeadingPR(t *testing.T) {
	const api, web, docs = "https://github.com/acme/api/pull/12", "https://github.com/acme/web/pull/45", "https://github.com/acme/docs/pull/3"
	for _, title := range []string{"", "partial"} {
		c, trails, hosts := waiter(t, "# t\n\n- [ ] worker devbox/a\n- [ ] release\n\n## Notes\n")
		synctest.Test(t, func(t *testing.T) {
			hosts.set("devbox/a", reporting(Report{State: "done", Title: title, Message: web + ", " + api + " @ 3f2a1c9: after " + docs, Since: time.Now()}))
			if _, err := next(c, trails, 0); err != nil {
				t.Fatal(err)
			}
			if got := trails.URLs("t"); !slices.Equal(got, []string{web, api}) {
				t.Errorf("PRs %q", got)
			}
		})
	}
}
