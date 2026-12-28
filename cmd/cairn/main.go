package main

import (
	"cmp"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/ken8203/cairn/internal/github"
	"github.com/ken8203/cairn/internal/hook"
	"github.com/ken8203/cairn/internal/host"
	"github.com/ken8203/cairn/internal/machine"
	"github.com/ken8203/cairn/internal/session"
	"github.com/ken8203/cairn/internal/setup"
	"github.com/ken8203/cairn/internal/skills"
	"github.com/ken8203/cairn/internal/trail"
	"github.com/ken8203/cairn/internal/ui"
	"github.com/ken8203/cairn/internal/worker"
)

const help = `Run agent work that spans PRs, repos and machines. A trail is an ordered checklist
of PRs and free-text steps (releases, flags, rollouts) that belongs to an agent session,
and to any other session that joins it. cairn's agent hook records the PRs each session
touches, and a worker started on another machine is a step on the trail that started it.

  cairn [show] [--json] [--dir <path>]   this session's trail, else this folder's, and the PRs it touched
  cairn show --pane <key> [--json] [--dir <path>]   read another pane without changing sessions
  cairn ls [--all]           every unfinished trail with its progress and next step;
                             --all adds the finished ones
  cairn rm <name>... [--force]           remove trails, their notes included; --force
                             removes one that isn't finished too
  cairn rm --finished [--apply]          list the finished trails that can go; --apply
                             removes them
  cairn use <name>           attach this session to a trail, creating it if needed;
                             a name starts with a letter or digit
  cairn add <step>...        append steps: owner/repo#n, a PR URL, free text, or
                             "worker <host>/<name>" to follow a Rex session's status
  cairn link <step> <pr>     turn a free-text step into that PR once it's open
  cairn done <step>          tick a free-text or worker step
  cairn untick <step>        untick it again
                             <step>: a row number, a worker's <host>/<name>, or a text
                             step's whole text. done and untick also take a part only
                             one text step has; link needs a name that is on one row
  cairn wait [--for <seconds>]   block until a worker on this session's trail has news,
                             and print it as one JSON line; exit 1 once no worker is
                             underway, 124 after <seconds>
  cairn note <text>          append a note
  cairn ask "<question>"     show the user a question only they can answer: first on the
                             trail, and on this terminal's tab
  cairn ask --done "<question>"   close it once answered, by its text or a part only it
                             has; it moves to the notes
  cairn machines [--json]    the machines in $CAIRN_HOME/config.toml: state, Rex, load,
                             how many agents are busy and which cairn each runs
  cairn machines setup <machine> --from <machine> [<repo>...]
                             copy the other's logins and main clones (or the repos
                             named) to a new machine, then check it can take a worker
  cairn worker start <task> --brief <dir> --model <m> --effort <e> [--machine auto|<name>]
                     [--kind <agent>] [--repo <dir> [--clone <path>] [--branch <b> [--base <rev>]]]
                             start an agent on a machine and add it to this session's trail
  cairn worker read <task>   the end of a worker's screen
  cairn worker open <task>   show a worker's session in your Rex app
  cairn worker followup <task> <review-N.md>   have it address a review
  cairn worker reply <task> <text>             give it a new turn, such as an answer
  cairn worker collect <task> <local-dir>      copy its report home and fetch its branch
  cairn worker clean <task>  end it and remove its worktree; its mailbox is kept
                             all but start and signal take --machine <name> when the task
                             is not on this session's trail. reply, followup, collect and
                             clean refuse a task another trail started
  cairn worker signal done|partial|blocked <message>   run by a worker, to report
  cairn prune [--apply] [--machine <name>]   what finished tasks left on the machines;
                             --apply removes the lines marked prune
  cairn edit [name]          open a trail in $EDITOR
  cairn watch [pane] [--dir <path>]   keep a pane's view on screen (the panel)
  cairn panel [--close] [pane]   show or hide a pane's panel in the terminal it runs in
                            Rex: a sidebar, floating or docked as you last left it
                            Herdr.app: fixes selected terminal until closed; Cairn button toggles saved mode; first open creates Dock + toolbar (Esc/q close, r refresh when focused)
  cairn panel --lua [block]  print Rex's toggle as Lua, for an init.lua action
  cairn statusline           Claude Code statusline segment
  cairn setup [--dry-run]    install agent plugins and the Herdr.app panel, then run doctor
  cairn doctor [--json]      check the install without changing it; exit 1 on a failure
  cairn skills list          the guides for agents built into cairn
  cairn skills get <topic> [--full]   print a guide: cairn (using it), dispatch, setup
  cairn version              the installed version
  cairn hook                 handle a Claude Code or Codex hook payload on stdin
  cairn record [--own] [-C dir] [-R repo] [pr]   remember a PR for this session
`

