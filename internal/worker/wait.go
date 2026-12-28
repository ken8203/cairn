package worker

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

const (
	pollEvery = 5 * time.Second
	// A permission UI may resolve its own block at once, as Claude Code's auto mode does.
	blockedAfter = 30 * time.Second
	stalledAfter = 5 * time.Minute
	// Claude Code reports working again as each tool call starts and ends, so a turn gets
	// this old only inside one step.
	workingAfter     = 60 * time.Minute
	unreachableAfter = 5 * time.Minute
)

var (
	ErrTimeout      = errors.New("nothing new")
	errNoneUnderway = errors.New("no worker is underway")
)

type Outcome struct {
	Worker  string    `json:"worker"`
	Host    string    `json:"host"`
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Message string    `json:"message,omitempty"`
	Kind    string    `json:"kind,omitempty"`
	Since   time.Time `json:"since,omitzero"`
}

func (r Report) delivery() string {
	switch {
	case r.State != "done" || r.Message == "":
		return ""
	case r.Title == "partial":
		return "partial"
	}
	return "done"
}

func (s Status) ended() bool { return s.State == "exited" || s.State == "gone" }

func (s Status) finished() string {
	for _, r := range s.Reports {
		if d := r.delivery(); d != "" {
			return d
		}
	}
	if s.ended() {
		return s.State
	}
	return ""
}

func (s Status) lastReport() time.Time {
	at := s.Since
	for _, r := range s.Reports {
		if r.State == s.State && r.Since.After(at) {
			at = r.Since
		}
	}
	return at
}

func outcomes(w trail.Worker, s Status, now time.Time) []Outcome {
	var out []Outcome
	add := func(status string, r Report) {
		out = append(out, Outcome{
			Worker: w.String(), Host: w.Host, Name: w.Name, Status: status,
			Message: trail.StripControl(r.Message), Kind: trail.StripControl(r.Kind), Since: r.Since,
		})
	}
	for _, r := range s.Reports {
		switch delivery := r.delivery(); {
		case delivery != "":
			add(delivery, r)
		case r.State == "error":
			add("error", r)
		case r.State == "blocked" && (r.Kind == "question" || now.Sub(r.Since) >= blockedAfter):
			add("blocked", r)
		}
	}
	quiet := s.State == "idle" || s.State == "done" && s.Message == ""
	since := s.lastReport()
	var stood time.Duration
	if !since.IsZero() {
		stood = now.Sub(since)
	}
	switch {
	case s.ended():
		add(s.State, Report{})
	case s.State == Unknown && stood >= unreachableAfter:
		add("unreachable", Report{Since: since})
	case quiet && stood >= stalledAfter, s.State == "working" && stood >= workingAfter:
		add("stalled", Report{Message: s.Message, Since: since})
	}
	return out
}

func (o Outcome) key() string {
	return o.Worker + " " + o.Status + " " + o.Since.UTC().Format(time.RFC3339Nano)
}

func (o Outcome) record(trails trail.Store, name string) error {
	switch o.Status {
	case "done", "partial":
		if urls := trail.LeadingURLs(o.Message); len(urls) > 0 {
			return trails.Add(name, true, urls...)
		}
	case "blocked":
		if o.Message != "" {
			return trails.Note(name, o.Name+" asks: "+o.Message)
		}
	}
	return nil
}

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

func endKeys(worker string) []string {
	return []string{
		Outcome{Worker: worker, Status: "exited"}.key(),
		Outcome{Worker: worker, Status: "gone"}.key(),
	}
}

func (c Cache) claim(trails trail.Store, name string, o Outcome, tell func(Outcome) error) (claimed bool, err error) {
	err = c.editReported(name, func(keys []string) ([]string, error) {
		n := len(keys)
		if !slices.Contains(keys, o.key()) {
			if err := tell(o); err != nil {
				return nil, err
			}
			if err := o.record(trails, name); err != nil {
				return nil, err
			}
			claimed = true
			keys = append(keys, o.key())
		}
		if o.Status == "done" || o.Status == "partial" {
			for _, end := range endKeys(o.Worker) {
				if !slices.Contains(keys, end) {
					keys = append(keys, end)
				}
			}
		}
		if len(keys) == n {
			return nil, nil
		}
		return keys, nil
	})
	return claimed, err
}

func (c Cache) reopen(name string, underway []trail.Worker) error {
	var ends []string
	for _, w := range underway {
		ends = append(ends, endKeys(w.String())...)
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

func (c Cache) Wait(trails trail.Store, name string, limit time.Duration, tell func(Outcome) error) error {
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
			return errors.New("no workers to wait for")
		}
		found := c.Refresh(true, workers)
		var underway []trail.Worker
		var finished []string
		for _, w := range workers {
			s := found[w]
			switch how := s.finished(); {
			case how == "":
				if s.State != Unknown {
					underway = append(underway, w)
				}
			case s.State != "blocked" && s.State != "error":
				finished = append(finished, w.String()+" "+how)
			}
		}
		if err := c.reopen(name, underway); err != nil {
			return err
		}
		for _, w := range workers {
			for _, o := range outcomes(w, found[w], time.Now()) {
				claimed, err := c.claim(trails, name, o, tell)
				if claimed || err != nil {
					return err
				}
			}
		}
		if len(finished) == len(workers) {
			return fmt.Errorf("%w: %s", errNoneUnderway, strings.Join(finished, ", "))
		}
		pause := pollEvery
		if limit > 0 {
			left := limit - time.Since(start)
			if left <= 0 {
				return fmt.Errorf("%w within %ds", ErrTimeout, int(limit.Seconds()))
			}
			pause = min(pause, left)
		}
		time.Sleep(pause)
	}
}
