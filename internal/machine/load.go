package machine

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// Load is how busy a machine is, memory in bytes. `cairn __machine load` prints it, and
// a pool's list command may report it in the same shape.
type Load struct {
	OS       string  `json:"os,omitempty"`
	CPUs     int     `json:"cpus"`
	Load1    float64 `json:"load1"`
	MemUsed  uint64  `json:"mem_used"`
	MemTotal uint64  `json:"mem_total"`
}

func (l Load) perCPU() float64 { return l.Load1 / float64(l.CPUs) }

func (l Load) free() uint64 { return l.MemTotal - min(l.MemUsed, l.MemTotal) }

func measure() (Load, error) {
	l := Load{OS: runtime.GOOS, CPUs: runtime.NumCPU()}
	var err error
	switch runtime.GOOS {
	case "linux":
		err = l.readProc()
	case "darwin":
		err = l.readDarwin()
	default:
		err = fmt.Errorf("can't measure load on %s", runtime.GOOS)
	}
	return l, err
}

func (l *Load) readProc() error {
	loadavg, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return err
	}
	meminfo, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return err
	}
	return l.parseProc(string(loadavg), string(meminfo))
}

func (l *Load) parseProc(loadavg, meminfo string) error {
	first, _, _ := strings.Cut(loadavg, " ")
	var err error
	if l.Load1, err = strconv.ParseFloat(first, 64); err != nil {
		return fmt.Errorf("/proc/loadavg: %q", loadavg)
	}
	kB := fields(meminfo)
	if err := require("/proc/meminfo", kB, "MemTotal", "MemAvailable"); err != nil {
		return err
	}
	total := kB["MemTotal"]
	l.MemTotal, l.MemUsed = total*1024, (total-min(kB["MemAvailable"], total))*1024
	return nil
}

func (l *Load) readDarwin() error {
	sysctl, err := exec.Command("sysctl", "-n", "hw.memsize", "vm.loadavg").Output()
	if err != nil {
		return fmt.Errorf("sysctl: %w", err)
	}
	vmStat, err := exec.Command("vm_stat").Output()
	if err != nil {
		return fmt.Errorf("vm_stat: %w", err)
	}
	return l.parseDarwin(string(sysctl), string(vmStat))
}

// parseDarwin counts memory used as Activity Monitor does: app memory (anonymous less
// purgeable pages), wired and compressed. vm.loadavg reads like `{ 2.10 2.34 2.50 }`.
func (l *Load) parseDarwin(sysctl, vmStat string) error {
	f := strings.Fields(sysctl)
	if len(f) < 3 {
		return fmt.Errorf("sysctl: %q", sysctl)
	}
	var err error
	if l.MemTotal, err = strconv.ParseUint(f[0], 10, 64); err != nil {
		return fmt.Errorf("sysctl hw.memsize: %q", f[0])
	}
	if l.Load1, err = strconv.ParseFloat(f[2], 64); err != nil {
		return fmt.Errorf("sysctl vm.loadavg: %q", sysctl)
	}
	var pageSize uint64
	header, _, _ := strings.Cut(vmStat, "\n")
	_, size, _ := strings.Cut(header, "page size of ")
	if _, err := fmt.Sscan(size, &pageSize); err != nil {
		return fmt.Errorf("vm_stat: no page size in %q", header)
	}
	pages := fields(vmStat)
	if err := require("vm_stat", pages, "Anonymous pages", "Pages purgeable", "Pages wired down", "Pages occupied by compressor"); err != nil {
		return err
	}
	app := pages["Anonymous pages"] - min(pages["Pages purgeable"], pages["Anonymous pages"])
	l.MemUsed = (app + pages["Pages wired down"] + pages["Pages occupied by compressor"]) * pageSize
	return nil
}

func require(source string, got map[string]uint64, names ...string) error {
	for _, name := range names {
		if _, ok := got[name]; !ok {
			return fmt.Errorf("%s: no %s", source, name)
		}
	}
	return nil
}

// fields reads `Name: 123 kB` and `Name: 123.` lines, as /proc/meminfo and vm_stat print.
func fields(s string) map[string]uint64 {
	out := map[string]uint64{}
	for line := range strings.Lines(s) {
		name, rest, _ := strings.Cut(line, ":")
		var n uint64
		if _, err := fmt.Sscan(rest, &n); err == nil {
			out[name] = n
		}
	}
	return out
}
