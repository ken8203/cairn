package worker

import (
	json "encoding/json/v2"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

const Unknown = "unknown"

type Status struct {
	State   string    `json:"state"`
	Message string    `json:"message,omitempty"`
	Kind    string    `json:"kind,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	Reports []Report  `json:"-"`
}

type Report struct {
	State, Message, Kind, Title string
	Since                       time.Time
}

type Cache struct {
	Dir   string
	TTL   time.Duration
	Query func(host string, names []string) (map[string]Status, error)
}

func (c Cache) file(w trail.Worker) string {
	host := w.Host
	if host == "." || host == ".." {
		host = strings.ReplaceAll(host, ".", "%2E")
	}
	return filepath.Join(c.Dir, "workers", host, w.Name+".json")
}

func (c Cache) Fresh(w trail.Worker) bool {
	fi, err := os.Stat(c.file(w))
	return err == nil && time.Since(fi.ModTime()) < c.TTL
}

func (c Cache) Asked(w trail.Worker) bool {
	_, err := os.Stat(c.file(w))
	return err == nil
}

// An unknown worker's cached Since is when its outage began. Views and `show --json` read
// since as when a report arrived, so they get none.
func (c Cache) Status(w trail.Worker) Status {
	s := c.cached(w)
	if s.State == Unknown {
		s.Since = time.Time{}
	}
	return s
}

func (c Cache) cached(w trail.Worker) Status {
	var s Status
	b, err := os.ReadFile(c.file(w))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return Status{State: Unknown}
	}
	return s
}

func (c Cache) Refresh(force bool, workers []trail.Worker) map[trail.Worker]Status {
	stale := map[string][]string{}
	for _, w := range workers {
		if (force || !c.Fresh(w)) && !slices.Contains(stale[w.Host], w.Name) {
			stale[w.Host] = append(stale[w.Host], w.Name)
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	found := map[trail.Worker]Status{}
	for host, names := range stale {
		wg.Go(func() {
			got := c.fetch(host, names)
			mu.Lock()
			defer mu.Unlock()
			maps.Copy(found, got)
		})
	}
	wg.Wait()
	return found
}

func (c Cache) fetch(host string, names []string) map[trail.Worker]Status {
	got, err := c.Query(host, names)
	found := map[trail.Worker]Status{}
	for _, name := range names {
		s, ok := got[name]
		if err != nil || !ok {
			s = Status{State: Unknown}
		}
		w := trail.Worker{Host: host, Name: name}
		if s.State == Unknown {
			s.Since = time.Now()
			if was := c.cached(w); was.State == Unknown && !was.Since.IsZero() {
				s.Since = was.Since
			}
		}
		found[w] = s
		file := c.file(w)
		b, err := json.Marshal(s)
		if err == nil && os.MkdirAll(filepath.Dir(file), 0o755) == nil {
			trail.WriteAtomic(file, b)
		}
	}
	return found
}
