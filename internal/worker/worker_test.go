package worker

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

func TestCache(t *testing.T) {
	since := time.Date(2026, 12, 1, 10, 0, 0, 500, time.UTC)
	var mu sync.Mutex
	var asked []string
	down := map[string]bool{}
	c := Cache{Dir: t.TempDir(), TTL: time.Minute, Query: func(host string, names []string) (map[string]Status, error) {
		mu.Lock()
		defer mu.Unlock()
		slices.Sort(names)
		asked = append(asked, host+": "+strings.Join(names, " "))
		if down[host] {
			return nil, errors.New("unreachable")
		}
		got := map[string]Status{}
		for _, n := range names {
			got[n] = Status{State: "blocked", Message: "which branch?", Since: since}
		}
		return got, nil
	}}
	a, b, d := trail.Worker{Host: "devbox", Name: "a"}, trail.Worker{Host: "devbox", Name: "b"}, trail.Worker{Host: "other", Name: "d"}
	ask := func(force bool, ws ...trail.Worker) []string {
		asked = nil
		c.Refresh(force, ws)
		slices.Sort(asked)
		return asked
	}

	if got := c.Status(a); !reflect.DeepEqual(got, Status{State: Unknown}) || c.Fresh(a) || c.Asked(a) {
		t.Errorf("before asking: %+v", got)
	}
	// One question per host, each worker once.
	if got := ask(false, a, b, a, d); !slices.Equal(got, []string{"devbox: a b", "other: d"}) {
		t.Errorf("asked %q", got)
	}
	if got := c.Status(a); got.State != "blocked" || got.Message != "which branch?" || !got.Since.Equal(since) {
		t.Errorf("cached %+v", got)
	}
	if got := ask(false, a, b, d); len(got) != 0 {
		t.Errorf("asked about fresh ones: %q", got)
	}
	old := time.Now().Add(-c.TTL)
	if err := os.Chtimes(c.file(b), old, old); err != nil {
		t.Fatal(err)
	}
	if got := ask(false, a, b, d); !slices.Equal(got, []string{"devbox: b"}) || !c.Asked(b) {
		t.Errorf("asked %q for the stale one", got)
	}
	// A forced refresh asks about all; a host that fails leaves its workers unknown, and
	// is not asked again at once.
	down["devbox"] = true
	if got := ask(true, a, d); !slices.Equal(got, []string{"devbox: a", "other: d"}) {
		t.Errorf("forced: %q", got)
	}
	if got := c.Status(a); !reflect.DeepEqual(got, Status{State: Unknown}) || !c.Fresh(a) {
		t.Errorf("unreachable: %+v", got)
	}
	if got := c.Status(d); got.State != "blocked" {
		t.Errorf("the other host: %+v", got)
	}
}

func TestFileStaysInCache(t *testing.T) {
	c := Cache{Dir: t.TempDir()}
	seen := map[string]trail.Worker{}
	for _, w := range []trail.Worker{{Host: "..", Name: ".."}, {Host: ".", Name: "x"}, {Host: "_", Name: "x"}, {Host: "devbox", Name: "x"}} {
		file := c.file(w)
		if rel, err := filepath.Rel(filepath.Join(c.Dir, "workers"), file); err != nil || strings.Count(rel, "/") != 1 || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "./") {
			t.Errorf("%v: %s", w, file)
		}
		seen[file] = w
	}
	if len(seen) != 4 {
		t.Errorf("workers share a file: %v", slices.Collect(maps.Values(seen)))
	}
}
