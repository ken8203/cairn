package worker

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

const (
	pollEvery = 5 * time.Second
	// A permission UI may resolve its own block at once, as Claude Code's auto mode does.
	blockedAfter = 30 * time.Second
	// An idle agent may yet wake, as when a command it left running ends.
	stalledAfter = 15 * time.Minute
)

// ErrTimeout is Wait's error once its time is up.
var ErrTimeout = errors.New("nothing new")

// Outcome is news of a worker that calls for a look, as `cairn wait` prints it.
type Outcome struct {
	Worker string `json:"worker"`
	Host   string `json:"host"`
	Name   string `json:"name"`
	// Status is done, partial, blocked, error, exited, gone or stalled.
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Kind    string `json:"kind,omitempty"`
	// Since is when the report behind the outcome arrived, zero without one.
	Since time.Time `json:"since,omitzero"`
}

// outcomes are those a worker's status holds at now: what its reports say, in their
// order, then what has become of its session.
func outcomes(w trail.Worker, s Status, now time.Time) []Outcome {
	var out []Outcome
	add := func(status string, r Report) {
		out = append(out, Outcome{
			Worker: w.String(), Host: w.Host, Name: w.Name, Status: status,
			Message: trail.Clean(r.Message), Kind: trail.Clean(r.Kind), Since: r.Since,
		})
	}
	for _, r := range s.Reports {
		switch {
		case r.State == "done" && r.Message != "":
			if r.Title == "partial" {
				add("partial", r)
			} else {
				add("done", r)
			}
		case r.State == "error":
			add("error", r)
		case r.State == "blocked" && (r.Kind == "question" || now.Sub(r.Since) >= blockedAfter):
			add("blocked", r)
		}
	}
	quiet := s.State == "idle" || s.State == "done" && s.Message == ""
	switch {
	case s.State == "exited" || s.State == "gone":
		add(s.State, Report{})
	case quiet && !s.Since.IsZero() && now.Sub(s.Since) >= stalledAfter:
		add("stalled", Report{Message: s.Message, Since: s.Since})
	}
	return out
}

// key names an outcome among those of a trail; a worker that reports again does so at a
// new time.
func (o Outcome) key() string {
	return o.Worker + " " + o.Status + " " + o.Since.UTC().Format(time.RFC3339Nano)
}

// record writes on the trail what an outcome leaves behind: the PR a worker finished
// with, or the question it is held by.
func (o Outcome) record(trails trail.Store, name string) error {
	switch o.Status {
	case "done", "partial":
		if url := trail.LeadingURL(o.Message); url != "" {
			return trails.Add(name, true, url)
		}
	case "blocked":
		if o.Message != "" {
			return trails.Note(name, o.Name+" asks: "+o.Message)
		}
	}
	return nil
}

// editReported rewrites the keys of the outcomes reported on a trail, kept in
// reported/<trail>.json under Dir; an edit that returns nil leaves them. The lock lets
// waits running at once report an outcome once between them.
func (c Cache) editReported(name string, edit func([]string) ([]string, error)) error {
	dir := filepath.Join(c.Dir, "reported")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unlock, err := trail.Lock(filepath.Join(dir, "."+name+".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	file := filepath.Join(dir, name+".json")
	var keys []string
	if b, err := os.ReadFile(file); err == nil {
		json.Unmarshal(b, &keys)
	}
	if keys, err = edit(keys); err != nil || keys == nil {
		return err
	}
	b, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	return trail.WriteAtomic(file, b)
}

// claim records o on the trail and marks it reported there, unless it already is, and
// reports whether it did.
func (c Cache) claim(trails trail.Store, name string, o Outcome) (claimed bool, err error) {
	err = c.editReported(name, func(keys []string) ([]string, error) {
		if slices.Contains(keys, o.key()) {
			return nil, nil
		}
		// Recorded before it is marked, so a failed write is tried again.
		if err := o.record(trails, name); err != nil {
			return nil, err
		}
		claimed = true
		return append(keys, o.key()), nil
	})
	return claimed, err
}

// reopen forgets that the sessions of workers now up were reported exited or gone. Such
// an end has no time to tell it from the next one.
func (c Cache) reopen(name string, up []trail.Worker) error {
	var ends []string
	for _, w := range up {
		for _, status := range []string{"exited", "gone"} {
			ends = append(ends, Outcome{Worker: w.String(), Status: status}.key())
		}
	}
	return c.editReported(name, func(keys []string) ([]string, error) {
		n := len(keys)
		keys = slices.DeleteFunc(keys, func(k string) bool { return slices.Contains(ends, k) })
		if len(keys) == n {
			return nil, nil
		}
		return keys, nil
	})
}

// Wait looks at the unticked worker steps of trail name until one has an outcome not yet
// reported on that trail, which it records there and returns. The steps are read again
// for every look, and what the hosts answer is cached. It gives up with ErrTimeout once
// limit has passed, unless limit is zero.
func (c Cache) Wait(trails trail.Store, name string, limit time.Duration) (Outcome, error) {
	start := time.Now()
	for {
		var workers []trail.Worker
		steps, _ := trails.Load(name)
		for _, s := range steps {
			if s.Followed() {
				workers = append(workers, s.Worker)
			}
		}
		if len(workers) == 0 {
			return Outcome{}, errors.New("no workers to wait for")
		}
		found := c.Refresh(true, workers)
		var up []trail.Worker
		for _, w := range workers {
			if state := found[w].State; state != Unknown && state != "exited" && state != "gone" {
				up = append(up, w)
			}
		}
		if err := c.reopen(name, up); err != nil {
			return Outcome{}, err
		}
		for _, w := range workers {
			for _, o := range outcomes(w, found[w], time.Now()) {
				claimed, err := c.claim(trails, name, o)
				if err != nil {
					return Outcome{}, err
				}
				if claimed {
					return o, nil
				}
			}
		}
		pause := pollEvery
		if limit > 0 {
			left := limit - time.Since(start)
			if left <= 0 {
				return Outcome{}, fmt.Errorf("%w within %ds", ErrTimeout, int(limit.Seconds()))
			}
			pause = min(pause, left)
		}
		time.Sleep(pause)
	}
}
