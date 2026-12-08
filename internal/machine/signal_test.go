package machine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSignalRecord(t *testing.T) {
	// The bytes outpost's `signal done|partial|blocked` script wrote, which `cairn wait` reads.
	for outcome, want := range map[string]string{
		"done":    "\x1b]7501;state=done:app=delegate:id=task:title=ZG9uZQ==:msg=aGk6IM6xCmI=\x1b\\",
		"partial": "\x1b]7501;state=done:app=delegate:id=task:title=cGFydGlhbA==:msg=aGk6IM6xCmI=\x1b\\",
		"blocked": "\x1b]7501;state=blocked:kind=question:app=delegate:id=task:title=YmxvY2tlZA==:msg=aGk6IM6xCmI=\x1b\\",
	} {
		if got, err := signalRecord(outcome, "hi: α\nb"); err != nil || got != want {
			t.Errorf("%s = %q, %v", outcome, got, err)
		}
	}
	for _, bad := range [][2]string{{"finished", "x"}, {"done", ""}} {
		if err := Signal(bad[0], bad[1]); err != ErrSignalUsage {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestTerminalAbove(t *testing.T) {
	const linux = "    1     0 ?\n  100     1 ?\n  200   100 pts/3\n  300   200 ?\n  400   300 ?\n  500     1 ?\n"
	const macos = "    1     0 ??\n  200     1 ttys004\n  300   200 ??\n"
	for _, tt := range []struct {
		table string
		pid   int
		want  string
	}{
		{linux, 400, "pts/3"},
		{linux, 200, "pts/3"},
		{linux, 500, ""},
		{linux, 999, ""},
		{macos, 300, "ttys004"},
		{"  7 7 ?\n", 7, ""},
	} {
		if got := terminalAbove(tt.table, tt.pid); got != tt.want {
			t.Errorf("terminalAbove(%d) = %q, want %q", tt.pid, got, tt.want)
		}
	}
}

// The fake ps names a file as the terminal, as "/dev/.." + its path.
func TestWriteTerminal(t *testing.T) {
	dir := t.TempDir()
	tty := filepath.Join(dir, "tty")
	ps := "#!/bin/sh\necho '4242 1 .." + tty + "'\necho '4243 1 ?'\n"
	for name, content := range map[string]string{"ps": ps, "tty": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")

	if err := op("clear", signalled{4242}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(tty); string(b) != "\x1b]7501;state=clear:app=delegate:id=task\x1b\\" {
		t.Errorf("cleared with %q", b)
	}
	if err := op("clear", signalled{4243}, &struct{}{}); err == nil || !strings.Contains(err.Error(), "no terminal above process 4243") {
		t.Errorf("no terminal: %v", err)
	}
}
