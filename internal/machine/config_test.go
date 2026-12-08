package machine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSettingsPrecedence(t *testing.T) {
	c := config(t, `
[agents.claude]
args = ["--model", "{model}"]

[dispatch]
root = "~/work"
wrap = ["nice"]
logins = [".config/gh/hosts.yml"]
cairn = "/usr/local/bin/cairn"

[[machines]]
name = "plain"

[[machines]]
name = "own"
root = "/srv/code"
wrap = []
cairn = "~/bin/cairn"

[[pools]]
name = "cloud"
wrap = ["cap", "--"]
logins = []
list = """echo '[
  {"name":"inherits","state":"stopped"},
  {"name":"overreaches","state":"stopped","root":"/data","wrap":["other"],"logins":[".ssh"],"cairn":"/tmp/cairn"}]'"""
`)
	if got := c.Agents["claude"].Args; !reflect.DeepEqual(got, []string{"--model", "{model}"}) {
		t.Errorf("agent args = %q", got)
	}
	ms := c.List()
	logins := []string{".config/gh/hosts.yml"}
	pooled := Settings{Root: "~/work", Wrap: []string{"cap", "--"}, Logins: []string{}, Cairn: "/usr/local/bin/cairn"}
	for name, want := range map[string]Settings{
		"plain":       {Root: "~/work", Wrap: []string{"nice"}, Logins: logins, Cairn: "/usr/local/bin/cairn"},
		"own":         {Root: "/srv/code", Wrap: []string{}, Logins: logins, Cairn: "~/bin/cairn"},
		"inherits":    pooled,
		"overreaches": pooled,
	} {
		if got := named(t, ms, name).Settings; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %#v", name, got)
		}
	}

	bare := config(t, "[[machines]]\nname = \"bare\"").List()
	if got := bare[0]; got.Root != "~/code" || got.Cairn != "cairn" || len(got.Wrap) > 0 || len(got.Logins) > 0 || got.SSH != "bare" || got.Rex != "bare" {
		t.Errorf("defaults: %+v", got)
	}
}

func TestReadConfig(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.toml")
	if c, err := ReadConfig(file); err != nil || !reflect.DeepEqual(c, Config{}) {
		t.Errorf("no file: %+v, %v", c, err)
	}
	for toml, why := range map[string]string{
		"[[machines]]\nname =":                                                         "toml:",
		"[[machine]]\nname = \"a\"":                                                    "unknown key machine",
		"[[machines]]\nname = \"a\"\nwarp = []":                                        "unknown key machines.warp",
		"[[machines]]\nssh = \"a\"":                                                    `[[machines]]: invalid name ""`,
		"[[machines]]\nname = \"a b\"":                                                 `[[machines]]: invalid name "a b"`,
		"[[machines]]\nname = \"a\"\n[[machines]]\nname = \"a\"":                       "[[machines]]: a is named twice",
		"[[machines]]\nname = \"a\"\nssh = \"-v\"":                                     `[[machines]]: a: invalid ssh destination "-v"`,
		"[[machines]]\nname = \"a\"\nssh = \"a ls\"":                                   `[[machines]]: a: invalid ssh destination "a ls"`,
		"[[pools]]\nlist = \"x\"":                                                      `[[pools]]: invalid name ""`,
		"[[pools]]\nname = \"p\"":                                                      "[[pools]]: p has no list command",
		"[[pools]]\nname = \"static\"\nlist = \"x\"":                                   "[[pools]]: the name static is taken by [[machines]]",
		"[[machines]]\nname = \"p\"\n[[pools]]\nname = \"p\"":                          "[[pools]]: p is named twice",
		"[[pools]]\nname = \"p\"\nlist = \"x\"\n[[pools]]\nname = \"p\"\nlist = \"x\"": "[[pools]]: p is named twice",
		"[dispatch]\nprompt = \"Do it.\"":                                              "[dispatch]: prompt has no {brief}",
	} {
		if err := os.WriteFile(file, []byte(toml), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(file); err == nil || !strings.HasPrefix(err.Error(), file+": "+why) {
			t.Errorf("%q: %v, want %s", toml, err, why)
		}
	}
}
