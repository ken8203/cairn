package dispatch

import (
	"cmp"
	json "encoding/json/v2"
	"fmt"
	"io"
	"iter"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ken8203/cairn/internal/machine"
	"github.com/ken8203/cairn/internal/trail"
)

var commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func (d Dispatcher) Collect(host, task, dir string, w io.Writer) error {
	m, err := d.ready(host)
	if err != nil {
		return err
	}
	mail, err := m.Collect(task)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	report := filepath.Join(dir, machine.ReportFile)
	if err := os.WriteFile(report, mail.Report, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, machine.RecordFile), mail.Record, 0o644); err != nil {
		return err
	}
	var record machine.Record
	if err := json.Unmarshal(mail.Record, &record); err != nil {
		return fmt.Errorf("%s's %s: %w", task, machine.RecordFile, err)
	}
	if record.Branch != "" {
		if err := fetch(m.Machine, record, w); err != nil {
			return err
		}
	}
	fmt.Fprintln(w, "report:", report)
	return nil
}

func (d Dispatcher) Clean(host, task, name string, w io.Writer) error {
	if err := machine.CheckTask(task); err != nil {
		return err
	}
	m, err := d.ready(host)
	if err != nil {
		return err
	}
	ids, err := d.Rex.Workers(m.Rex, task)
	if err != nil {
		return err
	}
	ours, owner, err := m.HasTask(task)
	if err != nil {
		return err
	}
	worker := trail.Worker{Host: host, Name: task}
	if owner != "" && owner != cmp.Or(name, task) {
		// The worker can write its record, and this goes into a command to run.
		if !trail.ValidName(owner) {
			return fmt.Errorf("%s on %s: its %s has no valid trail name: %q", task, m.Name, machine.RecordFile, owner)
		}
		return fmt.Errorf("%s on %s belongs to trail %s: tick your own step with `cairn done %s`, or `cairn use %[3]s` only to take that trail's work over", task, m.Name, owner, worker)
	}
	// Ticked before its session ends, so a running `cairn wait` doesn't report it gone.
	if err := d.tick(name, worker, w); err != nil {
		return err
	}
	switch {
	case len(ids) == 0:
		fmt.Fprintf(w, "no worker session %s on %s\n", task, m.Name)
	case !ours:
		// A mistyped task can be the label of someone's own session.
		fmt.Fprintf(w, "left Rex session %s on %s: the machine has no such task to clean\n", task, m.Name)
	default:
		if err := d.Rex.Kill(m.Rex, ids); err != nil {
			return err
		}
		fmt.Fprintf(w, "ended Rex session %s on %s\n", strings.Join(ids, ", "), m.Name)
	}
	did, err := m.Clean(task)
	if err != nil {
		return err
	}
	printLines(w, slices.Values(did))
	fmt.Fprintln(w, "cleaned", task)
	return nil
}

func (d Dispatcher) tick(name string, worker trail.Worker, w io.Writer) error {
	steps, _ := d.Trails.Load(name)
	if !slices.ContainsFunc(steps, func(s trail.Step) bool { return s.Followed() && s.Worker == worker }) {
		fmt.Fprintf(w, "no step %s to tick\n", worker)
		return nil
	}
	if _, _, err := d.Trails.SetTicked(name, worker.String(), true); err != nil {
		return err
	}
	fmt.Fprintf(w, "ticked %s on %s\n", worker, name)
	return nil
}

// printLines prints what a worker or its machine wrote, without what a terminal would act
// on.
func printLines(w io.Writer, lines iter.Seq[string]) {
	for line := range lines {
		fmt.Fprintln(w, trail.StripControl(line))
	}
}

// The worker can write the record, so nothing in it reaches git unchecked.
func fetch(m machine.Machine, r machine.Record, w io.Writer) error {
	if fi, err := os.Stat(r.Repo); !filepath.IsAbs(r.Repo) || err != nil || !fi.IsDir() {
		return fmt.Errorf("no repo %q on this computer", r.Repo)
	}
	if !commitPattern.MatchString(r.Base) || !path.IsAbs(r.Clone) {
		return fmt.Errorf("%s names no clone and base commit: %q, %q", machine.RecordFile, r.Clone, r.Base)
	}
	if _, err := machine.Git(r.Repo, "check-ref-format", "refs/heads/"+r.Branch); err != nil {
		return fmt.Errorf("%q is no branch name: %w", r.Branch, err)
	}
	ref := "refs/remotes/" + m.Name + "/" + r.Branch
	// git would follow the branch's tags, which the worker can make.
	if _, err := machine.Git(r.Repo, "fetch", "-q", "--no-tags", "--no-recurse-submodules", m.URL(r.Clone), "+refs/heads/"+r.Branch+":"+ref); err != nil {
		return err
	}
	fmt.Fprintf(w, "branch: %s (base %s)\n", ref, r.Base)
	for _, args := range [][]string{{"log", "--oneline", r.Base + ".." + ref}, {"diff", "--stat", r.Base, ref}} {
		out, err := machine.GitOutput(r.Repo, append(args, "--no-color", "--")...)
		if err != nil {
			return err
		}
		printLines(w, strings.Lines(out))
	}
	return nil
}