// version is set at release build time.
var version string

func versionString() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return "(devel)"
}

func main() {
	home, _ := os.UserHomeDir()
	app := newApp(cmp.Or(os.Getenv("CAIRN_HOME"), filepath.Join(home, ".cairn")))
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		runHook(app, os.Stdin, os.Stdout)
		return
	}
	if err := run(app, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "cairn: %v\n", err)
		if errors.Is(err, worker.ErrTimeout) {
			os.Exit(exitTimeout)
		}
		os.Exit(1)
	}
}

const (
	ttl       = 60 * time.Second
	workerTTL = 15 * time.Second

	exitTimeout = 124
)

func where(app ui.App) setup.Env {
	return setup.Env{Host: host.Name, Pane: session.Pane, Agent: session.Agent, Trail: app.Sessions.Trail, Hooked: app.Sessions.Hooked}
}

func newApp(home string) ui.App {
	trails := trail.Store{Dir: filepath.Join(home, "trails")}
	servers := rexServers(home)
	// A worker step names a machine, whose Rex server config.toml may call something else.
	workers := func(name string, sessions []string) (map[string]worker.Status, error) {
		return rexWorkers(servers.Of(name), sessions)
	}
	app := ui.App{
		Sessions:  session.Store{Dir: home, Trails: trails, Tab: host.Tab, Label: host.Label, Holds: host.Holds},
		Cache:     github.Cache{Dir: filepath.Join(home, "cache"), TTL: ttl, Query: github.Query},
		Workers:   worker.Cache{Dir: filepath.Join(home, "cache"), TTL: workerTTL, Query: workers},
		Title:     host.Title,
		Dir:       host.Dir,
		Spawn:     spawn,
		NamePanel: host.NamePanel,
		ClearMarks: func(name string) error {
			return asks(home).Clear(name, func() []trail.Question { return trails.Read(name).Questions })
		},
		WorkersRecord: machine.WorkersRecord,
	}
	app.OpenWorker = func(w trail.Worker) error {
		d, err := dispatcher(app)
		if err != nil {
			return err
		}
		return d.Open(w.Host, w.Name)
	}
	return app
}

