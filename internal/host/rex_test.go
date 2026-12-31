package host

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRexBin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("REX_BIN_DIR", dir)
	if got, want := rexBin(), filepath.Join(dir, "rex"); got != want {
		t.Errorf("rexBin() off PATH = %q, want %q", got, want)
	}
	t.Setenv("REX_BIN_DIR", "")
	if got := rexBin(); got != "rex" {
		t.Errorf("rexBin() without REX_BIN_DIR = %q, want rex", got)
	}
	onPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(onPath, "rex"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", onPath)
	if got, want := rexBin(), filepath.Join(onPath, "rex"); got != want {
		t.Errorf("rexBin() on PATH = %q, want %q", got, want)
	}
}

func TestRexTab(t *testing.T) {
	for window, want := range map[string]string{
		"Window 0c450b66": "",
		"checkout v2":     "checkout v2",
		"delegate":        "",
		"delegate-2":      "",
	} {
		clearEnv(t)
		t.Setenv("REX_BLOCK", "block:b1")
		_, log := fakeCLIs(t, map[string]string{"rex": `case "$1" in
block) echo '{"block":{"block_id":"block:b1","window_id":"window:01a1-af47-e30c450b66"}}' ;;
window) echo '{"label":"` + window + `"}' ;;
esac`})
		if got := Tab(); got != want {
			t.Errorf("window %q: Tab = %q, want %q", window, got, want)
		}
		wantLog(t, log(), "rex block inspect block:b1 --json", "rex window inspect window:01a1-af47-e30c450b66 --json")
	}
}

func TestRexPanel(t *testing.T) {
	clearEnv(t)
	t.Setenv("REX_BLOCK", "block:b1")
	dir, log := fakeCLIs(t, map[string]string{"rex": "cat > stdin"})
	if err := Panel(cairn, "/h", "", "", "", true); err != nil {
		t.Fatal(err)
	}
	wantLog(t, log(), "rex do - -b block:b1")
	want := rexPanelLua + `return toggle(rex.json.decode([==[{"block":"block:b1","command":["/opt/my bin/cairn","watch","rex-b1"],"close":true,"name":"cairn","label":"cairn","prefix":"cairn · ","mode_file":"/h/rex-panel"}]==]))` + "\n"
	if b, _ := os.ReadFile(filepath.Join(dir, "stdin")); string(b) != want {
		t.Errorf("rex read %q", b)
	}

	dir, _ = fakeCLIs(t, map[string]string{"rex": "cat > stdin"})
	if err := Panel(cairn, "/h", "", "/w/my repo", "checkout-v2", false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "stdin")); !strings.Contains(string(b), `"command":["/opt/my bin/cairn","watch","rex-b1","--dir","/w/my repo"],"close":false,"name":"cairn · checkout-v2"`) {
		t.Errorf("rex read %q", b)
	}
}

// Rex leaves these out of an init.lua action, though a rex do script has them.
func TestRexPanelLuaRunsInAction(t *testing.T) {
	for _, name := range []string{"rex.sleep", "rex.wait", "rex.after", "rex.every", "rex.stop"} {
		if strings.Contains(rexPanelLua, name+"(") {
			t.Errorf("rex.lua calls %s, which an init.lua action lacks", name)
		}
	}
}

func TestRexNamePanel(t *testing.T) {
	for label, want := range map[string][]string{
		"cairn":                   {"rex block inspect block:b1 --json", "rex block rename block:b1 cairn · checkout-v2 3/8"},
		"cairn · checkout-v2 2/8": {"rex block inspect block:b1 --json", "rex block rename block:b1 cairn · checkout-v2 3/8"},
		"cairn · checkout-v2 3/8": {"rex block inspect block:b1 --json"},
		"logs":                    {"rex block inspect block:b1 --json"},
	} {
		clearEnv(t)
		t.Setenv("REX_BLOCK", "block:b1")
		_, log := fakeCLIs(t, map[string]string{"rex": `[ "$2" = inspect ] && echo '{"block":{"label":"` + label + `"}}'; true`})
		NamePanel("checkout-v2 3/8")
		t.Run(label, func(t *testing.T) { wantLog(t, log(), want...) })
	}
	clearEnv(t)
	NamePanel("checkout-v2 3/8")
}

func TestRexPanelLua(t *testing.T) {
	clearEnv(t)
	t.Setenv("REX_BLOCK", "block:b1")
	got, err := RexPanelLua(cairn, "/h", "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, rexPanelLua) || !strings.Contains(got, `"block":"block:b1"`) {
		t.Errorf("RexPanelLua = %q", got)
	}
	if got2, _ := RexPanelLua(cairn, "/h", "rex-b1", "", "", false); got2 != got {
		t.Errorf("RexPanelLua for the named block = %q, want %q", got2, got)
	}
	if _, err := RexPanelLua(cairn, "/h", "hc-t3."+hcScope, "", "", false); err == nil {
		t.Error("RexPanelLua for a Herdr.app terminal succeeded")
	}
	clearEnv(t)
	if _, err := RexPanelLua(cairn, "/h", "", "", "", false); err == nil {
		t.Error("RexPanelLua outside Rex succeeded")
	}
}

func TestRexDir(t *testing.T) {
	clearEnv(t)
	t.Setenv("REX_SESSION", "session:s1")
	_, log := fakeCLIs(t, map[string]string{"rex": `case "$*" in
*block:b1*) echo '{"child":{"pid":1},"foreground":{"pid":9,"cwd":"/w/api"}}' ;;
*) echo 'Error: block target not found' >&2; exit 1 ;;
esac`})
	for block, want := range map[string]string{"rex-b1": "/w/api", "rex-gone": ""} {
		if got := Dir(block); got != want {
			t.Errorf("Dir(%q) = %q, want %q", block, got, want)
		}
	}
	if !slices.Contains(log(), "rex block call -s session:s1 -b block:b1 process {}") {
		t.Errorf("ran %q", log())
	}
	if Dir("hc-t3."+hcScope) != "" {
		t.Error("Herdr.app terminal has a folder")
	}
}

func TestRexHolds(t *testing.T) {
	clearEnv(t)
	t.Setenv("REX_SESSION", "session:s1")
	_, log := fakeCLIs(t, map[string]string{"rex": `case "$*" in
*block:mine*) echo "{\"child\":{\"pid\":1},\"foreground\":{\"pid\":$PPID}}" ;;
*block:other*) echo '{"child":{"pid":1},"ancestors":[{"pid":'$PPID'}],"foreground":{"pid":9}}' ;;
*) echo 'Error: block target not found' >&2; exit 1 ;;
esac`})
	for block, want := range map[string]bool{"rex-mine": true, "rex-other": false, "rex-gone": false} {
		if got := Holds(block); got != want {
			t.Errorf("Holds(%q) = %v, want %v", block, got, want)
		}
	}
	if !slices.Contains(log(), "rex block call -s session:s1 -b block:mine process {}") {
		t.Errorf("ran %q", log())
	}
	if !Holds("hc-t3." + hcScope) {
		t.Error("Herdr.app terminal not trusted")
	}
}
