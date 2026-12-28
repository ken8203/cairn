package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ken8203/cairn/internal/dispatch"
	"github.com/ken8203/cairn/internal/host"
	"github.com/ken8203/cairn/internal/machine"
	"github.com/ken8203/cairn/internal/ui"
)

const workerUsage = `usage:
  cairn worker start <task> --brief <dir> --model <m> --effort <e> [--machine auto|<name>]
                     [--kind <agent>] [--repo <dir> [--clone <path>] [--branch <b> [--base <rev>]]]
  cairn worker read <task> [--machine <name>]
  cairn worker open <task> [--machine <name>]
  cairn worker followup <task> <review-N.md> [--machine <name>]
  cairn worker reply <task> <text> [--machine <name>]
  cairn worker collect <task> <local-dir> [--machine <name>]
  cairn worker clean <task> [--machine <name>]
  cairn worker signal done|partial|blocked <message>`

func configFile(home string) string { return filepath.Join(home, "config.toml") }

func rexServers(home string) machine.Servers {
	return machine.Servers{Config: configFile(home), Cache: filepath.Join(home, "cache", "rex.json")}
}

func dispatcher(app ui.App) (dispatch.Dispatcher, error) {
	config, err := machine.ReadConfig(configFile(app.Sessions.Dir))
	if err != nil {
		return dispatch.Dispatcher{}, err
	}
	return dispatch.Dispatcher{
		Config:  config,
		Servers: rexServers(app.Sessions.Dir),
		Trails:  app.Sessions.Trails,
		Rex: dispatch.Rex{
			Agents:   host.RexAgents,
			Sessions: host.RexIDs,
			Workers:  host.RexWorkerIDs,
			Kill:     host.RexKill,
			New:      host.RexNew,
			Send:     host.RexSend,
			Capture:  host.RexCapture,
			Open:     host.RexOpen,
			States: func(server string) (map[string]machine.Session, error) {
				got, err := host.RexStates(server)
				sessions := map[string]machine.Session{}
				for label, s := range got {
					sessions[label] = machine.Session(s)
				}
				return sessions, err
			},
			Agent: func(server, session string) (dispatch.Agent, bool, error) {
				a, found, err := host.RexWorkerAgent(server, session, machine.SignalApp)
				return dispatch.Agent(a), found, err
			},
		},
	}, nil
}

// workerCmd runs `cairn worker`. session enters the session or pane cairn runs in and
// gives its key; outside both it fails with no key.
func workerCmd(app ui.App, args []string, session func() (string, error)) error {
	usage := errors.New(workerUsage)
	if len(args) == 0 {
		return usage
	}
	verb, args := args[0], args[1:]
	if verb == "signal" {
		if len(args) != 2 {
			return machine.ErrSignalUsage
		}
		return machine.Signal(args[0], args[1])
	}
	positional := map[string]int{"start": 1, "read": 1, "open": 1, "followup": 2, "reply": 2, "collect": 2, "clean": 1}[verb]
	if positional == 0 || len(args) < positional {
		return usage
	}

	var job dispatch.Job
	flags := flag.NewFlagSet(verb, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&job.Machine, "machine", "", "")
	if verb == "start" {
		for name, into := range map[string]*string{
			"brief": &job.Brief, "kind": &job.Kind, "model": &job.Model, "effort": &job.Effort,
			"repo": &job.Repo, "clone": &job.Clone, "branch": &job.Branch, "base": &job.Base,
		} {
			flags.StringVar(into, name, "", "")
		}
	}
	// Parsed after the positional arguments, so a reply may start with a dash.
	if err := flags.Parse(args[positional:]); err != nil {
		return fmt.Errorf("%w\n%s", err, workerUsage)
	}
	if flags.NArg() > 0 {
		return usage
	}

	d, err := dispatcher(app)
	if err != nil {
		return err
	}
	key, err := session()
	if err != nil && (key != "" || verb == "start") {
		return err
	}
	var current string
	if key != "" {
		current = app.Sessions.Trail(key)
	}
	task := args[0]

	if verb == "start" {
		job.Task = task
		// A Codex launched from Claude Code inherits $CLAUDECODE.
		if job.Kind == "" && os.Getenv("CLAUDECODE") != "" && os.Getenv("CODEX_THREAD_ID") == "" {
			job.Kind = "claude"
		}
		started, err := d.Start(job, current, func(name string) error { return app.Sessions.Bind(key, name) })
		if err != nil {
			return err
		}
		return printJSON(started)
	}

	on := job.Machine
	if on == "" {
		steps, _ := app.Sessions.Trails.Load(current)
		var found bool
		if on, found = dispatch.Host(steps, task); !found {
			return fmt.Errorf("no worker %s on this session's trail; pass --machine", task)
		}
	}
	var status string
	switch verb {
	case "collect":
		return d.Collect(on, task, args[1], current, os.Stdout)
	case "clean":
		return d.Clean(on, task, current, os.Stdout)
	case "open":
		return d.Open(on, task)
	case "read":
		screen, err := d.Read(on, task)
		if err != nil {
			return err
		}
		fmt.Print(screen)
		return nil
	case "followup":
		status, err = d.Followup(on, task, args[1], current)
	case "reply":
		status, err = d.Reply(on, task, args[1], current)
	}
	if err != nil {
		return err
	}
	return printJSON(map[string]string{"status": status})
}