func run(app ui.App, args []string) error {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	trails, sessions := app.Sessions.Trails, app.Sessions
	agent := session.Agent()
	pane := sync.OnceValue(session.Pane)
	key := func() string { return cmp.Or(agent, pane()) }
	enter := func(agent string) error {
		if cmp.Or(agent, pane()) == "" {
			return errors.New("not in an agent session or a pane")
		}
		return sessions.NotePane(agent, pane())
	}
	dir := func() string {
		if i := slices.Index(args, "--dir"); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		wd, _ := os.Getwd()
		return wd
	}
	trailOr := func() (string, error) {
		if err := enter(agent); err != nil {
			return "", err
		}
		if name := sessions.Trail(key()); name != "" {
			return name, nil
		}
		if name, at := sessions.ResolveDir(dir(), app.Head); name != "" {
			return "", fmt.Errorf("this session has no trail; this folder's branch %s is on trail %s, run `cairn use %s` to join it", at.Branch, name, name)
		}
		return "", errors.New("this session has no trail; run `cairn use <name>` first")
	}

	switch arg(0) {
	case "", "show", "--json", "--dir", "--pane":
		target, targetDir, explicit, parseErr := showTarget(args)
		if parseErr != nil {
			return parseErr
		}
		var found session.Found
		if explicit {
			found = app.Find("", target, targetDir)
		} else {
			err := enter(agent)
			found = app.Find(agent, pane(), dir())
			if err != nil && found.Trail == "" {
				return err
			}
		}
		if slices.Contains(args, "--json") {
			return printJSON(app.Data(found))
		}
		width := 0
		if term.IsTerminal(os.Stdout.Fd()) {
			width = termWidth()
		}
		for _, l := range app.Show(found, width) {
			fmt.Println(l)
		}
	case "ls":
		fmt.Print(app.List(slices.Contains(args[1:], "--all")))
	case "rm":
		return rmCmd(app, args[1:], sessions.Trail(key()))
	case "use":
		if err := enter(agent); err != nil {
			return err
		}
		if arg(1) == "" {
			return errors.New("usage: cairn use <name>")
		}
		return sessions.Bind(key(), arg(1))
	case "add":
		name, err := trailOr()
		if err != nil {
			return err
		}
		if len(args) < 2 {
			return errors.New("usage: cairn add <owner/repo#n | PR URL | text>...")
		}
		return add(app, name, args[1:])
	case "link":
		name, err := trailOr()
		if err != nil {
			return err
		}
		ref := trail.ParseRef(arg(2))
		if len(args) != 3 || strings.TrimSpace(arg(1)) == "" || ref == "" {
			return errors.New("usage: cairn link <step number | name> <owner/repo#n | PR URL>")
		}
		if len(app.Cache.Unknown(trail.URL(ref))) > 0 {
			return fmt.Errorf("%s: no such PR", ref)
		}
		row, err := trails.Link(name, arg(1), ref)
		if err != nil {
			return err
		}
		fmt.Printf("linked step %d: %s -> %s\n", row.N, row.Text, ref)
	case "done", "untick":
		name, err := trailOr()
		if err != nil {
			return err
		}
		if len(args) != 2 || strings.TrimSpace(arg(1)) == "" {
			return fmt.Errorf("usage: cairn %s <step number | name>", arg(0))
		}
		ticked, state := true, "ticked"
		if arg(0) == "untick" {
			ticked, state = false, "unticked"
		}
		row, changed, err := trails.SetTicked(name, arg(1), ticked)
		if err != nil {
			return err
		}
		if changed {
			fmt.Printf("%s step %d: %s\n", state, row.N, row.Text)
		} else {
			fmt.Printf("step %d was already %s: %s\n", row.N, state, row.Text)
		}
	case "wait":
		name, err := trailOr()
		if err != nil {
			return err
		}
		limit, err := waitLimit(args[1:])
		if err != nil {
			return err
		}
		return app.Workers.Wait(trails, name, limit, func(o worker.Outcome) error { return printJSON(o) })
	case "note":
		name, err := trailOr()
		if err != nil {
			return err
		}
		if len(args) < 2 {
			return errors.New("usage: cairn note <text>")
		}
		return trails.Note(name, strings.Join(args[1:], " "))
	case "ask":
		name, err := trailOr()
		if err != nil {
			return err
		}
		return ask(app, name, args[1:])
	case "machines":
		return machinesCmd(configFile(sessions.Dir), args[1:])
	case "worker":
		return workerCmd(app, args[1:], func() (string, error) { return key(), enter(agent) })
	case "prune":
		return pruneCmd(app, args[1:])
	case "__machine":
		return machine.Serve(versionString(), args[1:], os.Stdin, os.Stdout)
	case "edit":
		name := arg(1)
		if name == "" && key() != "" {
			if err := enter(agent); err != nil {
				return err
			}
			name = sessions.Trail(key())
		}
		if name == "" {
			return errors.New("usage: cairn edit <name>")
		}
		if _, err := trails.Create(name); err != nil {
			return err
		}
		cmd := ui.Editor(trails.File(name))
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return errors.Join(cmd.Run(), app.ClearMarks(name))
	case "watch":
		var target string
		for i := 1; i < len(args); i++ {
			if args[i] == "--dir" {
				i++
			} else {
				target = host.Key(args[i])
				if target == "" {
					return fmt.Errorf("invalid or unavailable pane %q", args[i])
				}
			}
		}
		target = cmp.Or(target, pane())
		if target == "" {
			return errors.New("usage: cairn watch [pane] [--dir <path>]")
		}
		return app.Watch(target, dir())
	case "panel":
		self, err := os.Executable()
		if err != nil {
			return err
		}
		var target string
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "--") {
				target = host.Key(a)
				if target == "" {
					return fmt.Errorf("invalid or unavailable pane %q", a)
				}
			}
		}
		wd, _ := os.Getwd()
		closeOnly := slices.Contains(args[1:], "--close")
		if slices.Contains(args[1:], "--lua") {
			// An init.lua action runs this in Rex's own folder, which names no trail.
			pane := cmp.Or(target, host.Pane())
			lua, err := host.RexPanelLua(self, sessions.Dir, pane, "", app.PanelTrail(pane, ""), closeOnly)
			if err != nil {
				return err
			}
			fmt.Print(lua)
			return nil
		}
		if strings.HasPrefix(target, "hc-") || (target == "" && host.Name() == "Herdr.app") {
			if handled, err := host.HerdrPanel(setup.HerdrAppHome(), closeOnly); handled || err != nil {
				return err
			}
		}
		err = host.Panel(self, sessions.Dir, target, wd, app.PanelTrail(cmp.Or(target, host.Pane()), wd), closeOnly)
		if errors.Is(err, host.ErrNoPanel) {
			fmt.Println("cairn panel:", err)
			return nil
		}
		return err
	case "statusline":
		if key() == "" {
			return nil
		}
		if err := enter(agent); err != nil {
			return err
		}
		fmt.Print(app.Statusline(app.Find(agent, pane(), dir())))
	case "record":
		if err := enter(agent); err != nil {
			return err
		}
		return record(app, key(), recordArgs(args[1:]))
	case "__record":
		if len(args) < 2 || !trail.ValidName(args[1]) {
			return fmt.Errorf("invalid session id %q", arg(1))
		}
		return record(app, args[1], recordArgs(args[2:]))
	case "__refresh":
		if len(args) < 2 {
			return nil
		}
		defer app.Cache.Unlock(args[1])
		app.Refresh(args[2:])
	case "doctor":
		return report(setup.Doctor(where(app)), slices.Contains(args[1:], "--json"))
	case "setup":
		return report(setup.Run(os.Stdout, slices.Contains(args[1:], "--dry-run"), where(app)), false)
	case "skills":
		return skillsCmd(args[1:])
	case "version", "--version":
		fmt.Println(versionString())
	case "-h", "--help":
		fmt.Print(help)
	default:
		return fmt.Errorf("unknown command '%s'; see `cairn --help`", arg(0))
	}
	return nil
}

func printJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Println(string(b))
	return err
}

func showTarget(args []string) (target, dir string, explicit bool, err error) {
	for _, a := range args {
		if a == "--pane" || strings.HasPrefix(a, "--pane=") {
			explicit = true
		}
	}
	if !explicit {
		return
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "show", "--json":
		case "--pane", "--dir":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
				err = fmt.Errorf("%s requires a value", a)
				return
			}
			i++
			if a == "--pane" {
				if target != "" {
					err = errors.New("--pane may only be given once")
					return
				}
				target = host.Key(args[i])
				if target == "" {
					err = fmt.Errorf("invalid or unavailable pane %q", args[i])
					return
				}
			} else {
				dir = args[i]
			}
		default:
			err = fmt.Errorf("unexpected show argument %q", a)
			return
		}
	}
	return
}

const noMachines = `no machines configured; add one to %s:

[[machines]]
name = "devbox"  # its ssh destination and Rex host, unless ssh or rex say otherwise

Pools and every key: https://github.com/ken8203/cairn/blob/main/docs/reference.md#machines
`

func machinesCmd(config string, args []string) error {
	if len(args) > 0 && args[0] == "setup" {
		return setupMachineCmd(config, args[1:])
	}
	asJSON := slices.Equal(args, []string{"--json"})
	if len(args) > 0 && !asJSON {
		return errors.New("usage: cairn machines [--json]")
	}
	c, err := machine.ReadConfig(config)
	if err != nil {
		return err
	}
	if !asJSON && len(c.Machines)+len(c.Pools) == 0 {
		fmt.Printf(noMachines, config)
		return nil
	}
	ms := c.List()
	machine.Probe(ms, true, host.RexAgents)
	if asJSON {
		machine.Compare(ms, versionString())
		return printJSON(ms)
	}
	return machine.Write(os.Stdout, ms, versionString())
}

