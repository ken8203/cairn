package host

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// at is a time within the hour the tests' reports arrive in.
func at(minute int) time.Time { return time.Date(2026, 12, 1, 10, minute, 0, 0, time.UTC) }

// fakeRex puts on PATH a rex that answers with reply, keeping what it read in stdin.
func fakeRex(t *testing.T, reply string) (dir string, log func() []string) {
	t.Helper()
	dir, log = fakeCLIs(t, map[string]string{"rex": "cat > stdin\ncat reply"})
	if err := os.WriteFile(filepath.Join(dir, "reply"), []byte(reply+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, log
}

func TestRexWorkers(t *testing.T) {
	clearEnv(t)
	record := func(state, msg string, minute int) string {
		return `{"app":"a","state":"` + state + `","msg":"` + msg + `","updated_at":"` + at(minute).Format(time.RFC3339) + `"}`
	}
	running := func(records ...string) string {
		if len(records) == 0 {
			return `{"running":true}`
		}
		return `{"running":true,"records":[` + strings.Join(records, ",") + `]}`
	}
	session := func(blocks ...string) string { return `{"blocks":[` + strings.Join(blocks, ",") + `]}` }

	tests := []struct {
		name, session string
		want          WorkerStatus
	}{
		{"blocked over all, across blocks", session(
			running(record("working", "w", 9), record("error", "e", 9)),
			running(record("blocked", "which branch?", 1), record("done", "d", 9))),
			WorkerStatus{State: "blocked", Message: "which branch?", Since: at(1)}},
		{"error over working", session(running(record("working", "", 9), record("error", "boom", 1))),
			WorkerStatus{State: "error", Message: "boom", Since: at(1)}},
		{"working over done", session(running(record("done", "d", 9), record("working", "", 1))),
			WorkerStatus{State: "working", Since: at(1)}},
		{"done over idle", session(running(record("idle", "i", 9), record("done", "", 1))),
			WorkerStatus{State: "done", Since: at(1)}},
		{"a message over none, though older", session(running(record("done", "PR #12 green", 1), record("done", "", 9))),
			WorkerStatus{State: "done", Message: "PR #12 green", Since: at(1)}},
		{"the newest of equals", session(running(record("blocked", "new", 5), record("blocked", "old", 1))),
			WorkerStatus{State: "blocked", Message: "new", Since: at(5)}},
		{"a state cairn doesn't know is idle", session(running(record("napping", "z", 3))),
			WorkerStatus{State: "idle", Message: "z", Since: at(3)}},
		{"nothing reported", session(running()), WorkerStatus{State: "idle"}},
		{"its program ended", session(`{"running":false,"records":[` + record("working", "w", 9) + `]}`),
			WorkerStatus{State: "exited"}},
		{"an ended block's reports are stale", session(`{"running":false,"records":[`+record("blocked", "old", 9)+`]}`, running(record("working", "", 1))),
			WorkerStatus{State: "working", Since: at(1)}},
		{"no block to look into", `{}`, WorkerStatus{State: "unknown"}},
		{"no such session", "", WorkerStatus{State: "gone"}},
	}
	var names, sessions []string
	for i, tt := range tests {
		name := "w" + string(rune('a'+i))
		names = append(names, name)
		if tt.session != "" {
			sessions = append(sessions, `"`+name+`":`+tt.session)
		}
	}
	dir, log := fakeRex(t, `{"sessions":{`+strings.Join(sessions, ",")+`}}`)
	got, err := RexWorkers("devbox", names)
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		if g := got[names[i]]; g.State != tt.want.State || g.Message != tt.want.Message || !g.Since.Equal(tt.want.Since) {
			t.Errorf("%s: %+v, want %+v", tt.name, g, tt.want)
		}
	}
	if len(got) != len(names) {
		t.Errorf("answered %+v", got)
	}
	wantLog(t, log(), `rex -S devbox do - --all --args {"names":["`+strings.Join(names, `","`)+`"]}`)
	if b, _ := os.ReadFile(filepath.Join(dir, "stdin")); string(b) != rexWorkersLua {
		t.Errorf("rex read %q", b)
	}
}

func TestRexWorkersFailing(t *testing.T) {
	clearEnv(t)
	for name, body := range map[string]string{
		"unreachable": "echo 'Error: connecting to Rex server' >&2; exit 1",
		"not JSON":    "echo oops",
	} {
		fakeCLIs(t, map[string]string{"rex": body})
		if got, err := RexWorkers("devbox", []string{"x"}); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// Every report that still stands comes with the status, with its title and kind.
func TestRexWorkerReports(t *testing.T) {
	clearEnv(t)
	record := func(fields, minute string) string {
		return `{` + fields + `,"updated_at":"2026-12-01T10:0` + minute + `:00Z"}`
	}
	reply := `{"sessions":{
		"w":{"blocks":[
			{"running":true,"records":[` + record(`"state":"working","app":"claude-code"`, "5") + `,` +
		record(`"state":"done","app":"delegate","id":"task","title":"partial","msg":"half"`, "4") + `,` +
		record(`"state":"blocked","kind":"permission","msg":"run it?"`, "3") + `]},
			{"running":false,"records":[` + record(`"state":"blocked","kind":"question","msg":"stale"`, "9") + `,` +
		record(`"state":"working"`, "9") + `,` + record(`"state":"idle"`, "9") + `,` +
		record(`"state":"error","msg":"build broke"`, "2") + `]}]},
		"over":{"blocks":[{"running":false,"records":[` + record(`"state":"done","msg":"bye"`, "1") + `]}]}
	}}`
	fakeRex(t, reply)
	got, err := RexWorkers("devbox", []string{"w", "over"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]WorkerReport{
		// Most pressing first; of an ended block only done and error outlive its program.
		"w": {
			{State: "blocked", Kind: "permission", Message: "run it?", Since: at(3)},
			{State: "error", Message: "build broke", Since: at(2)},
			{State: "working", Since: at(5)},
			{State: "done", Title: "partial", Message: "half", Since: at(4)},
		},
		"over": {{State: "done", Message: "bye", Since: at(1)}},
	} {
		if !slices.Equal(got[name].Reports, want) {
			t.Errorf("%s: %+v", name, got[name].Reports)
		}
	}
	if w := got["w"]; w.State != "blocked" || w.Message != "run it?" {
		t.Errorf("w: %+v", w)
	}
	if over := got["over"]; over.State != "exited" || over.Message != "" || !over.Since.IsZero() {
		t.Errorf("over: %+v", over)
	}
}
