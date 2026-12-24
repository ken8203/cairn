package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAsk(t *testing.T) {
	app := testApp(t, nil)
	// No ps, so no terminal is found and none is written to.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	if _, err := output(t, app, "ask", "merge?"); err == nil || !strings.Contains(err.Error(), "this session has no trail") {
		t.Fatalf("without a trail: %v", err)
	}
	if err := app.Sessions.Bind("s1", "t"); err != nil {
		t.Fatal(err)
	}
	const usage = `usage: cairn ask [--done] "<question>"`
	for _, args := range [][]string{{"ask"}, {"ask", " \n\x07"}, {"ask", "--done"}, {"ask", "--help"}, {"ask", "merge?", "--done"}} {
		if _, err := output(t, app, args...); err == nil || err.Error() != usage {
			t.Errorf("%q: %v", args, err)
		}
	}
	for range 2 {
		if out, err := output(t, app, "ask", "may I\nmerge acme/web#45?"); err != nil || out != "" {
			t.Fatalf("ask: %q, %v", out, err)
		}
	}
	if got := readTrail(t, app, "t"); strings.Count(got, " may I merge acme/web#45?\n") != 1 {
		t.Errorf("trail:\n%s", got)
	}
	if out, err := output(t, app, "ask", "--done", "merge"); err != nil || out != "closed: may I merge acme/web#45?\n" {
		t.Errorf("done: %q, %v", out, err)
	}
	if got := readTrail(t, app, "t"); strings.Contains(got, "Needs you") || !strings.Contains(got, " asked: may I merge acme/web#45?\n") {
		t.Errorf("trail:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(app.Sessions.Dir, "cache", "asks", "t.json")); !os.IsNotExist(err) {
		t.Errorf("remembered an asker without a terminal: %v", err)
	}
}