func pruneCmd(app ui.App, args []string) error {
	flags := flag.NewFlagSet("prune", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	apply := flags.Bool("apply", false, "")
	name := flags.String("machine", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		return errors.New("usage: cairn prune [--apply] [--machine <name>]")
	}
	d, err := dispatcher(app)
	if err != nil {
		return err
	}
	if len(d.Config.Machines)+len(d.Config.Pools) == 0 {
		fmt.Printf(noMachines, configFile(app.Sessions.Dir))
		return nil
	}
	return d.Prune(*name, *apply, os.Stdout)
}

const (
	rmUsage       = "usage: cairn rm <name>... [--force] | cairn rm --finished [--apply]"
	finishedGrace = 24 * time.Hour
)

func rmCmd(app ui.App, args []string, sessionTrail string) error {
	var names []string
	var finished, apply, force bool
	for _, a := range args {
		switch {
		case a == "--finished":
			finished = true
		case a == "--apply":
			apply = true
		case a == "--force":
			force = true
		case strings.HasPrefix(a, "-"):
			return errors.New(rmUsage)
		default:
			names = append(names, a)
		}
	}
	if finished && (force || len(names) > 0) || !finished && (apply || len(names) == 0) {
		return errors.New(rmUsage)
	}
	if finished {
		return removeFinished(app, sessionTrail, apply)
	}
	return removeNamed(app, names, force)
}

func refreshPRs(app ui.App, names []string) {
	var urls []string
	for _, name := range names {
		urls = append(urls, app.Sessions.Trails.URLs(name)...)
	}
	app.Cache.Refresh(false, urls)
	// A closed PR may be open again since it was cached, and removal can't be undone.
	app.Cache.Refresh(true, slices.DeleteFunc(urls, func(u string) bool { return app.Cache.Info(u).State != "CLOSED" }))
}

func remove(app ui.App, name string, check func(trail.Content) error) error {
	return app.Sessions.Remove(name, check, func(name string) error {
		return asks(app.Sessions.Dir).Clear(name, func() []trail.Question { return nil })
	})
}

func removeNamed(app ui.App, names []string, force bool) error {
	if !force {
		refreshPRs(app, names)
	}
	var errs []error
	for _, name := range names {
		err := remove(app, name, func(c trail.Content) error {
			if left := app.Left(c); !force && left != "" {
				return fmt.Errorf("%s: not finished, left: %s (--force removes it anyway)", name, left)
			}
			return nil
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		fmt.Println("removed", name)
	}
	return errors.Join(errs...)
}

func removeFinished(app ui.App, sessionTrail string, apply bool) error {
	trails := app.Sessions.Trails
	names := slices.DeleteFunc(trails.Names(), func(n string) bool { return !trail.ValidName(n) })
	refreshPRs(app, names)
	reasonToKeep := func(name string) string {
		if name == sessionTrail {
			return "this session's trail"
		}
		if fi, err := os.Stat(trails.File(name)); err == nil && time.Since(fi.ModTime()) < finishedGrace {
			return "changed in the last day"
		}
		return ""
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	var errs []error
	removed := 0
	for _, name := range names {
		c := trails.Read(name)
		if app.Left(c) != "" {
			continue
		}
		steps := len(c.Steps)
		reason := reasonToKeep(name)
		if reason == "" && apply {
			stays := errors.New("stays")
			err := remove(app, name, func(c trail.Content) error {
				steps = len(c.Steps)
				if left := app.Left(c); left != "" {
					reason = "no longer finished, left: " + left
				} else {
					reason = reasonToKeep(name)
				}
				if reason != "" {
					return stays
				}
				return nil
			})
			if err != nil && !errors.Is(err, stays) {
				errs = append(errs, err)
				continue
			}
		}
		if reason != "" {
			fmt.Fprintf(tw, "keep\t%s\t%s\n", name, reason)
			continue
		}
		removed++
		fmt.Fprintf(tw, "remove\t%s\t%d/%d steps done\n", name, steps, steps)
	}
	errs = append(errs, tw.Flush())
	summary := "%d to remove; run again with --apply\n"
	if apply {
		summary = "removed %d\n"
	}
	fmt.Printf(summary, removed)
	return errors.Join(errs...)
}

func setupMachineCmd(config string, args []string) error {
	usage := errors.New("usage: cairn machines setup <machine> --from <machine> [<repo>...]")
	var from string
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&from, "from", "", "")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") || flags.Parse(args[1:]) != nil || from == "" {
		return usage
	}
	repos := flags.Args()
	if slices.ContainsFunc(repos, func(r string) bool { return strings.HasPrefix(r, "-") }) {
		return usage
	}
	c, err := machine.ReadConfig(config)
	if err != nil {
		return err
	}
	ms := c.List()
	dst, err := machine.Find(ms, args[0])
	if err != nil {
		return err
	}
	src, err := machine.Find(ms, from)
	if err != nil {
		return err
	}
	return machine.Setup(os.Stdout, dst, src, repos, c.Kinds(), host.RexAgents)
}

func skillsCmd(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "list":
		for _, t := range skills.Topics {
			fmt.Printf("%-8s %s\n", t.Name, t.Summary)
		}
		return nil
	case len(args) >= 2 && args[0] == "get":
		guide, err := skills.Get(args[1], slices.Contains(args[2:], "--full"))
		if err != nil {
			return err
		}
		fmt.Print(guide)
		return nil
	}
	return errors.New("usage: cairn skills list | cairn skills get <topic> [--full]")
}

func termWidth() int {
	if w, _, err := term.GetSize(os.Stdout.Fd()); err == nil && w > 0 {
		return w
	}
	if w, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil {
		return w
	}
	return 80
}

func report(cs []setup.Check, asJSON bool) error {
	setup.Write(os.Stdout, cs, asJSON)
	if setup.Failed(cs) {
		return errors.New("some checks failed")
	}
	return nil
}

func waitLimit(args []string) (time.Duration, error) {
	if len(args) == 0 {
		return 0, nil
	}
	if len(args) == 2 && args[0] == "--for" {
		if n, ok := number(args[1]); ok && n > 0 {
			return time.Duration(n) * time.Second, nil
		}
	}
	return 0, errors.New("usage: cairn wait [--for <seconds>]")
}

type recordOpts struct {
	own               bool
	dir, repo, target string
}

func recordArgs(args []string) recordOpts {
	o := recordOpts{dir: "."}
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--own":
			o.own = true
		case (a == "-C" || a == "-R") && i+1 < len(args):
			i++
			if a == "-C" {
				o.dir = args[i]
			} else {
				o.repo = args[i]
			}
		case strings.HasPrefix(a, "-C") && len(a) > 2:
			o.dir = a[2:]
		case strings.HasPrefix(a, "-R") && len(a) > 2:
			o.repo = a[2:]
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) > 0 {
		o.target = rest[0]
	}
	return o
}

