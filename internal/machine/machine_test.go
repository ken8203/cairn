package machine

import (
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const versionOK = `echo '{"protocol":4}'`

// fakeSSH puts an ssh on PATH that answers each "<destination> <op>" with a shell snippet.
func fakeSSH(t *testing.T, answers map[string]string) (log func() []string) {
	t.Helper()
	dir := t.TempDir()
	// ssh -o BatchMode=yes -o ConnectTimeout=10 <destination> -- <cairn> __machine <op>
	script := "#!/bin/sh\necho \"$*\" >> " + dir + "/log\ncase \"$5 $9\" in\n"
	for asked, body := range answers {
		script += "'" + asked + "') " + body + " ;;\n"
	}
	script += "*) echo 'ssh: unexpected' >&2; exit 255 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return func() []string {
		b, _ := os.ReadFile(filepath.Join(dir, "log"))
		return slices.Collect(strings.Lines(string(b)))
	}
}

func config(t *testing.T, toml string) Config {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(file, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := ReadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func noAgents(string) (int, int, error) { return 0, 0, nil }

func resolve(c Config, agents func(string) (int, int, error)) []Machine {
	ms := c.List()
	Probe(ms, true, agents)
	return ms
}

func named(t *testing.T, ms []Machine, name string) Machine {
	t.Helper()
	i := slices.IndexFunc(ms, func(m Machine) bool { return m.Name == name })
	if i < 0 {
		t.Fatalf("no machine %s in %+v", name, ms)
	}
	return ms[i]
}

func names(ms []Machine) (out []string) {
	for _, m := range ms {
		out = append(out, m.Name+" "+m.Source+" "+m.State)
	}
	return out
}

func TestPools(t *testing.T) {
	log := fakeSSH(t, nil)
	c := config(t, `
[[pools]]
name = "cloud"
list = """echo '[
  {"name":"a","state":"stopped","ssh":"me@a.example","rex":"a-rex","wake":"cloud up a","extra":true},
  {"name":"b","state":"released"}]'"""

[[pools]]
name = "garbage"
list = "echo 'Logged out.'"

[[pools]]
name = "failing"
list = "echo warming up >&2; echo 'not logged in' >&2; exit 3"

[[pools]]
name = "object"
list = "echo '{}'"

[[pools]]
name = "nameless"
list = """echo '[{"state":"running"}]'"""

[[pools]]
name = "stateless"
list = """echo '[{"name":"c"}]'"""

[[pools]]
name = "cpuless"
list = """echo '[{"name":"d","state":"stopped","load":{"load1":1}}]'"""

[[pools]]
name = "option"
list = """echo '[{"name":"e","state":"stopped","ssh":"-oProxyCommand=x"}]'"""

[[pools]]
name = "twice"
list = """echo '[{"name":"f","state":"stopped"},{"name":"f","state":"stopped"}]'"""

[[pools]]
name = "clash"
list = """echo '[{"name":"g","state":"stopped"},{"name":"b","state":"stopped"}]'"""

[[pools]]
name = "after"
list = """echo '[{"name":"g","state":"stopped"}]'"""
`)
	ms := resolve(c, noAgents)

	want := []string{
		"a cloud stopped", "b cloud released",
		"garbage garbage error", "failing failing error", "object object error", "nameless nameless error",
		"stateless stateless error", "cpuless cpuless error", "option option error", "twice twice error",
		"clash clash error", "g after stopped",
	}
	if got := names(ms); !slices.Equal(got, want) {
		t.Fatalf("listed %q\nwant %q", got, want)
	}
	a, b := ms[0], ms[1]
	if a.SSH != "me@a.example" || a.Rex != "a-rex" || a.Wake != "cloud up a" || len(a.Errors) > 0 {
		t.Errorf("a = %+v", a)
	}
	if b.SSH != "b" || b.Rex != "b" {
		t.Errorf("ssh and rex default to the name: %+v", b)
	}
	for name, why := range map[string]string{
		"garbage":   "list: not a JSON array of machines",
		"failing":   "list: not logged in (exit status 3)",
		"object":    "list: not a JSON array of machines",
		"nameless":  `list: invalid name ""`,
		"stateless": "list: c has no state",
		"cpuless":   "list: d: load without cpus",
		"option":    `list: e: invalid ssh destination "-oProxyCommand=x"`,
		"twice":     "list: f is named twice",
		"clash":     "list: lists b, a name another machine has",
	} {
		if got := named(t, ms, name).Errors; len(got) != 1 || !strings.HasPrefix(got[0], why) {
			t.Errorf("%s: %q, want %q", name, got, why)
		}
	}
	if len(log()) > 0 {
		t.Errorf("asked a machine that isn't running: %q", log())
	}
}

func TestListLeavingAChildBehind(t *testing.T) {
	c := config(t, `
[[pools]]
name = "p"
list = """sleep 3 >/dev/null & echo '[{"name":"a","state":"stopped"}]'"""
`)
	if got := names(c.List()); !slices.Equal(got, []string{"a p stopped"}) {
		t.Errorf("listed %q", got)
	}
}

func TestLoadSource(t *testing.T) {
	log := fakeSSH(t, map[string]string{
		"measured version": versionOK,
		"measured load":    `echo '{"os":"darwin","cpus":10,"load1":1.5,"mem_used":3,"mem_total":9}'`,
		"newer version":    `echo '{"protocol":5}'`,
		"older version":    `echo '{"protocol":1}'`,
		"old version":      `echo "cairn: unknown command '__machine'; see \` + "`cairn --help\\`" + `" >&2; exit 1`,
		"bare version":     `echo 'bash: line 1: cairn: command not found' >&2; exit 127`,
		"broken version":   versionOK,
		"broken load":      `echo 'cairn: /proc/loadavg: gone' >&2; exit 1`,
		"chatty version":   `echo 'Welcome!'`,
	})
	c := config(t, `
[[machines]]
name = "measured"
cairn = "~/bin/cairn"

[[machines]]
name = "newer"

[[machines]]
name = "older"

[[machines]]
name = "old"

[[machines]]
name = "bare"

[[machines]]
name = "broken"

[[machines]]
name = "chatty"

[[machines]]
name = "away"

[[pools]]
name = "p"
list = """echo '[{"name":"given","state":"running","load":{"cpus":8,"load1":2.1,"mem_used":1,"mem_total":2}}]'"""
`)
	ms := resolve(c, func(server string) (int, int, error) {
		if server == "away" {
			return 0, 0, errors.New("no server\x1b[31m")
		}
		return 3, 1, nil
	})

	if m := named(t, ms, "measured"); m.Load == nil || *m.Load != (Load{OS: "darwin", CPUs: 10, Load1: 1.5, MemUsed: 3, MemTotal: 9}) ||
		m.Agents == nil || *m.Agents != (Agents{Total: 3, Busy: 1}) || len(m.Errors) > 0 {
		t.Errorf("measured: %+v %+v", m, m.Load)
	}
	if m := named(t, ms, "given"); m.Load == nil || *m.Load != (Load{CPUs: 8, Load1: 2.1, MemUsed: 1, MemTotal: 2}) {
		t.Errorf("given: %+v", m)
	}
	for name, want := range map[string][]string{
		"newer":  {"upgrade cairn here: newer speaks protocol 5, this cairn 4"},
		"older":  {"upgrade cairn on older: it speaks protocol 1, this cairn 4"},
		"old":    {"upgrade cairn on old"},
		"bare":   {"no cairn on bare: install it, or set `cairn` to its path in config.toml"},
		"broken": {"cairn __machine load on broken: cairn: /proc/loadavg: gone (exit status 1)"},
		"away":   {"no server[31m", "ssh away: ssh: unexpected (exit status 255)"},
	} {
		if m := named(t, ms, name); !slices.Equal(m.Errors, want) || m.Load != nil {
			t.Errorf("%s: %q, load %+v", name, m.Errors, m.Load)
		}
	}
	if m := named(t, ms, "chatty"); len(m.Errors) != 1 || !strings.HasPrefix(m.Errors[0], "cairn __machine version on chatty: ") {
		t.Errorf("chatty: %q", m.Errors)
	}
	if named(t, ms, "away").Agents != nil {
		t.Error("away: agents without Rex")
	}

	asked := map[string][]string{}
	for _, line := range log() {
		f := strings.Fields(line)
		asked[f[4]] = append(asked[f[4]], f[len(f)-1])
		if f[4] == "measured" && line != "-o BatchMode=yes -o ConnectTimeout=10 measured -- ~/bin/cairn __machine "+f[len(f)-1]+"\n" {
			t.Errorf("ran ssh %q", line)
		}
	}
	for name, want := range map[string][]string{
		"measured": {"version", "load"},
		"newer":    {"version"},
		"older":    {"version"},
		"old":      {"version"},
		"given":    {"version"},
	} {
		if !slices.Equal(asked[name], want) {
			t.Errorf("%s was asked %q, want %q", name, asked[name], want)
		}
	}
}

func TestVersions(t *testing.T) {
	load := `echo '{"cpus":1,"load1":0,"mem_used":1,"mem_total":2}'`
	log := fakeSSH(t, map[string]string{
		"same version":  `echo '{"protocol":4,"version":"1.2.0"}'`,
		"same load":     load,
		"other version": `echo '{"protocol":4,"version":"1.1.0\\u001b[31m"}'`,
		"other load":    load,
		"older version": versionOK,
		"older load":    load,
		"ahead version": `echo '{"protocol":5,"version":"2.0.0"}'`,
		"away version":  `exit 255`,
		"given version": `echo '{"protocol":4,"version":"1.1.0"}'`,
	})
	c := config(t, `
[[machines]]
name = "same"

[[machines]]
name = "other"

[[machines]]
name = "older"

[[machines]]
name = "ahead"

[[machines]]
name = "away"

[[pools]]
name = "p"
list = """echo '[{"name":"given","state":"running","load":{"cpus":1,"load1":0,"mem_used":1,"mem_total":2}}]'"""
`)
	ms := resolve(c, noAgents)
	Compare(ms, "1.2.0")

	for name, want := range map[string]struct {
		version string
		differs bool
	}{
		"same":  {"1.2.0", false},
		"other": {"1.1.0[31m", true},
		"older": {"", false},
		"ahead": {"2.0.0", true},
		"away":  {"", false},
		"given": {"1.1.0", true},
	} {
		if m := named(t, ms, name); m.Version != want.version || m.VersionDiffers != want.differs {
			t.Errorf("%s: version %q, differs %t", name, m.Version, m.VersionDiffers)
		}
	}
	// Only a machine whose pool gave its load is asked for the version alone.
	if got := len(log()); got != 9 {
		t.Errorf("ran ssh %d times: %q", got, log())
	}
}

func TestPick(t *testing.T) {
	answers := map[string]string{}
	for _, name := range []string{"idle", "big", "roomy", "first", "last"} {
		answers[name+" version"] = versionOK
	}
	fakeSSH(t, answers)
	m := func(name string, busy int, load1 float64, cpus int, free uint64) Machine {
		return Machine{Name: name, SSH: name, State: running, Agents: &Agents{Total: 9, Busy: busy},
			Load: &Load{CPUs: cpus, Load1: load1, MemUsed: 100 - free, MemTotal: 100}}
	}
	rexDown := Machine{Name: "rexdown", State: running, Load: &Load{CPUs: 64, MemTotal: 100}, Errors: []string{"no Rex"}}
	unmeasured := Machine{Name: "unmeasured", State: running, Agents: &Agents{}, Errors: []string{"upgrade cairn on unmeasured"}}
	stopped := Machine{Name: "stopped", State: "stopped", Wake: "cloud up", Agents: &Agents{}, Load: &Load{CPUs: 64, MemTotal: 100}}
	for _, tt := range []struct {
		name, want string
		of         []Machine
	}{
		{"fewest busy agents", "idle", []Machine{m("busy", 1, 0, 8, 99), m("idle", 0, 8, 8, 1)}},
		{"then the lowest load per CPU", "big", []Machine{m("small", 0, 2, 2, 99), m("big", 0, 4, 16, 1)}},
		{"then the most free memory", "roomy", []Machine{m("full", 0, 1, 4, 10), m("roomy", 0, 2, 8, 80)}},
		{"the first of equals", "first", []Machine{m("first", 0, 1, 4, 50), m("second", 0, 1, 4, 50)}},
		{"only one that can take a worker", "last", []Machine{rexDown, unmeasured, stopped, m("last", 7, 90, 1, 0)}},
	} {
		if got, err := Pick(tt.of); err != nil || got.Name != tt.want {
			t.Errorf("%s: %q, %v", tt.name, got.Name, err)
		}
	}

	_, err := Pick([]Machine{
		{Name: "a", State: "stopped", Wake: "cloud up a"},
		{Name: "b", State: "released"},
		{Name: "p", State: failed, Errors: []string{"list: not logged in"}},
		rexDown,
	})
	want := "no machine can take a worker\n  a: stopped; wake it with `cloud up a`\n  b: released\n  p: list: not logged in\n  rexdown: no Rex"
	if err == nil || err.Error() != want {
		t.Errorf("none fit: %v", err)
	}
	if _, err := Pick(nil); err == nil {
		t.Error("picked from no machines")
	}
}

func TestWrite(t *testing.T) {
	ms := []Machine{
		{Name: "devbox", Source: "static", State: running, SSH: "devbox", Rex: "devbox", Agents: &Agents{Total: 3}, Version: "1.2.0",
			Load: &Load{OS: "linux", CPUs: 8, Load1: 2.1, MemUsed: 12 << 30, MemTotal: 32 << 30}, Settings: defaults},
		{Name: "cloud-a", Source: "cloud", State: running, SSH: "cloud-a", Rex: "cloud-a", Version: "1.1.0", Errors: []string{"no Rex", "upgrade cairn on cloud-a"}},
		{Name: "cloud-b", Source: "cloud", State: "stopped", Wake: "cloud up b"},
	}
	var table strings.Builder
	if err := Write(&table, ms, "1.2.0"); err != nil {
		t.Fatal(err)
	}
	want := `NAME     SOURCE  STATE    REX   CPU  LOAD1  MEMORY      AGENTS  BUSY  VERSION
devbox   static  running  ok    8    2.10   12.0/32.0G  3       0     1.2.0
cloud-a  cloud   running  down  -    -      -           -       -     1.1.0
cloud-b  cloud   stopped  -     -    -      -           -       -     -

cloud-a: no Rex
cloud-a: upgrade cairn on cloud-a
cloud-a: runs cairn 1.1.0, this cairn 1.2.0
`
	if table.String() != want {
		t.Errorf("table:\n%s", table.String())
	}

	Compare(ms, "1.2.0")
	out, err := json.Marshal(ms)
	if err != nil {
		t.Fatal(err)
	}
	want = `[{"name":"devbox","source":"static","state":"running","ssh":"devbox","rex":"devbox","load":{"os":"linux","cpus":8,"load1":2.1,"mem_used":12884901888,"mem_total":34359738368},"agents":{"total":3,"busy":0},"version":"1.2.0"},` +
		`{"name":"cloud-a","source":"cloud","state":"running","ssh":"cloud-a","rex":"cloud-a","version":"1.1.0","version_differs":true,"errors":["no Rex","upgrade cairn on cloud-a"]},` +
		`{"name":"cloud-b","source":"cloud","state":"stopped","wake":"cloud up b"}]`
	if string(out) != want {
		t.Errorf("json: %s", out)
	}
}

func TestPickProtocol(t *testing.T) {
	log := fakeSSH(t, map[string]string{
		"old version":  `echo '{"protocol":1}'`,
		"bare version": `exit 127`,
		"good version": versionOK,
	})
	m := func(name string, load1 float64) Machine {
		return Machine{Name: name, SSH: name, State: running, Agents: &Agents{}, Load: &Load{CPUs: 1, Load1: load1}, Settings: defaults}
	}
	ms := []Machine{m("good", 3), m("bare", 2), m("old", 1)}
	if got, err := Pick(ms); err != nil || got.Name != "good" {
		t.Errorf("picked %q, %v", got.Name, err)
	}
	var asked []string
	for _, line := range log() {
		asked = append(asked, strings.Fields(line)[4])
	}
	if !slices.Equal(asked, []string{"old", "bare", "good"}) {
		t.Errorf("asked %q", asked)
	}
	if ms[2].Agents == nil || len(ms[2].Errors) > 0 {
		t.Errorf("changed the machines it was given: %+v", ms[2])
	}

	_, err := Pick(ms[1:])
	want := "no machine can take a worker\n  bare: no cairn on bare: install it, or set `cairn` to its path in config.toml\n  old: upgrade cairn on old: it speaks protocol 1, this cairn 4"
	if err == nil || err.Error() != want {
		t.Errorf("none ready: %v", err)
	}
}

func TestFind(t *testing.T) {
	ms := []Machine{
		{Name: "p", State: failed, Errors: []string{"list: not logged in"}},
		{Name: "up", State: running},
		{Name: "asleep", State: "stopped", Wake: "cloud up asleep"},
		{Name: "gone", State: "released"},
	}
	if m, err := Find(ms, "up"); err != nil || m.Name != "up" {
		t.Errorf("up: %+v, %v", m, err)
	}
	for name, want := range map[string]string{
		"asleep": "asleep is stopped; wake it with `cloud up asleep`",
		"gone":   "gone is released",
		"p":      "no machine \"p\" in config.toml\n  p: list: not logged in",
		"nope":   "no machine \"nope\" in config.toml\n  p: list: not logged in",
	} {
		if _, err := Find(ms, name); err == nil || err.Error() != want {
			t.Errorf("%s: %v", name, err)
		}
	}
}
