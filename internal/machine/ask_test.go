package machine

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ken8203/cairn/internal/trail"
)

// fakeTerminal has a fake ps put this test's parent on a terminal that is a file.
func fakeTerminal(t *testing.T) (written func() string, started func(string)) {
	t.Helper()
	dir := t.TempDir()
	tty, start := filepath.Join(dir, "tty"), filepath.Join(dir, "start")
	ps := fmt.Sprintf(`#!/bin/sh
case "$*" in
*lstart*) [ "$LC_ALL $TZ $4" = "C UTC %d" ] && cat %s ;;
*) echo '%[1]d 1 ..%[3]s' ;;
esac
`, os.Getppid(), start, tty)
	for name, content := range map[string]string{"ps": ps, "tty": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	written = func() string {
		b, _ := os.ReadFile(tty)
		os.WriteFile(tty, nil, 0o644)
		return string(b)
	}
	started = func(at string) {
		if err := os.WriteFile(start, []byte(at+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	started("Thu Dec  3 10:00:00 2026")
	return written, started
}

func TestAsks(t *testing.T) {
	written, started := fakeTerminal(t)
	a := Asks{Dir: filepath.Join(t.TempDir(), "asks")}
	const id = ":app=cairn:id=ask/12bff75d"
	show := func() {
		t.Helper()
		if err := a.Show("t", "merge?"); err != nil {
			t.Fatal(err)
		}
		if got, want := written(), "\x1b]7501;state=blocked:kind=question"+id+":title=Y2Fpcm4=:msg=bWVyZ2U/\x1b\\"; got != want {
			t.Fatalf("wrote %q, want %q", got, want)
		}
	}
	open := []trail.Question{{Text: "merge?"}}
	clears := func(want string) {
		t.Helper()
		if err := a.Clear("t", func() []trail.Question { return open }); err != nil {
			t.Fatal(err)
		}
		if got := written(); got != want {
			t.Errorf("wrote %q, want %q", got, want)
		}
	}
	file := filepath.Join(a.Dir, "t.json")
	forgotten := func() {
		t.Helper()
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("asks file: %v", err)
		}
	}
	cleared := "\x1b]7501;state=clear" + id + "\x1b\\"

	show()
	clears("")
	open = nil
	started("")
	clears("")
	started("Thu Dec  3 10:00:01 2026")
	clears(cleared)
	forgotten()
	clears("")

	show()
	started("Thu Dec  3 11:30:00 2026")
	clears("")
	forgotten()

	// Above any pid_max.
	if err := os.WriteFile(file, []byte(`{"ask/12bff75d":{"pid":1073741824,"started":"2026-12-03T10:00:00Z"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	clears("")
	forgotten()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	if err := a.Show("t", "merge?"); err != nil {
		t.Errorf("no ps: %v", err)
	}
	forgotten()
}

func TestTerminalHolder(t *testing.T) {
	const table = "  100     1 pts/9\n  200   100 ?\n  300   200 pts/3\n  400   300 pts/3\n  500   400 ?\n  600   500 ?\n  700     1 ?\n"
	for pid, want := range map[int]int{600: 300, 400: 300, 300: 300, 200: 100, 700: 0, 999: 0} {
		if got, found := terminalHolder(table, pid); got.pid != want || found != (want != 0) {
			t.Errorf("terminalHolder(%d) = %+v, want %d", pid, got, want)
		}
	}
}

func TestWorkersRecord(t *testing.T) {
	if got := WorkersRecord("", ""); got != "\x1b]7501;state=clear:app=cairn:id=workers\x1b\\" {
		t.Errorf("clear = %q", got)
	}
	got := WorkersRecord("auth", "a"+strings.Repeat("é", 2000))
	head, msg, _ := strings.Cut(got, ":msg=")
	if head != "\x1b]7501;state=blocked:kind=auth:app=cairn:id=workers:title=Y2Fpcm4=" {
		t.Errorf("record = %q", head)
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(msg, "\x1b\\"))
	if err != nil || len(b) != maxMessage-1 || !utf8.Valid(b) {
		t.Errorf("message of %d bytes, %v", len(b), err)
	}
}
