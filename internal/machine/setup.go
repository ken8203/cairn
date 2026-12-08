package machine

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

type check struct{ what, detail, fix string }

func (c check) failed() bool { return c.fix != "" }

func (c check) String() string {
	if c.failed() {
		return fmt.Sprintf("fail %s: %s; fix: %s", c.what, c.detail, c.fix)
	}
	return fmt.Sprintf("ok %s: %s", c.what, c.detail)
}

// Setup brings dst level with src: it copies dst's logins from src, clones src's main
// clones, or the repos named, trusts them for Claude Code, then checks that dst can take
// a worker. Unless dst's cairn doesn't answer, a part that fails doesn't stop the others.
func Setup(w io.Writer, dst, src Machine, repos, kinds []string, agents func(server string) (total, busy int, err error)) error {
	if dst.Name == src.Name || dst.SSH == src.SSH {
		return errors.New("--from must name another machine")
	}
	paths, err := loginPaths(dst.Logins)
	if err != nil {
		return err
	}
	from, err := src.Check()
	if err != nil {
		return err
	}
	have, err := from.survey(repos, paths)
	if err != nil {
		return err
	}
	for _, name := range repos {
		if !slices.ContainsFunc(have.Clones, func(c sourceClone) bool { return c.Folder == name }) {
			return fmt.Errorf("no main clone %s with an origin in %s on %s", name, src.Root, src.Name)
		}
	}
	if len(repos) > 0 {
		have.Clones = slices.DeleteFunc(have.Clones, func(c sourceClone) bool { return !slices.Contains(repos, c.Folder) })
	}

	incomplete := false
	say := func(format string, args ...any) {
		line := strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", "; ")
		fmt.Fprintln(w, trail.StripControl(line))
	}
	fail := func(format string, args ...any) {
		incomplete = true
		say("fail "+format, args...)
	}
	var checks []check
	to, err := dst.Check()
	if err != nil {
		checks = append(checks, check{what: "cairn on " + dst.Name, detail: err.Error(),
			fix: fmt.Sprintf("see that `ssh %s -- %s __machine version` prints protocol %d, then run setup again", dst.SSH, dst.Cairn, protocol)})
	} else {
		checks = append(checks, check{what: "cairn on " + dst.Name, detail: fmt.Sprintf("protocol %d", protocol)})

		if len(paths) == 0 {
			say("no logins to copy: config.toml names none for %s", dst.Name)
		}
		var found []string
		for _, p := range paths {
			if slices.Contains(have.Logins, p) {
				found = append(found, p)
			} else {
				say("not on %s: %s", src.Name, p)
			}
		}
		if len(found) > 0 {
			if err := copyLogins(from, to, found); err != nil {
				fail("copying logins: %s", err)
			} else {
				for _, p := range found {
					say("copied %s", p)
				}
			}
		}

		if len(have.Clones) == 0 {
			say("no main clone to copy: none with an origin in %s on %s", src.Root, src.Name)
		}
		var names []string
		for _, c := range have.Clones {
			had, err := to.clone(c)
			switch {
			case err != nil:
				fail("clone %s: %s", c.Folder, err)
				continue
			case had:
				say("have %s", c.Folder)
			default:
				say("cloned %s", c.Folder)
			}
			names = append(names, c.Folder)
		}
		if err := to.trust(names); err != nil {
			fail("trusting folders: %s", err)
		} else {
			say("trusted %s and %d of its clones for Claude Code", dst.Root, len(names))
		}

		checks = append(checks, to.reach(kinds)...)
	}

	rex := check{what: "Rex on " + dst.Name, detail: "answers"}
	if _, _, err := agents(dst.Rex); err != nil {
		rex.detail, rex.fix = err.Error(), "start Rex there, and see that `rex -S "+dst.Rex+" ls` works here"
	}
	say("")
	for _, c := range append(checks, rex) {
		incomplete = incomplete || c.failed()
		say("%s", c)
	}
	if incomplete {
		return fmt.Errorf("%s is not set up: see the lines that start with fail", dst.Name)
	}
	return nil
}

type wishlist struct {
	Root   string   `json:"root"`
	Repos  []string `json:"repos,omitempty"`
	Logins []string `json:"logins,omitempty"`
}

type holdings struct {
	Logins []string      `json:"logins,omitempty"`
	Clones []sourceClone `json:"clones,omitempty"`
}

type sourceClone struct {
	Folder     string `json:"folder"`
	Repo       string `json:"repo,omitempty"`
	Unclonable string `json:"unclonable,omitempty"`
}

func (m Checked) survey(repos, logins []string) (h holdings, err error) {
	err = m.run(gitTimeout, "survey", wishlist{m.Root, repos, logins}, &h)
	return h, err
}

const cloningPrefix = ".cairn-clone-"

