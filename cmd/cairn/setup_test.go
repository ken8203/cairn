package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMachinesSetup(t *testing.T) {
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(dir, name) }
	write := func(name, content string, mode fs.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at(name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(name), []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(at(name), mode); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		b, _ := os.ReadFile(at(name))
		return string(b)
	}
	link := func(target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at(name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at(name)); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if err := os.RemoveAll(at(name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tool := range []string{"sh", "git", "nice", "env"} {
		found, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		link(found, "tools/"+tool)
	}
	link(at("tools/sh"), "profile/sh")
	link(at("tools/nice"), "profile/nice")
	write("bin/ssh", `#!/bin/sh
while [ "$1" = -o ]; do shift 2; done
home=`+dir+`/$1
shift
[ "$1" != -- ] || shift
case "$*" in *"__machine survey")
	if [ -f `+at("lie")+` ]; then cat > /dev/null; cat `+at("lie")+`; exit; fi ;;
esac
case "$*" in *"__machine pack")
	if [ -f `+at("lingering")+` ]; then /bin/sleep 2 </dev/null >/dev/null & fi ;;
esac
exec env -i HOME="$home" SHELL="$home/shell" PATH="$home/sshbin:`+at("tools")+`" sh -c "$*"
`, 0o755)
	write("bin/rex", `#!/bin/sh
cat > /dev/null
[ ! -f `+at("rex-down")+` ] || { echo 'cannot reach the server' >&2; exit 1; }
echo '{"sessions":{}}'
`, 0o755)
	write("gh", `#!/bin/sh
echo "$3" >> `+at("gh.log")+`
[ -f "$HOME/.config/gh/hosts.yml" ] || { echo 'gh: not logged in' >&2; exit 1; }
exec git clone -q "`+at("origins")+`/$3.git" "$4"
`, 0o755)
	write("old-cairn", "#!/bin/sh\necho '{\"protocol\":3}'\n", 0o755)
	login := "#!/bin/sh\necho 'from the profile'\necho \"$PATH\" > \"$HOME/started-with\"\nPATH=\"$HOME/agentbin:" + at("profile") + "\" exec sh -c \"$3\"\n"
	write("a/shell", login, 0o755)
	write("b/shell", login, 0o755)
	link(bin, "b/agentbin/cairn")
	link(at("gh"), "b/agentbin/gh")
	link(at("tools/git"), "b/agentbin/git")
	link(at("tools/sh"), "b/agentbin/claude")
	link(at("tools/sh"), "b/agentbin/codex")
	link(at("gh"), "b/sshbin/gh")

	env := []string{
		"PATH=" + at("bin") + ":/usr/bin:/bin", "HOME=" + dir, "CAIRN_HOME=" + at("cairn"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
	}
	git := func(in string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", at(in)}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v, %s", args, err, out)
		}
	}
	for _, repo := range []string{"api", "web"} {
		git(".", "init", "-q", "--bare", "-b", "main", "origins/acme/"+repo+".git")
		git(".", "clone", "-q", "origins/acme/"+repo+".git", "a/code/"+repo)
		git("a/code/"+repo, "commit", "-q", "--allow-empty", "-m", "one")
		git("a/code/"+repo, "push", "-q", "origin", "HEAD:main")
	}
	git("a/code/api", "remote", "set-url", "origin", "https://github.com/acme/api.git")
	git("a/code/web", "remote", "set-url", "origin", "git@github.com:acme/web.git")
	git("a/code/api", "worktree", "add", "-q", "../api.task")
	git(".", "init", "-q", "a/code/scratch")
	git(".", "clone", "-q", "origins/acme/web.git", "b/code/web")

	write("a/.config/gh/hosts.yml", "token: a\n", 0o600)
	write("a/.config/gcloud/credentials.db", "db", 0o600)
	write("a/.config/gcloud/configurations/config_default", "[core]\n", 0o644)
	write("a/.config/gcloud/logs/today.log", "noise", 0o644)
	write("a/dotfiles/posthog", "key", 0o640)
	link("dotfiles/posthog", "a/.posthog")
	write("b/.claude.json", `{"numStartups":9007199254740993,"projects":{"/kept":{"history":["cut \ud83d"]}}}`, 0o640)

	const logins = `logins = [".config/gh/hosts.yml", ".config/gcloud/", ".posthog", ".sentryclirc"]`
	configure := func(dispatch, b string) {
		t.Helper()
		write("cairn/config.toml", "[dispatch]\ncairn = \""+bin+"\"\n"+dispatch+"\n[[machines]]\nname = \"a\"\n[[machines]]\nname = \"b\"\n"+b+"\n[[machines]]\nname = \"alias\"\nssh = \"b\"\n", 0o644)
	}
	configure(logins, `wrap = ["nice"]`)
	run := func(args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"machines", "setup"}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	says := func(out string, lines ...string) {
		t.Helper()
		got := strings.Split(out, "\n")
		for _, want := range lines {
			if !slices.ContainsFunc(got, func(l string) bool { return strings.HasPrefix(l, want) }) {
				t.Errorf("no line %q in:\n%s", want, out)
			}
		}
	}

	out, err := run("b", "--from", "a")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	want := `not on a: .sentryclirc
copied .config/gh/hosts.yml
copied .config/gcloud
copied .posthog
cloned api
have web
trusted ~/code and 2 of its clones for Claude Code

ok cairn on b: protocol 4
ok cairn for agents on b: on the PATH an agent gets
ok gh for agents on b: on the PATH an agent gets
ok git for agents on b: on the PATH an agent gets
ok agent claude on b: on the PATH an agent gets
ok agent codex on b: on the PATH an agent gets
ok gh over ssh on b: on the PATH ssh gives a command
ok Rex on b: answers
`
	if out != want {
		t.Errorf("setup said:\n%s\nwant:\n%s", out, want)
	}
	for name, file := range map[string]struct {
		content string
		mode    fs.FileMode
	}{
		"b/.config/gh/hosts.yml":                         {"token: a\n", 0o600},
		"b/.config/gcloud/credentials.db":                {"db", 0o600},
		"b/.config/gcloud/configurations/config_default": {"[core]\n", 0o644},
		"b/.posthog": {"key", 0o640},
	} {
		fi, err := os.Lstat(at(name))
		if err != nil || fi.Mode() != file.mode || read(name) != file.content {
			t.Errorf("%s: %v %q, %v", name, fi, read(name), err)
		}
	}
	if _, err := os.Stat(at("b/.config/gcloud/logs")); err == nil {
		t.Error("copied gcloud's logs")
	}
	if got := read("b/started-with"); got == "" || strings.Contains(got, "sshbin") {
		t.Errorf("the login shell started with ssh's PATH: %q", got)
	}
	if got := read("gh.log"); got != "acme/api\n" {
		t.Errorf("gh cloned %q", got)
	}
	if left, _ := filepath.Glob(at("b/code/.cairn-*")); len(left) > 0 {
		t.Errorf("left %q behind", left)
	}
	trusted := read("b/.claude.json")
	for _, kept := range []string{`"numStartups": 9007199254740993`, `"cut \ud83d"`,
		`"` + at("b/code") + `": {` + "\n      \"hasTrustDialogAccepted\": true",
		`"` + at("b/code/api") + `": {`, `"` + at("b/code/web") + `": {`} {
		if !strings.Contains(trusted, kept) {
			t.Errorf("no %q in %s", kept, trusted)
		}
	}
	if fi, err := os.Stat(at("b/.claude.json")); err != nil || fi.Mode() != 0o640 {
		t.Errorf(".claude.json: %v, %v", fi, err)
	}

	// A child that outlives ssh and holds its stderr leaves the copy a success.
	write("lingering", "", 0o644)
	out, err = run("b", "--from", "a")
	if err != nil {
		t.Fatalf("again: %v\n%s", err, out)
	}
	remove("lingering")
	says(out, "have api", "have web", "copied .config/gh/hosts.yml")
	if read("b/.claude.json") != trusted || read("gh.log") != "acme/api\n" {
		t.Errorf("did it twice: %s, %q", read("b/.claude.json"), read("gh.log"))
	}

	configure(logins+"\n[agents.gemini]", `wrap = ["nice"]`)
	out, err = run("b", "--from", "a")
	if err == nil || strings.Contains(out, "agent claude") || strings.Contains(out, "agent codex") {
		t.Errorf("with a kind of its own: %v\n%s", err, out)
	}
	says(out, "fail agent gemini on b: not on the PATH an agent gets, so a gemini worker can't start; fix: ")
	configure(logins, `wrap = ["nice"]`)

	// What the source claims to have adds no path and no repo to what was asked for.
	write("a/.zshenv", "echo planted\n", 0o644)
	write("lie", `{"logins":[".zshenv",".config/gh/hosts.yml"],"clones":[{"folder":"web","repo":"acme/web"},{"folder":"more","repo":"acme/api"}]}`, 0o644)
	out, err = run("b", "--from", "a", "web")
	if err != nil || strings.Contains(out, "zshenv") || strings.Contains(out, "more") {
		t.Errorf("with a lying source: %v\n%s", err, out)
	}
	for _, name := range []string{"b/.zshenv", "b/code/more"} {
		if _, err := os.Lstat(at(name)); err == nil {
			t.Errorf("took %s from a lying source", name)
		}
	}
	remove("lie")

	remove("b/code/api", "b/agentbin/cairn", "b/agentbin/gh", "b/agentbin/git", "b/agentbin/claude", "b/sshbin/gh")
	write("rex-down", "", 0o644)
	out, err = run("b", "--from", "a", "api", "web")
	if err == nil {
		t.Errorf("passed:\n%s", out)
	}
	says(out,
		"copied .config/gh/hosts.yml",
		"fail clone api: cairn __machine clone on b: cairn: gh repo clone acme/api: ",
		"have web",
		"trusted ~/code and 1 of its clones",
		"fail cairn for agents on b: not on the PATH an agent gets, so a worker can't signal; fix: ",
		"fail gh for agents on b: not on the PATH an agent gets; fix: ",
		"fail git for agents on b: not on the PATH an agent gets; fix: ",
		"fail agent claude on b: not on the PATH an agent gets, so a claude worker can't start; fix: ",
		"ok agent codex on b: on the PATH an agent gets",
		"fail gh over ssh on b: not on the PATH ssh gives a command, so clone, clean and prune can't run it; fix: ",
		"fail Rex on b: rex do on b: ",
		"cairn: b is not set up: see the lines that start with fail")
	remove("rex-down")

	configure(logins, `wrap = ["no-such-wrapper"]`)
	if out, err = run("b", "--from", "a", "web"); err == nil {
		t.Errorf("passed with a broken wrap:\n%s", out)
	}
	says(out, "fail agent shell on b: ", "ok Rex on b: answers")

	remove("b/.config")
	configure(logins, `cairn = "`+at("old-cairn")+`"`)
	if out, err = run("b", "--from", "a"); err == nil {
		t.Errorf("passed with an old cairn:\n%s", out)
	}
	says(out, "fail cairn on b: upgrade cairn on b: it speaks protocol 3, this cairn 4; fix: see that `ssh b -- ", "ok Rex on b: answers")
	if _, err := os.Stat(at("b/.config")); err == nil || strings.Contains(out, "copied") {
		t.Errorf("wrote to a machine with an old cairn:\n%s", out)
	}

	for _, tt := range []struct {
		why, logins string
		args        []string
	}{
		{"--from must name another machine", logins, []string{"b", "--from", "b"}},
		{"--from must name another machine", logins, []string{"alias", "--from", "b"}},
		{"no main clone nope with an origin in ~/code on a", logins, []string{"b", "--from", "a", "web", "nope"}},
		{"no main clone scratch", logins, []string{"b", "--from", "a", "scratch"}},
		{`login "../a/.posthog"`, `logins = ["../a/.posthog"]`, []string{"b", "--from", "a"}},
		{`login "/etc/passwd"`, `logins = ["/etc/passwd"]`, []string{"b", "--from", "a"}},
		{`no machine "c"`, logins, []string{"c", "--from", "a"}},
		{"usage: cairn machines setup", logins, []string{"b"}},
		{"usage: cairn machines setup", logins, []string{"--from", "a", "b"}},
		{"usage: cairn machines setup", logins, []string{"b", "--from", "a", "web", "--all"}},
	} {
		configure(tt.logins, "")
		if out, err := run(tt.args...); err == nil || !strings.Contains(out, tt.why) {
			t.Errorf("%q: %v, %s", tt.args, err, out)
		}
	}
	if _, err := os.Stat(at("b/.config")); err == nil {
		t.Error("a refused setup wrote logins")
	}
}
