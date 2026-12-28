package host

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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

func TestRexIDs(t *testing.T) {
	_, log := fakeRex(t, `{"sessions":[{"session_id":"session:s1","label":"fix"},{"session_id":"session:s2","label":"fix-more"},{"session_id":"session:s3","label":"fix"}]}`)
	got, err := RexIDs("devbox", "fix")
	if err != nil || !slices.Equal(got, []string{"session:s1", "session:s3"}) {
		t.Errorf("ids = %q, %v", got, err)
	}
	if got, err := RexIDs("devbox", "other"); err != nil || len(got) != 0 {
		t.Errorf("ids of a label nobody has = %q, %v", got, err)
	}
	if err := RexKill("devbox", got); err != nil {
		t.Fatal(err)
	}
	wantLog(t, log(),
		"rex -S devbox ls --json",
		"rex -S devbox ls --json",
		"rex -S devbox kill session:s1 session:s3",
	)
}

func TestRexWorkerIDs(t *testing.T) {
	window := func(id, label string) string { return `{"session_id":"` + id + `","label":"` + label + `"}` }
	fakeRex(t, `{"sessions":{"fix":{"windows":[`+strings.Join([]string{
		window("session:own", "shell"), window("session:s1", "delegate"), window("session:s1", "delegate 2"),
		window("session:s2", "logs"), window("session:s2", "delegate"),
	}, ",")+`]}}}`)
	got, err := RexWorkerIDs("devbox", "fix")
	if err != nil || !slices.Equal(got, []string{"session:s1", "session:s2"}) {
		t.Errorf("ids = %q, %v", got, err)
	}
	if got, err := RexWorkerIDs("devbox", "other"); err != nil || len(got) != 0 {
		t.Errorf("ids of a label nobody has = %q, %v", got, err)
	}
}

func TestRexWorkerAgent(t *testing.T) {
	report := func(app, state string, minute int) string {
		return `{"app":"` + app + `","state":"` + state + `","updated_at":"` + at(minute).Format(time.RFC3339) + `"}`
	}
	windows := `"windows":[{"label":"shell","focused_block_id":"block:other"},{"label":"delegate 2","focused_block_id":"block:agent"},{"label":"delegate","focused_block_id":"block:other"}]`
	agent := func(running, records string) string {
		return `{"sessions":{"fix":{` + windows + `,"blocks":[{"block_id":"block:other","running":true,"pid":1},{"session_id":"session:s1","block_id":"block:agent","pid":42,"running":` + running + `,"processes":[{"pid":42,"name":"claude"}],"records":[` + records + `]}]}}}`
	}
	blockedBy := func(app string, pid int) string {
		return strings.TrimSuffix(report(app, "blocked", 1), "}") + `,"owner":{"pid":` + strconv.Itoa(pid) + `,"name":"claude"}}`
	}
	working := report("claude-code", "working", 2)
	busy := RexAgent{Session: "session:s1", Block: "block:agent", PID: 42, State: "working", Since: at(2)}
	held := busy
	held.Held = true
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
		{"blocked before a newer report", agent("true", blockedBy("claude-code", 42)+","+working), held, true},
		{"blocked with no owner known", agent("true", report("claude-code", "blocked", 1)+","+working), held, true},
		{"blocked by a program that has ended", agent("true", blockedBy("claude-code", 7)+","+working), busy, true},
		{"blocked only in its signal and cairn's own", agent("true", blockedBy("delegate", 42)+","+blockedBy("cairn", 42)+","+working), busy, true},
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

func TestRexOpen(t *testing.T) {
	app := func(id, label, transport string) string {
		return `{"client_id":"` + id + `","connection_state":"connected","info":{"kind":"app","label":"` + label + `"},"principal":{"transport":"` + transport + `"}}`
	}
	dropped := strings.Replace(app("client:old", "me/mac", "tailscale"), `"connected"`, `"disconnected"`, 1)
	cli := `{"client_id":"client:cli","connection_state":"connected","info":{"kind":"cli","label":"me/mac"},"principal":{"transport":"unix"}}`
	phone := app("client:phone", "me/phone", "tailscale")
	for _, tt := range []struct{ name, here, there, err string }{
		{"the app of this machine", cli + "," + phone + "," + app("client:mac", "me/mac", "unix"), cli + "," + phone + "," + dropped + "," + app("client:mac-there", "me/mac", "tailscale"), ""},
		{"two apps with its label", app("client:mac", "me/mac", "unix"), app("client:a", "me/mac", "tailscale") + "," + app("client:b", "me/mac", "tailscale"), "can't tell this machine's Rex app from others connected to devbox"},
		{"no label", app("client:mac", "", "unix"), app("client:a", "", "tailscale"), "can't tell this machine's Rex app from others connected to devbox"},
		{"no app here", cli + "," + phone, app("client:mac-there", "me/mac", "tailscale"), "the Rex app isn't running on this machine"},
		{"the app isn't connected there", app("client:mac", "me/mac", "unix"), cli + "," + phone, "the Rex app isn't connected to devbox; add it to the app's Remote Hosts"},
	} {
		_, log := fakeCLIs(t, map[string]string{"rex": `case "$*" in
"client ls --json") echo '{"clients":[` + tt.here + `]}' ;;
"-S devbox client ls --json") echo '{"clients":[` + tt.there + `]}' ;;
esac`})
		err := RexOpen("devbox", "session:s1")
		if tt.err != "" {
			if err == nil || err.Error() != tt.err {
				t.Errorf("%s: %v", tt.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		wantLog(t, log(), "rex client ls --json", "rex -S devbox client ls --json",
			"rex -S devbox do -C client:mac-there session.select session_id=session:s1")
	}
}