func survey(want wishlist) (holdings, error) {
	var have holdings
	home, err := os.UserHomeDir()
	if err != nil {
		return have, err
	}
	paths, err := loginPaths(want.Logins)
	if err != nil {
		return have, err
	}
	for _, p := range paths {
		switch _, err := os.Stat(filepath.Join(home, p)); {
		case err == nil:
			have.Logins = append(have.Logins, p)
		case !errors.Is(err, fs.ErrNotExist):
			return have, err
		}
	}
	root, err := expand(want.Root)
	if err != nil {
		return have, err
	}
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return have, err
	}
	for _, e := range entries {
		name, dir := e.Name(), filepath.Join(root, e.Name())
		if len(want.Repos) > 0 && !slices.Contains(want.Repos, name) || strings.HasPrefix(name, cloningPrefix) || !mainClone(dir) {
			continue
		}
		origin, err := Git(dir, "remote", "get-url", "origin")
		// git exits 2 for a remote it doesn't have.
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 2 {
			continue
		}
		c := sourceClone{Folder: name, Repo: ghRepo(origin)}
		switch {
		case err != nil:
			c.Unclonable = err.Error()
		case c.Repo == "":
			c.Unclonable = "its origin is no repo gh can clone"
		}
		have.Clones = append(have.Clones, c)
	}
	return have, nil
}

var repoPattern = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9.-]*/)?[A-Za-z0-9_][A-Za-z0-9_.-]*/\.?[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

// ghRepo names the repo of an origin URL as `gh repo clone` takes it. A host other than
// github.com stays in the name, so gh never clones its namesake from github.com.
func ghRepo(origin string) string {
	var host, at string
	if strings.Contains(origin, "://") {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme == "file" {
			return ""
		}
		host, at = u.Hostname(), u.Path
	} else {
		// scp's [user@]host:path. A slash before the colon makes it a local path.
		before, after, ok := strings.Cut(origin, ":")
		if !ok || strings.Contains(before, "/") {
			return ""
		}
		host, at = before[strings.LastIndex(before, "@")+1:], after
	}
	at = strings.TrimSuffix(strings.Trim(at, "/"), ".git")
	if host == "" || strings.Count(at, "/") != 1 {
		return ""
	}
	if host != "github.com" {
		at = host + "/" + at
	}
	if !repoPattern.MatchString(at) {
		return ""
	}
	return at
}

func checkFolder(name string) error {
	if !filepath.IsLocal(name) || name != filepath.Base(name) || name == "." {
		return fmt.Errorf("%q is no folder name", name)
	}
	return nil
}

type wantedClone struct {
	Root string `json:"root"`
	sourceClone
}

// git can't resume a clone, so one cut short starts over.
const cloneTimeout = 30 * time.Minute

type cloned struct {
	Had bool `json:"had,omitzero"`
}

func (m Checked) clone(c sourceClone) (had bool, err error) {
	var out cloned
	err = m.run(cloneTimeout, "clone", wantedClone{m.Root, c}, &out)
	return out.Had, err
}

func cloneRepo(want wantedClone) (cloned, error) {
	root, err := expand(want.Root)
	if err != nil {
		return cloned{}, err
	}
	if err := checkFolder(want.Folder); err != nil {
		return cloned{}, err
	}
	dir := filepath.Join(root, want.Folder)
	if mainClone(dir) {
		return cloned{Had: true}, nil
	}
	if _, err := os.Lstat(dir); err == nil {
		return cloned{}, fmt.Errorf("%s is there and is no main clone", dir)
	}
	if !repoPattern.MatchString(want.Repo) {
		return cloned{}, fmt.Errorf("%s; clone it by hand", cmp.Or(want.Unclonable, "no repo to clone"))
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return cloned{}, err
	}
	tmp, err := os.MkdirTemp(root, cloningPrefix+"*")
	if err != nil {
		return cloned{}, err
	}
	defer os.RemoveAll(tmp)
	if _, err := output(cloneTimeout-time.Minute, "", nil, "gh", "repo", "clone", want.Repo, tmp, "--", "-q"); err != nil {
		return cloned{}, fmt.Errorf("gh repo clone %s: %w", want.Repo, err)
	}
	return cloned{}, errors.Join(os.Chmod(tmp, 0o755), os.Rename(tmp, dir))
}

type folders struct {
	Root   string   `json:"root"`
	Clones []string `json:"clones,omitempty"`
}

func (m Checked) trust(clones []string) error {
	return m.run(sshTimeout, "trust", folders{m.Root, clones}, &struct{}{})
}

// trustFolders accepts Claude Code's folder trust prompt for the root, which the mailboxes in it
// take over, and for each clone, which doesn't take over the root's.
func trustFolders(f folders) (struct{}, error) {
	root, err := expand(f.Root)
	if err != nil {
		return struct{}{}, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return struct{}{}, err
	}
	paths := []string{root}
	for _, name := range f.Clones {
		if err := checkFolder(name); err != nil {
			return struct{}{}, err
		}
		paths = append(paths, filepath.Join(root, name))
	}
	// Claude Code names a folder by its real path.
	for _, p := range paths {
		if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
			paths = append(paths, real)
		}
	}
	return struct{}{}, acceptTrust(paths)
}

