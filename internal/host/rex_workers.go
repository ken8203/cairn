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
	Kind    string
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
	Windows []rexWindowView `json:"windows"`
	Blocks  []rexTerminal   `json:"blocks"`
}

type rexWindowView struct {
	Session string `json:"session_id"`
	Label   string `json:"label"`
	Focused string `json:"focused_block_id"`
}

type rexTerminal struct {
	Session string `json:"session_id"`
	Block   string `json:"block_id"`
	Running bool   `json:"running"`
	// PID is of the program the terminal was started with.
	PID       int         `json:"pid"`
	Processes []rexOwner  `json:"processes"`
	Records   []rexRecord `json:"records"`
}

type rexRecord struct {
	WorkerReport
	App string `json:"app"`
	// Owner is the terminal's foreground process when the report arrived, nil if Rex
	// couldn't tell. Rex says to compare the name too, since pids are reused.
	Owner *rexOwner `json:"owner"`
}

type rexOwner struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
}

// idle ranks lowest, as does a state not listed, which Rex says to read as idle.
var rexRank = map[string]int{"blocked": 4, "error": 3, "working": 2, "done": 1}

func RexWorkers(server string, names []string) (map[string]WorkerStatus, error) {
	sessions, err := rexSessions(server, names...)
	if err != nil {
		return nil, err
	}
	got := map[string]WorkerStatus{}
	for _, name := range names {
		if s, ok := sessions[name]; ok {
			got[name] = s.status()
		} else {
			got[name] = WorkerStatus{State: "gone"}
		}
	}
	return got, nil
}

// RexState is the sessions of one label taken together. Worker says one of them has a
// worker window.
type RexState struct {
	State  string
	Worker bool
}

// RexStates is of every session of a server, by label, for telling whether one may be
// ended: working or blocked while any report says so, else as a worker step shows it.
func RexStates(server string) (map[string]RexState, error) {
	sessions, err := rexSessions(server)
	if err != nil {
		return nil, err
	}
	states := map[string]RexState{}
	for label, s := range sessions {
		status := s.status()
		state := RexState{status.State, slices.ContainsFunc(s.Windows, rexWindowView.worker)}
		// The most pressing first, so blocked is found before working.
		if i := slices.IndexFunc(status.Reports, func(r WorkerReport) bool { return rexBusy(r.State) }); i >= 0 {
			state.State = status.Reports[i].State
		}
		states[label] = state
	}
	return states, nil
}

func rexBusy(state string) bool { return state == "working" || state == "blocked" }

// An agent is a terminal whose running program reports program status, which any program
// can; it is busy while one of its reports is working or blocked. Rex keeps a done or
// error report after its program ends, as in a shell whose agent has quit, so a report
// counts only while its owner is there.
func RexAgents(server string) (total, busy int, err error) {
	sessions, err := rexSessions(server)
	if err != nil {
		return 0, 0, err
	}
	for _, s := range sessions {
		for _, b := range s.Blocks {
			if !b.Running {
				continue
			}
			live := slices.DeleteFunc(b.Records, func(r rexRecord) bool {
				return r.Owner != nil && !slices.Contains(b.Processes, *r.Owner)
			})
			if len(live) == 0 {
				continue
			}
			total++
			if slices.ContainsFunc(live, func(r rexRecord) bool { return rexBusy(r.State) }) {
				busy++
			}
		}
	}
	return total, busy, nil
}

// rexSessions asks about the sessions with these labels, or about every one.
func rexSessions(server string, names ...string) (map[string]rexSession, error) {
	args := []string{"do", "-", "--all"}
	if len(names) > 0 {
		b, err := json.Marshal(map[string][]string{"names": names})
		if err != nil {
			return nil, err
		}
		args = append(args, "--args", string(b))
	}
	out, err := rexOn(server, rexWorkersLua, args...)
	if err != nil {
		return nil, err
	}
	var res struct {
		Sessions map[string]rexSession `json:"sessions"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("rex %s: %w", server, err)
	}
	// cairn's own records are for the user: a panel's are about other workers.
	for _, s := range res.Sessions {
		for i, b := range s.Blocks {
			s.Blocks[i].Records = slices.DeleteFunc(b.Records, func(r rexRecord) bool { return r.App == "cairn" })
		}
	}
	return res.Sessions, nil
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
		running = running || b.Running
		for _, r := range b.Records {
			switch {
			case b.Running:
				live = append(live, r.WorkerReport)
			case r.State == "done" || r.State == "error":
				left = append(left, r.WorkerReport)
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
		st.Message, st.Kind, st.Since = r.Message, r.Kind, r.Since
	}
	return st
}
