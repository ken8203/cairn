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

// WorkerStatus is what a Rex server says of a session an agent works in.
type WorkerStatus struct {
	// State is blocked, error, working, done or idle as its programs report it, exited
	// once its program has ended, gone without such a session, or unknown when Rex can't
	// look into it.
	State   string
	Message string
	// Since is when the report behind State arrived, zero without one.
	Since time.Time
}

type rexSession struct {
	Blocks []struct {
		Running bool        `json:"running"`
		Records []rexRecord `json:"records"`
	} `json:"blocks"`
}

// rexRecord is a status a program reported on its terminal with OSC 7501.
type rexRecord struct {
	State   string    `json:"state"`
	Message string    `json:"msg"`
	Updated time.Time `json:"updated_at"`
}

// rexRank orders states by how much they call for a look. idle ranks lowest, as does a
// state not listed, which Rex says to read as idle.
var rexRank = map[string]int{"blocked": 4, "error": 3, "working": 2, "done": 1}

// RexWorkers asks a Rex server, named by host label or address, about the sessions
// labelled names, all in one call. It answers for every name.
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

// status is the most pressing report from the session's running programs: by state, then
// one with a message over one without, then the newest. A message says more than the bare
// state an agent reports as its turn ends, however much later.
func (s rexSession) status() WorkerStatus {
	if len(s.Blocks) == 0 {
		return WorkerStatus{State: "unknown"}
	}
	running := false
	var records []rexRecord
	for _, b := range s.Blocks {
		if b.Running {
			running = true
			records = append(records, b.Records...)
		}
	}
	switch {
	case !running:
		return WorkerStatus{State: "exited"}
	case len(records) == 0:
		return WorkerStatus{State: "idle"}
	}
	r := slices.MaxFunc(records, func(a, b rexRecord) int {
		return cmp.Or(
			cmp.Compare(rexRank[a.State], rexRank[b.State]),
			cmp.Compare(min(len(a.Message), 1), min(len(b.Message), 1)),
			a.Updated.Compare(b.Updated),
		)
	})
	if rexRank[r.State] == 0 {
		r.State = "idle"
	}
	return WorkerStatus{State: r.State, Message: r.Message, Since: r.Updated}
}