const trustKey = "hasTrustDialogAccepted"

func acceptTrust(paths []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	file := filepath.Join(home, ".claude.json")
	// Replace would replace a link, so write where it leads.
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real
	}
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(file); err == nil {
		mode = fi.Mode().Perm()
	}
	config, err := object(data)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	projects, err := object(config["projects"])
	if err != nil {
		return fmt.Errorf("%s: projects: %w", file, err)
	}
	changed := false
	for _, p := range paths {
		project, err := object(projects[p])
		if err != nil {
			return fmt.Errorf("%s: %s: %w", file, p, err)
		}
		if string(project[trustKey]) == "true" {
			continue
		}
		project[trustKey] = jsontext.Value("true")
		if projects[p], err = encode(project); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	if config["projects"], err = encode(projects); err != nil {
		return err
	}
	out, err := encode(config)
	if err != nil {
		return err
	}
	return trail.Replace(file, mode, bytes.NewReader(out))
}

func object(data []byte) (map[string]jsontext.Value, error) {
	var m map[string]jsontext.Value
	if len(data) > 0 {
		if err := json.Unmarshal(data, &m, claudeJSON...); err != nil {
			return nil, err
		}
	}
	if m == nil {
		m = map[string]jsontext.Value{}
	}
	return m, nil
}

func encode(m map[string]jsontext.Value) (jsontext.Value, error) {
	return json.Marshal(m, append(slices.Clip(claudeJSON), json.Deterministic(true), jsontext.PreserveRawStrings(true), jsontext.WithIndent("  "))...)
}

type lookup struct {
	Wrap     []string `json:"wrap,omitempty"`
	Programs []string `json:"programs"`
}

type reached struct {
	ShellError string   `json:"shell_error,omitempty"`
	OnPath     []string `json:"on_path,omitempty"`
	SSHGH      bool     `json:"ssh_gh,omitzero"`
}

func (m Checked) reach(kinds []string) []check {
	var got reached
	if err := m.run(gitTimeout, "tools", lookup{m.Wrap, append([]string{"cairn", "gh", "git"}, kinds...)}, &got); err != nil {
		return []check{{what: "PATH on " + m.Name, detail: err.Error(), fix: "run setup again"}}
	}
	const profile = "install it, or add its folder to PATH in the login shell's profile, such as ~/.zprofile or ~/.profile"
	program := func(ok bool, what, where, effect, fix string) check {
		c := check{what: what + " on " + m.Name, detail: "on " + where}
		if !ok {
			c.detail, c.fix = "not on "+where+effect, fix
		}
		return c
	}
	var checks []check
	if got.ShellError != "" {
		checks = append(checks, check{what: "agent shell on " + m.Name, detail: got.ShellError, fix: "see that the login shell runs there, and `wrap` in config.toml works there"})
	} else {
		const shell = "the PATH an agent gets"
		on := func(name string) bool { return slices.Contains(got.OnPath, name) }
		checks = append(checks,
			program(on("cairn"), "cairn for agents", shell, ", so a worker can't signal", profile),
			program(on("gh"), "gh for agents", shell, "", profile),
			program(on("git"), "git for agents", shell, "", profile))
		for _, kind := range kinds {
			checks = append(checks, program(on(kind), "agent "+kind, shell, ", so a "+kind+" worker can't start",
				profile+"; if you start no "+kind+" worker, name only the kinds you use as [agents.<kind>] in config.toml"))
		}
	}
	return append(checks, program(got.SSHGH, "gh over ssh", "the PATH ssh gives a command", ", so clone, clean and prune can't run it",
		"link it into a folder on that PATH, or add its folder in ~/.zshenv or the top of ~/.bashrc"))
}

// An agent gets its login shell's environment and not that shell's interactive
// configuration, which is what `rex new` gives a command.
func tools(l lookup) (reached, error) {
	var got reached
	_, err := exec.LookPath("gh")
	got.SSHGH = err == nil
	home, err := os.UserHomeDir()
	if err != nil {
		return got, err
	}
	// A login profile mostly adds to PATH, so one that started from ssh's would find
	// what only ssh has.
	const systemPath = "PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	const script = `for p; do command -v "$p" >/dev/null && echo "has:$p"; done; true`
	var words []string
	for _, w := range slices.Concat(l.Wrap, []string{"sh", "-c", script, "sh"}, l.Programs) {
		words = append(words, "'"+strings.ReplaceAll(w, "'", `'\''`)+"'")
	}
	out, err := output(sshTimeout, home, nil, "env", systemPath, cmp.Or(os.Getenv("SHELL"), "/bin/sh"), "-l", "-c", strings.Join(words, " "))
	if err != nil {
		got.ShellError = err.Error()
		return got, nil
	}
	// A login profile can print too.
	lines := strings.Split(string(out), "\n")
	for _, name := range l.Programs {
		if slices.Contains(lines, "has:"+name) {
			got.OnPath = append(got.OnPath, name)
		}
	}
	return got, nil
}
