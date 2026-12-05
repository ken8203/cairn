// Package worker keeps what hosts say about workers, the agents that worker steps follow,
// in a short-lived cache shared by every cairn process.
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

// Unknown is the state of a worker whose host hasn't answered, or couldn't.
const Unknown = "unknown"

// Status is what a worker's host says of it, as cached.
type Status struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	// Since is when the report behind State arrived, zero when unknown.
	Since time.Time `json:"since,omitzero"`
	// Reports are all that stand in the worker's session, the most pressing first, as
	// its host just gave them; the cache keeps only the status.
	Reports []Report `json:"-"`
}

// Report is a status a program in a worker's session reported on its terminal.
type Report struct {
	State, Message, Kind, Title string
	Since                       time.Time
}

// Cache keeps each worker's status in Dir for TTL, asking a host about its stale ones
// with Query.
type Cache struct {
	Dir   string
	TTL   time.Duration
	Query func(host string, names []string) (map[string]Status, error)
}

// file is workers/<host>/<name>.json under Dir.
func (c Cache) file(w trail.Worker) string {
	host := w.Host
	// . and .. would leave the cache; no host label holds a %.
	if host == "." || host == ".." {
		host = strings.ReplaceAll(host, ".", "%2E")
	}
	return filepath.Join(c.Dir, "workers", host, w.Name+".json")
}

// Fresh reports whether the worker's status was asked for within TTL.
func (c Cache) Fresh(w trail.Worker) bool {
	fi, err := os.Stat(c.file(w))
	return err == nil && time.Since(fi.ModTime()) < c.TTL
}

// Asked reports whether the worker's host has been asked about it, however long ago.
func (c Cache) Asked(w trail.Worker) bool {
	_, err := os.Stat(c.file(w))
	return err == nil
}

// Status is the worker's cached status, Unknown until its host has been asked.
func (c Cache) Status(w trail.Worker) Status {
	var s Status
	b, err := os.ReadFile(c.file(w))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return Status{State: Unknown}
	}
	return s
}

// Refresh asks about the workers whose status is stale, or all of them with force: one
// question per host, to the hosts at once. It returns what it found of those it asked
// about.
func (c Cache) Refresh(force bool, workers []trail.Worker) map[trail.Worker]Status {
	stale := map[string][]string{} // names by host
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

// fetch asks a host about its workers, and caches and returns what it says. Those it
// can't answer for are Unknown, so an unreachable host isn't asked again until TTL has
// passed.
func (c Cache) fetch(host string, names []string) map[trail.Worker]Status {
	got, err := c.Query(host, names)
	found := map[trail.Worker]Status{}
	for _, name := range names {
		s, ok := got[name]
		if err != nil || !ok {
			s = Status{State: Unknown}
		}
		w := trail.Worker{Host: host, Name: name}
		found[w] = s
		file := c.file(w)
		b, err := json.Marshal(s)
		if err == nil && os.MkdirAll(filepath.Dir(file), 0o755) == nil {
			trail.WriteAtomic(file, b)
		}
	}
	return found
}
