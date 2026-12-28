package host

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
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
	Held           bool
}

// rexOn runs a rex command against another server. The caller's own REX_SESSION and
// REX_BLOCK name things on its server, so they must not become defaults there.
func rexOn(server, stdin string, args ...string) ([]byte, error) {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "REX_SESSION=") || strings.HasPrefix(v, "REX_BLOCK=")
	})
	return command(env, stdin, "rex "+args[0]+" on "+server, rexBin(), append([]string{"-S", server}, args...)...)
}

// RexIDs are the ids of the sessions with the label. Rex lets several share one.
func RexIDs(server, label string) ([]string, error) {
	out, err := rexOn(server, "", "ls", "--json")
	if err != nil {
		return nil, err
	}
	var res struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("rex ls on %s: %w", server, err)
	}
	var ids []string
	for _, s := range res.Sessions {
		if s.Label == label {
			ids = append(ids, s.ID)
		}
	}
	return ids, nil
}

func (w rexWindowView) worker() bool { return strings.HasPrefix(w.Label, rexWorkerWindow) }

// RexWorkerIDs are those sessions with the label that have a worker window. Any other
// session of that label is someone's own.
func RexWorkerIDs(server, label string) ([]string, error) {
	sessions, err := rexSessions(server, label)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, w := range sessions[label].Windows {
		if w.worker() && !slices.Contains(ids, w.Session) {
			ids = append(ids, w.Session)
		}
	}
	return ids, nil
}

// RexKill ends sessions and every program in them. By id, since `rex kill` calls a label
// that is on several sessions ambiguous.
func RexKill(server string, ids []string) error {
	_, err := rexOn(server, "", append([]string{"kill"}, ids...)...)
	return err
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

type rexClient struct {
	ID    string `json:"client_id"`
	State string `json:"connection_state"`
	Info  struct {
		Kind  string `json:"kind"`
		Label string `json:"label"`
	} `json:"info"`
	Principal struct {
		Transport string `json:"transport"`
	} `json:"principal"`
}

func rexApps(out []byte) ([]rexClient, error) {
	var res struct {
		Clients []rexClient `json:"clients"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("rex client ls: %w", err)
	}
	return slices.DeleteFunc(res.Clients, func(c rexClient) bool {
		return c.Info.Kind != "app" || c.State != "connected"
	}), nil
}

// RexOpen has this machine's Rex app show another server's session. The app is a client
// of each server under another id, and other machines and phones may be clients there
// too; its label, <user>/<machine>, is the same on all of them, but Rex lets two share one.
func RexOpen(server, session string) error {
	out, err := cli("", rexBin(), "client", "ls", "--json")
	if err != nil {
		return err
	}
	here, err := rexApps([]byte(out))
	if err != nil {
		return err
	}
	i := slices.IndexFunc(here, func(c rexClient) bool { return c.Principal.Transport == "unix" })
	if i < 0 {
		return errors.New("the Rex app isn't running on this machine")
	}
	there, err := rexOn(server, "", "client", "ls", "--json")
	if err != nil {
		return err
	}
	apps, err := rexApps(there)
	if err != nil {
		return err
	}
	label := here[i].Info.Label
	apps = slices.DeleteFunc(apps, func(c rexClient) bool { return c.Info.Label != label })
	switch {
	case label == "" || len(apps) > 1:
		return fmt.Errorf("can't tell this machine's Rex app from others connected to %s", server)
	case len(apps) == 0:
		return fmt.Errorf("the Rex app isn't connected to %s; add it to the app's Remote Hosts", server)
	}
	_, err = rexOn(server, "", "do", "-C", apps[0].ID, "session.select", "session_id="+session)
	return err
}

// RexWorkerAgent finds the agent of the worker in the session labelled name: the focused
// block of its first worker window. Its state is the newest report that isn't of the app
// named ignore, which the worker signals its outcome as. It is held while any of those
// reports whose program is still there is blocked: Claude Code keeps several on one terminal.
func RexWorkerAgent(server, name, ignore string) (RexAgent, bool, error) {
	sessions, err := rexSessions(server, name)
	if err != nil {
		return RexAgent{}, false, err
	}
	s := sessions[name]
	w := slices.IndexFunc(s.Windows, rexWindowView.worker)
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
		if r.App == ignore {
			continue
		}
		if r.Since.After(agent.Since) {
			agent.State, agent.Since = r.State, r.Since
		}
		if r.State == "blocked" && (r.Owner == nil || slices.Contains(t.Processes, *r.Owner)) {
			agent.Held = true
		}
	}
	return agent, true, nil
}