func record(app ui.App, key string, o recordOpts) error {
	url := trail.LeadingURL(o.target)
	if url == "" {
		gh := []string{"pr", "view"}
		if o.target != "" {
			gh = append(gh, o.target)
		}
		if o.repo != "" {
			gh = append(gh, "-R", o.repo)
		}
		cmd := exec.Command("gh", append(gh, "--json", "url", "-q", ".url")...)
		cmd.Dir = o.dir
		out, err := cmd.Output()
		if err != nil {
			return nil
		}
		url = strings.TrimRight(string(out), "\n")
		if trail.LeadingURL(url) != url {
			return nil
		}
	}
	app.Cache.Fetch([]string{url})
	p, ok := app.Cache.Read(url)
	if !ok {
		return nil
	}
	at, _ := session.Where(o.dir)
	return app.Sessions.Record(key, url, o.own, p.Head, at)
}

func runHook(app ui.App, in io.Reader, out io.Writer) {
	defer func() { recover() }()
	p, err := hook.Parse(in)
	if err != nil || !trail.ValidName(p.SessionID) {
		return
	}
	switch p.Event {
	case "PostToolUse":
		for _, args := range hook.Records(p) {
			app.Spawn(slices.Concat([]string{"__record", p.SessionID}, args)...)
		}
	case "SessionStart":
		app.Sessions.NoteHooked(p.SessionID)
		app.Sessions.NotePane(p.SessionID, session.Pane())
		if ctx := app.Context(p.SessionID, p.Cwd); ctx != "" {
			out.Write(hook.SessionStartOutput(ctx))
		}
	}
}

