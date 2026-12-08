package machine

import (
	"runtime"
	"testing"
)

func TestMeasure(t *testing.T) {
	l, err := measure()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip(err)
	}
	if err != nil || l.OS != runtime.GOOS || l.CPUs < 1 || l.Load1 < 0 || l.MemUsed == 0 || l.MemUsed >= l.MemTotal {
		t.Errorf("measure = %+v, %v", l, err)
	}
}

func TestParseProc(t *testing.T) {
	const meminfo = `MemTotal:       32865120 kB
MemFree:         7530284 kB
MemAvailable:   18766148 kB
HugePages_Total:       0
`
	var l Load
	if err := l.parseProc("2.15 1.90 1.50 3/1363 86113\n", meminfo); err != nil || l != (Load{Load1: 2.15, MemTotal: 32865120 * 1024, MemUsed: (32865120 - 18766148) * 1024}) {
		t.Errorf("%+v, %v", l, err)
	}
	for _, bad := range [][2]string{{"", meminfo}, {"1.0 1.0 1.0", "MemTotal: 1 kB\n"}} {
		if err := new(Load).parseProc(bad[0], bad[1]); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestParseDarwin(t *testing.T) {
	const sysctl = "34359738368\n{ 2.10 2.34 2.50 }\n"
	const vmStat = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                5110.
Pages active:                            379880.
Pages wired down:                        138553.
Pages purgeable:                           5465.
"Translation faults":                 512399853.
File-backed pages:                       223929.
Anonymous pages:                         534957.
Pages stored in compressor:             1066024.
Pages occupied by compressor:             96405.
`
	var l Load
	want := Load{Load1: 2.10, MemTotal: 34359738368, MemUsed: (534957 - 5465 + 138553 + 96405) * 16384}
	if err := l.parseDarwin(sysctl, vmStat); err != nil || l != want {
		t.Errorf("%+v, %v", l, err)
	}
	for _, bad := range [][2]string{
		{"34359738368\n", vmStat},
		{sysctl, "Pages free: 1.\n"},
		{sysctl, "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 1.\n"},
	} {
		if err := new(Load).parseDarwin(bad[0], bad[1]); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}
