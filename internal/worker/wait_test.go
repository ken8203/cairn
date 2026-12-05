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

// fakeHosts answers for every host from by, keyed by worker; one without an answer is on
// an unreachable host.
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

// waiter is a cache over fake hosts, and a trail t holding content.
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

// reporting is a session whose running programs report r alone.
func reporting(r Report) Status {
	return Status{State: r.State, Message: r.Message, Since: r.Since, Reports: []Report{r}}
}

func TestWaitOutcomes(t *testing.T) {
	// Each report arrives as the wait starts, so after is how long it must stand.
	tests := []struct {
		name   string
		status func(now time.Time) Status
		want   Outcome // zero for none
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
		}, Outcome{Status: "stalled"}, 15 * time.Minute},
		{"idle", func(now time.Time) Status {
			return reporting(Report{State: "idle", Since: now})
		}, Outcome{Status: "stalled"}, 15 * time.Minute},
		{"working, however long", func(now time.Time) Status {
			return reporting(Report{State: "working", Since: now.Add(-time.Hour)})
		}, Outcome{}, 0},
		{"idle with nothing reported", func(time.Time) Status { return Status{State: "idle"} }, Outcome{}, 0},
		{"unknown", func(time.Time) Status { return Status{State: Unknown} }, Outcome{}, 0},
		{"unreachable", nil, Outcome{}, 0},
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
				got, err := c.Wait(trails, "t", limit)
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

// An outcome is returned once, by whichever wait sees it first; a later report is new.
func TestWaitOnce(t *testing.T) {
	c, trails, hosts := waiter(t, "# t\n\n- [ ] worker devbox/a\n- [ ] worker devbox/b\n\n## Notes\n")
	synctest.Test(t, func(t *testing.T) {
		first := time.Now()
		hosts.set("devbox/a", reporting(Report{State: "done", Message: "round 1", Since: first}))
		hosts.set("devbox/b", Status{State: "exited"})
		next := func() string {
			t.Helper()
			o, err := c.Wait(trails, "t", time.Minute)
			if errors.Is(err, ErrTimeout) {
				return ""
			}
			if err != nil {
				t.Fatal(err)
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
		hosts.set("devbox/a", reporting(Report{State: "done", Message: "round 2", Since: time.Now()}))
		for _, want := range []string{"a done round 2", ""} {
			if got := next(); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
		// Two waits at once report an outcome once between them.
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

// An ended session has no report to date it: its end is told once, and again only after
// the session was seen up.
func TestWaitEndsAgain(t *testing.T) {
	c, trails, hosts := waiter(t, oneWorker)
	synctest.Test(t, func(t *testing.T) {
		for i, tt := range []struct {
			status Status // an empty one leaves the host unreachable
			want   string
		}{
			{Status{State: "gone"}, "gone"},
			{Status{State: "gone"}, ""},
			{Status{}, ""},
			{Status{State: "gone"}, ""},
			{Status{State: "working"}, ""},
			{Status{State: "gone"}, "gone"},
			{Status{State: "exited"}, "exited"},
			{Status{State: "idle"}, ""},
			{Status{State: "exited"}, "exited"},
		} {
			if tt.status.State == "" {
				hosts.drop("devbox/a")
			} else {
				hosts.set("devbox/a", tt.status)
			}
			o, err := c.Wait(trails, "t", time.Second)
			if err != nil && !errors.Is(err, ErrTimeout) {
				t.Fatal(err)
			}
			if o.Status != tt.want {
				t.Errorf("look %d, %q: got %q, want %q", i, tt.status.State, o.Status, tt.want)
			}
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
			o, err := c.Wait(trails, "t", time.Minute)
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
		// Only a message that starts with a PR URL delivers a PR.
		round(Report{State: "done", Message: "see " + pr})
		round(Report{State: "error", Message: pr})
		trailIs("# t\n\n- [ ] worker devbox/a\n- [ ] release\n\n## Notes\n")
		round(Report{State: "done", Message: pr + " @ 3f2a1c9: green"})
		with := "# t\n\n- [ ] o/r#12\n- [ ] worker devbox/a\n- [ ] release\n\n## Notes\n"
		trailIs(with)
		// A later round names the PR again.
		round(Report{State: "done", Title: "partial", Message: pr + "/files: half"})
		trailIs(with)
		// A worker's text reaches the terminal and the trail without control characters,
		// so it can't add a line to either.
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

// The trail is read for every look, so a wait covers the workers added meanwhile and ends
// once none is left to follow.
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
				o, err := c.Wait(trails, "t", 0)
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

		// One question per host and look, never about the ticked one.
		hosts.mu.Lock()
		asked := slices.Clone(hosts.asked)
		hosts.mu.Unlock()
		slices.Sort(asked)
		if got := slices.Compact(slices.Clone(asked)); !slices.Equal(got, []string{"devbox: a", "other: b"}) || len(asked) != 5 {
			t.Errorf("asked %q", asked)
		}
		// What the hosts said is cached for the views.
		if got := c.Status(trail.Worker{Host: "devbox", Name: "a"}); got.State != "working" {
			t.Errorf("cached %+v", got)
		}

		done = wait()
		time.Sleep(7 * time.Second)
		for _, n := range []int{1, 3} {
			if err := trails.Tick("t", n); err != nil {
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
