package host

import (
	"os"
	"slices"
	"strings"
	"time"
)

// rexWorkerWindow is the window a worker's agent runs in. Its label may gain a suffix.
const rexWorkerWindow = "delegate"

// RexAgent is the terminal of a worker's agent. PID is 0 once its program has ended,
// and State is empty until the agent has reported one.
type RexAgent struct {
	Session, Block string
	PID            int
	State          string
	Since          time.Time
}

// rexOn runs a rex command against another server. The caller's own REX_SESSION and
// REX_BLOCK name things on its server, so they must not become defaults there.
func rexOn(server, stdin string, args ...string) ([]byte, error) {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "REX_SESSION=") || strings.HasPrefix(v, "REX_BLOCK=")
	})
	return command(env, stdin, "rex "+args[0]+" on "+server, rexBin(), append([]string{"-S", server}, args...)...)
}

// RexHas reports whether a session has the label. Rex lets another take a label in use.
func RexHas(server, label string) (bool, error) {
	sessions, err := rexSessions(server, label)
	_, ok := sessions[label]
	return ok, err
}

// RexNew starts a session whose one terminal runs command, and keeps it open after the
// command exits, so its screen and its exit can still be read.
func RexNew(server, session, cwd string, command []string) error {
	_, err := rexOn(server, "", append([]string{"new", session, "--keep-open", "--window", rexWorkerWindow, "--cwd", cwd, "--"}, command...)...)
	return err
}

// RexSend submits text to a terminal as one piece of input.
func RexSend(server, session, block, text string) error {
	_, err := rexOn(server, text, "send", "-s", session, "-b", block, "--submit")
	return err
}

// RexCapture is the screen and scrollback of a session's focused terminal.
func RexCapture(server, session string) (string, error) {
	out, err := rexOn(server, "", "capture", "-s", session, "--trim", "--unwrap")
	return string(out), err
}

// RexWorkerAgent finds the agent of the worker in the session labelled name: the focused
// block of its first worker window. Its state is the newest report that isn't of the app
// named ignore, which the worker signals its outcome as.
func RexWorkerAgent(server, name, ignore string) (RexAgent, bool, error) {
	sessions, err := rexSessions(server, name)
	if err != nil {
		return RexAgent{}, false, err
	}
	s := sessions[name]
	w := slices.IndexFunc(s.Windows, func(w rexWindowView) bool { return strings.HasPrefix(w.Label, rexWorkerWindow) })
	if w < 0 {
		return RexAgent{}, false, nil
	}
	b := slices.IndexFunc(s.Blocks, func(b rexTerminal) bool { return b.Block == s.Windows[w].Focused })
	if b < 0 {
		return RexAgent{}, false, nil
	}
	t := s.Blocks[b]
	agent := RexAgent{Session: t.Session, Block: t.Block}
	if t.Running {
		agent.PID = t.PID
	}
	for _, r := range t.Records {
		if r.App != ignore && r.Since.After(agent.Since) {
			agent.State, agent.Since = r.State, r.Since
		}
	}
	return agent, true, nil
}
