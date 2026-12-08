package dispatch

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/ken8203/cairn/internal/machine"
	"github.com/ken8203/cairn/internal/trail"
)

// Prune looks on every running machine, or on the one named, for what finished tasks left,
// and prints a line for each thing. With apply it removes those marked prune. A machine
// that can't be swept is a line like any other, not an error.
func (d Dispatcher) Prune(name string, apply bool, w io.Writer) error {
	var ms []machine.Machine
	if name == "" {
		ms = d.Config.List()
	} else {
		all := d.Config.Named(name)
		i := slices.IndexFunc(all, func(m machine.Machine) bool { return m.Name == name })
		if i < 0 {
			_, err := machine.Find(all, name)
			return err
		}
		ms = all[i : i+1]
	}
	d.Servers.Remember(ms)

	found := make([][]machine.Finding, len(ms))
	var wg sync.WaitGroup
	for i, m := range ms {
		wg.Go(func() {
			var err error
			if found[i], err = d.sweep(m, apply); err != nil {
				found[i] = append(found[i], machine.Finding{Item: machine.Item{Kind: machine.MachineItem}, Verdict: machine.Skip, Reason: err.Error()})
			}
		})
	}
	wg.Wait()

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	pruned := 0
	for i, m := range ms {
		for _, f := range found[i] {
			if f.Verdict == machine.Prune {
				pruned++
			}
			fields := []string{string(f.Verdict), m.Name, string(f.Kind), f.String(), f.Reason}
			for j := range fields {
				fields[j] = trail.StripControl(fields[j])
			}
			fmt.Fprintln(tw, strings.Join(fields, "\t"))
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	summary := "%d to prune; run again with --apply\n"
	if apply {
		summary = "pruned %d\n"
	}
	_, err := fmt.Fprintf(w, summary, pruned)
	return err
}

func (d Dispatcher) sweep(m machine.Machine, apply bool) ([]machine.Finding, error) {
	if !m.Running() {
		return nil, errors.New(m.Why())
	}
	states, err := d.Rex.States(m.Rex)
	if err != nil {
		return nil, unreachable(m, err)
	}
	checked, err := m.Check()
	if err != nil {
		return nil, err
	}
	found, err := checked.Scan(states)
	if err != nil || !apply {
		return found, err
	}
	var chosen []machine.Item
	for _, f := range found {
		if f.Verdict == machine.Prune {
			chosen = append(chosen, f.Item)
		}
	}
	if len(chosen) == 0 {
		return found, nil
	}
	// Asked again, since a worker may have started on something during the scan.
	if states, err = d.Rex.States(m.Rex); err != nil {
		return unconfirmed(found), unreachable(m, err)
	}
	done, err := checked.Prune(states, chosen)
	if err != nil {
		return unconfirmed(found), err
	}
	d.endSessions(m.Rex, done)
	for _, f := range done {
		if i := slices.IndexFunc(found, func(old machine.Finding) bool { return old.Item == f.Item }); i >= 0 {
			found[i] = f
		} else {
			found = append(found, f)
		}
	}
	return found, nil
}

// unconfirmed is for a machine that never said what it removed, perhaps some of it.
func unconfirmed(found []machine.Finding) []machine.Finding {
	for i := range found {
		if found[i].Verdict == machine.Prune {
			found[i].Verdict, found[i].Reason = machine.Skip, "not confirmed removed; see the machine line"
		}
	}
	return found
}

func (d Dispatcher) endSessions(server string, done []machine.Finding) {
	if !slices.ContainsFunc(done, ends) {
		return
	}
	states, err := d.Rex.States(server)
	for i := range done {
		f := &done[i]
		if !ends(*f) {
			continue
		}
		failed := err
		if failed == nil {
			failed = d.end(server, f.Name, states[f.Name].State)
		}
		if failed != nil {
			f.Verdict, f.Reason = machine.Skip, f.Reason+"; left its session: "+failed.Error()
		}
	}
}

func ends(f machine.Finding) bool { return f.Verdict == machine.Prune && f.EndSessions }

func (d Dispatcher) end(server, task, state string) error {
	if machine.Busy(state) {
		return errors.New("its worker is " + state)
	}
	ids, err := d.Rex.Workers(server, task)
	if err != nil || len(ids) == 0 {
		return err
	}
	return d.Rex.Kill(server, ids)
}
