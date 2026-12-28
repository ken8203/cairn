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
	Agents *Agents `json:"agents,omitzero"`
	// Version is empty unless the machine's cairn was asked and said.
	Version        string   `json:"version,omitempty"`
	VersionDiffers bool     `json:"version_differs,omitzero"`
	Errors         []string `json:"errors,omitempty"`
	Settings       `json:"-"`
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

func (c Config) static(name string) (Entry, bool) {
	i := slices.IndexFunc(c.Machines, func(e Entry) bool { return e.Name == name })
	if i < 0 {
		return Entry{}, false
	}
	return c.Machines[i], true
}

// Named is the listing to find name in. [[machines]] wins a clash, so its names need no
// pool's command.
func (c Config) Named(name string) []Machine {
	if _, ok := c.static(name); ok {
		c.Pools = nil
	}
	return c.List()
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

func Probe(ms []Machine, versions bool, agents func(server string) (total, busy int, err error)) {
	var wg sync.WaitGroup
	for i := range ms {
		if ms[i].State == running {
			wg.Go(func() { ms[i].probe(versions, agents) })
		}
	}
	wg.Wait()
}

func newMachine(e Entry, source, state string, outer Settings) Machine {
	return Machine{Name: e.Name, Source: source, State: state, SSH: cmp.Or(e.SSH, e.Name), Rex: cmp.Or(e.Rex, e.Name), Settings: e.or(outer)}
}

func (p Pool) list(dispatch Settings) ([]Machine, error) {
	out, err := output(listTimeout, "", nil, "sh", "-c", p.List)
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

func (m *Machine) probe(versions bool, agents func(server string) (total, busy int, err error)) {
	var wg sync.WaitGroup
	var a Agents
	var rexErr, loadErr error
	wg.Go(func() { a.Total, a.Busy, rexErr = agents(m.Rex) })
	if m.Load == nil {
		var l Load
		if loadErr = m.call("load", &l); loadErr == nil {
			m.Load = &l
		}
	} else if versions {
		loadErr = m.check()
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

func Compare(ms []Machine, ownVersion string) {
	for i := range ms {
		ms[i].VersionDiffers = ms[i].differs(ownVersion)
	}
}

func (m Machine) differs(ownVersion string) bool {
	return m.Version != "" && m.Version != ownVersion
}

// Pick is the running machine best placed for a new worker: the fewest busy agents, then
// the lowest load per CPU, then the most free memory, among those whose cairn speaks this
// protocol.
func Pick(ms []Machine) (Checked, error) {
	ms = slices.Clone(ms)
	var fit []*Machine
	for i := range ms {
		if m := &ms[i]; m.State == running && m.Agents != nil && m.Load != nil {
			fit = append(fit, m)
		}
	}
	slices.SortStableFunc(fit, func(a, b *Machine) int {
		return cmp.Or(
			cmp.Compare(a.Agents.Busy, b.Agents.Busy),
			cmp.Compare(a.Load.perCPU(), b.Load.perCPU()),
			cmp.Compare(b.Load.free(), a.Load.free()),
		)
	})
	for _, m := range fit {
		checked, err := m.Check()
		if err == nil {
			return checked, nil
		}
		m.Errors = append(slices.Clip(m.Errors), trail.StripControl(err.Error()))
	}
	if len(ms) == 0 {
		return Checked{}, errors.New("no machines")
	}
	msg := "no machine can take a worker"
	for _, m := range ms {
		msg += "\n  " + m.Name + ": " + m.Why()
	}
	return Checked{}, errors.New(msg)
}

func (m Machine) Running() bool { return m.State == running }

// Why says what keeps a machine from being used: what went wrong with it, else its state
// and how to wake it.
func (m Machine) Why() string {
	switch {
	case len(m.Errors) > 0:
		return strings.Join(m.Errors, "; ")
	case m.Wake != "":
		return m.State + "; wake it with `" + m.Wake + "`"
	}
	return m.State
}

func Find(ms []Machine, name string) (Machine, error) {
	var failures []string
	for _, m := range ms {
		switch {
		case m.State == failed:
			failures = append(failures, "\n  "+m.Name+": "+strings.Join(m.Errors, "; "))
		case m.Name != name:
		case m.State == running:
			return m, nil
		default:
			return Machine{}, fmt.Errorf("%s is %s", m.Name, m.Why())
		}
	}
	return Machine{}, fmt.Errorf("no machine %q in config.toml%s", name, strings.Join(failures, ""))
}

func Write(w io.Writer, ms []Machine, ownVersion string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSOURCE\tSTATE\tREX\tCPU\tLOAD1\tMEMORY\tAGENTS\tBUSY\tVERSION")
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
		version := cmp.Or(m.Version, "-")
		fmt.Fprintln(tw, strings.Join([]string{m.Name, m.Source, m.State, rex, cpus, load1, memory, agents, busy, version}, "\t"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	gap := "\n"
	for _, m := range ms {
		notes := m.Errors
		if m.differs(ownVersion) {
			notes = append(slices.Clip(notes), fmt.Sprintf("runs cairn %s, this cairn %s", m.Version, ownVersion))
		}
		for _, e := range notes {
			if _, err := fmt.Fprintf(w, "%s%s: %s\n", gap, m.Name, e); err != nil {
				return err
			}
			gap = ""
		}
	}
	return nil
}

func gib(b uint64) float64 { return float64(b) / (1 << 30) }
