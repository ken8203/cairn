package main

import (
	json "encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMachinesWithoutConfig(t *testing.T) {
	app := testApp(t, nil)
	file := filepath.Join(app.Sessions.Dir, "config.toml")
	if out, err := output(t, app, "machines"); err != nil || !strings.HasPrefix(out, "no machines configured; add one to "+file+":") || !strings.Contains(out, "[[machines]]") {
		t.Errorf("machines = %q, %v", out, err)
	}
	if out, err := output(t, app, "machines", "--json"); err != nil || out != "[]\n" {
		t.Errorf("--json = %q, %v", out, err)
	}
	if _, err := output(t, app, "machines", "--all"); err == nil {
		t.Error("took an unknown flag")
	}

	if err := os.MkdirAll(app.Sessions.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("[[machines]]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := output(t, app, "machines"); err == nil || !strings.Contains(err.Error(), `invalid name ""`) {
		t.Errorf("a broken config: %v", err)
	}
}

// The fake ssh hands the command to a local shell, so the coordinator's cairn and the
// machine's talk to each other for real. It can't reach "away".
func TestMachines(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	fakeCairn := func(version string) string {
		return "#!/bin/sh\ncase $2 in\nversion) echo '" + version + "' ;;\nload) echo '{\"cpus\":1,\"load1\":0,\"mem_used\":1,\"mem_total\":2}' ;;\nesac\n"
	}
	config := "[[machines]]\nname = \"devbox\"\ncairn = \"" + bin + "\"\n"
	for _, name := range []string{"other", "older", "away"} {
		config += "[[machines]]\nname = \"" + name + "\"\ncairn = \"" + filepath.Join(dir, name) + "\"\n"
	}
	for name, content := range map[string]string{
		"ssh":   "#!/bin/sh\n[ \"$5\" = away ] && exit 255\nshift 6\nexec sh -c \"$*\"\n",
		"other": fakeCairn(`{"protocol":4,"version":"0.0.1"}`),
		"older": fakeCairn(`{"protocol":4}`),
		"rex": `#!/bin/sh
cat > /dev/null
echo '{"sessions":{"w":{"blocks":[{"running":true,"records":[{"state":"working","updated_at":"2026-12-01T10:00:00Z"}]}]}}}'
`,
		"home/config.toml": config,
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin:/usr/sbin", "HOME=" + dir, "CAIRN_HOME=" + home}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cairn %q: %v, %s", args, err, out)
		}
		return string(out)
	}

	own := strings.TrimSpace(run("version"))
	table := run("machines")
	lines := strings.Split(table, "\n")
	rows := map[string][]string{}
	for _, line := range lines[1:5] {
		f := strings.Fields(line)
		rows[f[0]] = f
	}
	if got := rows["devbox"]; strings.Join(got[:4], " ") != "devbox static running ok" || strings.Join(got[len(got)-3:], " ") != "1 1 "+own {
		t.Errorf("devbox = %q", got)
	}
	for name, want := range map[string]string{"other": "0.0.1", "older": "-", "away": "-"} {
		if got := rows[name]; got[len(got)-1] != want {
			t.Errorf("%s = %q, want version %s", name, got, want)
		}
	}
	if !strings.Contains(table, "\nother: runs cairn 0.0.1, this cairn "+own+"\n") || strings.Count(table, "runs cairn") != 1 {
		t.Errorf("machines = %s", table)
	}

	var listed []map[string]any
	out := run("machines", "--json")
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed) != 4 {
		t.Fatalf("--json = %s, %v", out, err)
	}
	for i, want := range []struct{ version, differs any }{{own, nil}, {"0.0.1", true}, {nil, nil}, {nil, nil}} {
		if m := listed[i]; m["version"] != want.version || m["version_differs"] != want.differs {
			t.Errorf("--json %s: version %v, differs %v", m["name"], m["version"], m["version_differs"])
		}
	}
	if !strings.Contains(out, `"agents":{"total":1,"busy":1}`) || !strings.Contains(out, `"load":{"os":"`) {
		t.Errorf("--json = %s", out)
	}
	if got := run("__machine", "version"); got != "{\"protocol\":4,\"version\":\""+own+"\"}\n" {
		t.Errorf("version = %q", got)
	}
}