func asks(home string) machine.Asks { return machine.Asks{Dir: filepath.Join(home, "cache", "asks")} }

func ask(app ui.App, name string, args []string) error {
	done := len(args) > 0 && args[0] == "--done"
	if done {
		args = args[1:]
	}
	usage := errors.New(`usage: cairn ask [--done] "<question>"`)
	if len(args) != 1 || strings.HasPrefix(args[0], "--") {
		return usage
	}
	question := trail.QuestionText(args[0])
	if question == "" {
		return usage
	}
	trails := app.Sessions.Trails
	if done {
		q, err := trails.Answered(name, question)
		if err == nil {
			fmt.Printf("closed: %s\n", q.Text)
		}
		// Even without a match: the user may have deleted the question from the file.
		return errors.Join(err, app.ClearMarks(name))
	}
	asked, err := trails.Ask(name, question)
	if err != nil || !asked {
		return err
	}
	return asks(app.Sessions.Dir).Show(name, question)
}

func add(app ui.App, name string, steps []string) error {
	trails := app.Sessions.Trails
	if _, err := trails.Create(name); err != nil {
		return err
	}
	var urls []string
	for _, s := range steps {
		if ref := trail.ParseRef(trail.StripControl(s)); ref != "" {
			urls = append(urls, trail.URL(ref))
		}
	}
	if unknown := app.Cache.Unknown(urls...); len(unknown) > 0 {
		return fmt.Errorf("%s: no such PR", trail.Ref(unknown[0]))
	}
	return trails.Add(name, false, steps...)
}

func rexWorkers(server string, names []string) (map[string]worker.Status, error) {
	got, err := host.RexWorkers(server, names)
	if err != nil {
		return nil, err
	}
	out := map[string]worker.Status{}
	for name, s := range got {
		st := worker.Status{State: s.State, Message: s.Message, Kind: s.Kind, Since: s.Since}
		for _, r := range s.Reports {
			st.Reports = append(st.Reports, worker.Report(r))
		}
		out[name] = st
	}
	return out, nil
}

func spawn(args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := &exec.Cmd{
		Path:        filepath.Join(filepath.Dir(self), "cairn"),
		Args:        slices.Concat([]string{"cairn"}, args),
		SysProcAttr: &syscall.SysProcAttr{Setpgid: true},
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func number(s string) (int, bool) {
	if strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}
