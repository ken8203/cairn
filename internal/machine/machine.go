package machine

import (
	"cmp"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

const (
	static = "static"
	// running is the only state cairn queries a machine in; a pool names the others.
	running = "running"
	failed  = "error"
)

const listTimeout = 30 * time.Second

// Machine is one place a worker can run. `cairn machines --json` prints it.
type Machine struct {
	Name string `json:"name"`
	// Source is "static", or the name of the pool that listed the machine.
	Source string `json:"source"`
	State  string `json:"state"`
	SSH    string `json:"ssh,omitempty"`
	Rex    string `json:"rex,omitempty"`
	Wake   string `json:"wake,omitempty"`
	Load   *Load  `json:"load,omitzero"`
	// Agents is nil unless the machine's Rex answered.
	Agents   *Agents  `json:"agents,omitzero"`
	Errors   []string `json:"errors,omitempty"`
	Settings `json:"-"`
}

type Agents struct {
	Total int `json:"total"`
	Busy  int `json:"busy"`
}

// listed is one machine as a pool's list command prints it.
type listed struct {
	Entry
	State string `json:"state"`
	Wake  string `json:"wake"`
	Load  *Load  `json:"load"`
}

func (c Config) List() []Machine {
	dispatch := c.Dispatch.or(defaults)
	pools := make([][]Machine, len(c.Pools))
	errs := make([]error, len(c.Pools))
	var wg sync.WaitGroup
	for i, p := range c.Pools {
		wg.Go(func() { pools[i], errs[i] = p.list(dispatch) })
	}
	wg.Wait()

	var ms []Machine
	taken := map[string]bool{}
	for _, e := range c.Machines {
		taken[e.Name] = true
		ms = append(ms, newMachine(e, static, running, dispatch))
	}
	for i, p := range c.Pools {
		err := errs[i]
		if j := slices.IndexFunc(pools[i], func(m Machine) bool { return taken[m.Name] }); j >= 0 {
			err = fmt.Errorf("lists %s, a name another machine has", pools[i][j].Name)
		}
		if err != nil {
			ms = append(ms, Machine{Name: p.Name, Source: p.Name, State: failed, Errors: []string{trail.StripControl("list: " + err.Error())}})
			continue
		}
		for _, m := range pools[i] {
			taken[m.Name] = true
		}
		ms = append(ms, pools[i]...)
	}
	return ms
}

func Probe(ms []Machine, agents func(server string) (total, busy int, err error)) {
	var wg sync.WaitGroup
	for i := range ms {
		if ms[i].State == running {
			wg.Go(func() { ms[i].probe(agents) })
		}
	}
	wg.Wait()
}

func newMachine(e Entry, source, state string, outer Settings) Machine {
	return Machine{Name: e.Name, Source: source, State: state, SSH: cmp.Or(e.SSH, e.Name), Rex: cmp.Or(e.Rex, e.Name), Settings: e.or(outer)}
}

func (p Pool) list(dispatch Settings) ([]Machine, error) {
	out, err := output(listTimeout, "sh", "-c", p.List)
	if err != nil {
		return nil, err
	}
	var all []listed
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("not a JSON array of machines: %w", err)
	}
	var ms []Machine
	seen := map[string]bool{}
	for _, l := range all {
		if err := checkEntry(l.Entry, seen); err != nil {
			return nil, err
		}
		if l.State == "" {
			return nil, fmt.Errorf("%s has no state", l.Name)
		}
		if l.Load != nil && l.Load.CPUs <= 0 {
			return nil, fmt.Errorf("%s: load without cpus", l.Name)
		}
		m := newMachine(l.Entry, p.Name, trail.StripControl(l.State), p.Settings.or(dispatch))
		m.Wake, m.Load = trail.StripControl(l.Wake), l.Load
		ms = append(ms, m)
	}
	return ms, nil
}

func (m *Machine) probe(agents func(server string) (total, busy int, err error)) {
	var wg sync.WaitGroup
	var a Agents
	var rexErr, loadErr error
	wg.Go(func() { a.Total, a.Busy, rexErr = agents(m.Rex) })
	if m.Load == nil {
		var l Load
		if loadErr = m.call("load", &l); loadErr == nil {
			m.Load = &l
		}
	}
	wg.Wait()
	if rexErr == nil {
		m.Agents = &a
	}
	for _, err := range []error{rexErr, loadErr} {
		if err != nil {
			m.Errors = append(m.Errors, trail.StripControl(err.Error()))
		}
	}
}

func Pick(ms []Machine) (Machine, error) {
	var fit []Machine
	for _, m := range ms {
		if m.State == running && m.Agents != nil && m.Load != nil {
			fit = append(fit, m)
		}
	}
	if len(fit) > 0 {
		return slices.MinFunc(fit, func(a, b Machine) int {
			return cmp.Or(
				cmp.Compare(a.Agents.Busy, b.Agents.Busy),
				cmp.Compare(a.Load.perCPU(), b.Load.perCPU()),
				cmp.Compare(b.Load.free(), a.Load.free()),
			)
		}), nil
	}
	if len(ms) == 0 {
		return Machine{}, errors.New("no machines")
	}
	msg := "no machine can take a worker"
	for _, m := range ms {
		why := m.State
		switch {
		case len(m.Errors) > 0:
			why = strings.Join(m.Errors, "; ")
		case m.Wake != "":
			why += "; wake it with `" + m.Wake + "`"
		}
		msg += "\n  " + m.Name + ": " + why
	}
	return Machine{}, errors.New(msg)
}

func Write(w io.Writer, ms []Machine) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSOURCE\tSTATE\tREX\tCPU\tLOAD1\tMEMORY\tAGENTS\tBUSY")
	for _, m := range ms {
		rex, cpus, load1, memory, agents, busy := "-", "-", "-", "-", "-", "-"
		if m.Agents != nil {
			rex, agents, busy = "ok", strconv.Itoa(m.Agents.Total), strconv.Itoa(m.Agents.Busy)
		} else if m.State == running {
			rex = "down"
		}
		if l := m.Load; l != nil {
			cpus, load1 = strconv.Itoa(l.CPUs), strconv.FormatFloat(l.Load1, 'f', 2, 64)
			memory = fmt.Sprintf("%.1f/%.1fG", gib(l.MemUsed), gib(l.MemTotal))
		}
		fmt.Fprintln(tw, strings.Join([]string{m.Name, m.Source, m.State, rex, cpus, load1, memory, agents, busy}, "\t"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	gap := "\n"
	for _, m := range ms {
		for _, e := range m.Errors {
			if _, err := fmt.Fprintf(w, "%s%s: %s\n", gap, m.Name, e); err != nil {
				return err
			}
			gap = ""
		}
	}
	return nil
}

func gib(b uint64) float64 { return float64(b) / (1 << 30) }
