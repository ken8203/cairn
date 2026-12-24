package host

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func at(minute int) time.Time { return time.Date(2026, 12, 1, 10, minute, 0, 0, time.UTC) }

func fakeRex(t *testing.T, reply string) (dir string, log func() []string) {
	t.Helper()
	dir, log = fakeCLIs(t, map[string]string{"rex": "cat > stdin\ncat reply"})
	if err := os.WriteFile(filepath.Join(dir, "reply"), []byte(reply+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, log
}

func record(state, msg string, minute int) string {
	return `{"app":"a","state":"` + state + `","msg":"` + msg + `","updated_at":"` + at(minute).Format(time.RFC3339) + `"}`
}

func running(records ...string) string {
	if len(records) == 0 {
		return `{"running":true}`
	}
	return `{"running":true,"records":[` + strings.Join(records, ",") + `]}`
}

func session(blocks ...string) string { return `{"blocks":[` + strings.Join(blocks, ",") + `]}` }

func TestRexStates(t *testing.T) {
	clearEnv(t)
	dir, log := fakeRex(t, `{"sessions":{`+
		`"idle":`+session(running())+`,`+
		`"done":`+session(running(record("done", "d", 1)))+`,`+
		`"errored":`+session(running(record("error", "boom", 9), record("working", "", 1)))+`,`+
		`"asking":`+session(running(record("working", "", 9)), running(record("blocked", "q", 1)))+`,`+
		`"ended":`+session(`{"running":false,"records":[`+record("done", "d", 1)+`]}`)+`,`+
		`"opaque":{},`+
		`"shell":{"windows":[{"label":"shell"}]},`+
		`"delegated":{"windows":[{"label":"shell"},{"label":"delegate 2"}]}}}`)
	got, err := RexStates("devbox")
	// An error report must not hide a program still working beside it.
	want := map[string]RexState{"idle": {State: "idle"}, "done": {State: "done"}, "errored": {State: "working"}, "asking": {State: "blocked"}, "ended": {State: "exited"}, "opaque": {State: "unknown"}, "shell": {State: "unknown"}, "delegated": {"unknown", true}}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("states = %v, %v", got, err)
	}
	wantLog(t, log(), "rex -S devbox do - --all")
	if b, _ := os.ReadFile(filepath.Join(dir, "stdin")); !strings.Contains(string(b), "session.list") {
		t.Errorf("ran %q", b)
	}
}

func TestRexWorkers(t *testing.T) {
	clearEnv(t)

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
		{"cairn's own records are not the worker's", session(running(`{"app":"cairn","state":"blocked","msg":"merge?","updated_at":"2026-12-01T10:09:00Z"}`, record("working", "", 1))),
			WorkerStatus{State: "working", Since: at(1)}},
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

func TestRexWorkerReports(t *testing.T) {
	clearEnv(t)
	report := func(fields, minute string) string {
		return `{` + fields + `,"updated_at":"2026-12-01T10:0` + minute + `:00Z"}`
	}
	reply := `{"sessions":{
		"w":{"blocks":[
			{"running":true,"records":[` + report(`"state":"working","app":"claude-code"`, "5") + `,` +
		report(`"state":"done","app":"delegate","id":"task","title":"partial","msg":"half"`, "4") + `,` +
		report(`"state":"blocked","kind":"permission","msg":"run it?"`, "3") + `]},
			{"running":false,"records":[` + report(`"state":"blocked","kind":"question","msg":"stale"`, "9") + `,` +
		report(`"state":"working"`, "9") + `,` + report(`"state":"idle"`, "9") + `,` +
		report(`"state":"error","msg":"build broke"`, "2") + `]}]},
		"over":{"blocks":[{"running":false,"records":[` + report(`"state":"done","msg":"bye"`, "1") + `]}]}
	}}`
	fakeRex(t, reply)
	got, err := RexWorkers("devbox", []string{"w", "over"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]WorkerReport{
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
	if w := got["w"]; w.State != "blocked" || w.Message != "run it?" || w.Kind != "permission" {
		t.Errorf("w: %+v", w)
	}
	if over := got["over"]; over.State != "exited" || over.Message != "" || !over.Since.IsZero() {
		t.Errorf("over: %+v", over)
	}
}

func TestRexAgents(t *testing.T) {
	clearEnv(t)
	is := func(state string) string { return record(state, "", 0) }
	by := func(pid, name, state string) string {
		return `{"state":"` + state + `","updated_at":"2026-12-01T10:00:00Z","owner":{"pid":` + pid + `,"name":"` + name + `"}}`
	}
	shell := func(records ...string) string {
		return `{"running":true,"processes":[{"pid":1,"name":"bash"},{"pid":2,"name":"vim"}],"records":[` + strings.Join(records, ",") + `]}`
	}
	const cairns = `{"app":"cairn","id":"workers","state":"blocked","updated_at":"2026-12-01T10:00:00Z"}`
	dir, log := fakeRex(t, `{"sessions":{
		"a":`+session(running(is("working"), is("working")), running(is("done"), is("blocked")))+`,
		"":`+session(running(is("done")), running(is("idle")), running(is("error")))+`,
		"shell":`+session(running(), `{"running":false,"records":[`+is("working")+`]}`)+`,
		"left":`+session(shell(by("7", "claude", "done"), by("8", "codex", "working")), shell(by("2", "claude", "error")))+`,
		"asking":`+session(running(cairns), running(is("idle"), cairns))+`,
		"there":`+session(shell(by("7", "claude", "working"), by("2", "vim", "done")))+`,
		"empty":{}}}`)
	total, busy, err := RexAgents("devbox")
	if err != nil || total != 7 || busy != 2 {
		t.Errorf("RexAgents = %d, %d, %v", total, busy, err)
	}
	wantLog(t, log(), "rex -S devbox do - --all")
	if b, _ := os.ReadFile(filepath.Join(dir, "stdin")); string(b) != rexWorkersLua {
		t.Errorf("rex read %q", b)
	}

	fakeCLIs(t, map[string]string{"rex": "echo 'Error: connecting to Rex server' >&2; exit 1"})
	if _, _, err := RexAgents("devbox"); err == nil {
		t.Error("an unreachable server answered")
	}
}
