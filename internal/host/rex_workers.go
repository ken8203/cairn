package host

import (
	"cmp"
	_ "embed"
	json "encoding/json/v2"
	"fmt"
	"slices"
	"time"
)

//go:embed rex_workers.lua
var rexWorkersLua string

type WorkerStatus struct {
	State   string
	Message string
	Since   time.Time
	// Reports are the records of the session's running programs, and the done and error
	// ones OSC 7501 keeps past a program's end, the most pressing first.
	Reports []WorkerReport
}

type WorkerReport struct {
	State   string    `json:"state"`
	Message string    `json:"msg"`
	Kind    string    `json:"kind"`
	Title   string    `json:"title"`
	Since   time.Time `json:"updated_at"`
}

type rexSession struct {
	Blocks []struct {
		Running bool           `json:"running"`
		Records []WorkerReport `json:"records"`
	} `json:"blocks"`
}

// idle ranks lowest, as does a state not listed, which Rex says to read as idle.
var rexRank = map[string]int{"blocked": 4, "error": 3, "working": 2, "done": 1}

func RexWorkers(server string, names []string) (map[string]WorkerStatus, error) {
	args, err := json.Marshal(map[string][]string{"names": names})
	if err != nil {
		return nil, err
	}
	out, err := cli(rexWorkersLua, rexBin(), "-S", server, "do", "-", "--all", "--args", string(args))
	if err != nil {
		return nil, err
	}
	var res struct {
		Sessions map[string]rexSession `json:"sessions"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("rex %s: %w", server, err)
	}
	got := map[string]WorkerStatus{}
	for _, name := range names {
		if s, ok := res.Sessions[name]; ok {
			got[name] = s.status()
		} else {
			got[name] = WorkerStatus{State: "gone"}
		}
	}
	return got, nil
}

func pressing(a, b WorkerReport) int {
	return cmp.Or(
		cmp.Compare(rexRank[a.State], rexRank[b.State]),
		cmp.Compare(min(len(a.Message), 1), min(len(b.Message), 1)),
		a.Since.Compare(b.Since),
	)
}

func (s rexSession) status() WorkerStatus {
	if len(s.Blocks) == 0 {
		return WorkerStatus{State: "unknown"}
	}
	running := false
	var live, left []WorkerReport
	for _, b := range s.Blocks {
		if b.Running {
			running = true
			live = append(live, b.Records...)
			continue
		}
		for _, r := range b.Records {
			if r.State == "done" || r.State == "error" {
				left = append(left, r)
			}
		}
	}
	st := WorkerStatus{State: "idle", Reports: slices.Concat(live, left)}
	slices.SortStableFunc(st.Reports, func(a, b WorkerReport) int { return pressing(b, a) })
	switch {
	case !running:
		st.State = "exited"
	case len(live) > 0:
		r := slices.MaxFunc(live, pressing)
		if rexRank[r.State] > 0 {
			st.State = r.State
		}
		st.Message, st.Since = r.Message, r.Since
	}
	return st
}
