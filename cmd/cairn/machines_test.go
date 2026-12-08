package main

import (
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
// machine's talk to each other for real.
func TestMachines(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	for name, content := range map[string]string{
		"ssh": "#!/bin/sh\nshift 6\nexec sh -c \"$*\"\n",
		"rex": `#!/bin/sh
cat > /dev/null
echo '{"sessions":{"w":{"blocks":[{"running":true,"records":[{"state":"working","updated_at":"2026-12-01T10:00:00Z"}]}]}}}'
`,
		"home/config.toml": "[[machines]]\nname = \"devbox\"\ncairn = \"" + bin + "\"\n",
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

	lines := strings.Split(run("machines"), "\n")
	if len(lines) != 3 || strings.Join(strings.Fields(lines[1])[:4], " ") != "devbox static running ok" || !strings.HasSuffix(strings.Join(strings.Fields(lines[1]), " "), "G 1 1") {
		t.Errorf("machines = %q", lines)
	}
	if got := run("machines", "--json"); !strings.Contains(got, `"agents":{"total":1,"busy":1}}]`) || !strings.Contains(got, `"load":{"os":"`) {
		t.Errorf("--json = %s", got)
	}
	if got := run("__machine", "version"); got != "{\"protocol\":2}\n" {
		t.Errorf("version = %q", got)
	}
}
