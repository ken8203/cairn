package host

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRexDispatch(t *testing.T) {
	dir, log := fakeCLIs(t, map[string]string{"rex": `echo "${REX_SESSION-unset} ${REX_BLOCK-unset}" >> env; cat > stdin; echo screen`})
	t.Setenv("REX_SESSION", "session:local")
	t.Setenv("REX_BLOCK", "block:local")
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return string(b)
	}

	if err := RexNew("devbox", "fix", "/w", []string{"claude", "-m", "a b"}); err != nil {
		t.Fatal(err)
	}
	if err := RexSend("devbox", "session:s1", "block:b1", "-x\ny"); err != nil {
		t.Fatal(err)
	}
	if got := read("stdin"); got != "-x\ny" {
		t.Errorf("sent %q", got)
	}
	if got, err := RexCapture("devbox", "fix"); err != nil || got != "screen\n" {
		t.Errorf("capture = %q, %v", got, err)
	}
	wantLog(t, log(),
		"rex -S devbox new fix --keep-open --window delegate --cwd /w -- claude -m a b",
		"rex -S devbox send -s session:s1 -b block:b1 --submit",
		"rex -S devbox capture -s fix --trim --unwrap",
	)
	if got := read("env"); got != "unset unset\nunset unset\nunset unset\n" {
		t.Errorf("the caller's pane reached another server: %q", got)
	}
}

func TestRexHas(t *testing.T) {
	for reply, want := range map[string]bool{`{"sessions":{}}`: false, `{"sessions":{"fix":{}}}`: true} {
		_, log := fakeRex(t, reply)
		if got, err := RexHas("devbox", "fix"); err != nil || got != want {
			t.Errorf("%s: %v, %v", reply, got, err)
		}
		wantLog(t, log(), `rex -S devbox do - --all --args {"names":["fix"]}`)
	}
}

func TestRexWorkerAgent(t *testing.T) {
	report := func(app, state string, minute int) string {
		return `{"app":"` + app + `","state":"` + state + `","updated_at":"` + at(minute).Format(time.RFC3339) + `"}`
	}
	windows := `"windows":[{"label":"shell","focused_block_id":"block:other"},{"label":"delegate 2","focused_block_id":"block:agent"},{"label":"delegate","focused_block_id":"block:other"}]`
	agent := func(running, records string) string {
		return `{"sessions":{"fix":{` + windows + `,"blocks":[{"block_id":"block:other","running":true,"pid":1},{"session_id":"session:s1","block_id":"block:agent","pid":42,"running":` + running + `,"records":[` + records + `]}]}}}`
	}
	records := report("claude-code", "idle", 2) + "," + report("claude-code", "working", 1) + "," + report("delegate", "done", 3)
	want := RexAgent{Session: "session:s1", Block: "block:agent", PID: 42, State: "idle", Since: at(2)}
	ended := want
	ended.PID = 0
	for _, tt := range []struct {
		name, reply string
		want        RexAgent
		ok          bool
	}{
		{"the newest report that isn't its signal", agent("true", records), want, true},
		{"an ended program", agent("false", records), ended, true},
		{"no report yet", agent("true", ""), RexAgent{Session: "session:s1", Block: "block:agent", PID: 42}, true},
		{"no session", `{"sessions":{}}`, RexAgent{}, false},
		{"no worker window", `{"sessions":{"fix":{"windows":[{"label":"shell"}],"blocks":[]}}}`, RexAgent{}, false},
		{"a focused block that isn't a terminal", `{"sessions":{"fix":{` + windows + `,"blocks":[]}}}`, RexAgent{}, false},
	} {
		fakeRex(t, tt.reply)
		got, ok, err := RexWorkerAgent("devbox", "fix", "delegate")
		if err != nil || ok != tt.ok || !got.Since.Equal(tt.want.Since) {
			t.Errorf("%s: %+v, %v, %v", tt.name, got, ok, err)
			continue
		}
		got.Since = tt.want.Since
		if got != tt.want {
			t.Errorf("%s: %+v", tt.name, got)
		}
	}
}
