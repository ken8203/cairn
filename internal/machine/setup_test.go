package machine

import (
	"archive/tar"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stream is what `unpack` reads: the logins asked for, then the files of the other
// machine. A header with no type is a file holding its name.
func stream(t *testing.T, head string, headers ...tar.Header) *bytes.Buffer {
	t.Helper()
	b := bytes.NewBufferString(head + "\n")
	tw := tar.NewWriter(b)
	for _, h := range headers {
		var body []byte
		if h.Typeflag == 0 {
			body = []byte(h.Name)
			h.Typeflag, h.Size = tar.TypeReg, int64(len(body))
		}
		if h.Mode == 0 {
			h.Mode = 0o600
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b
}

func home(t *testing.T) (dir, outside string) {
	t.Helper()
	root := t.TempDir()
	dir, outside = filepath.Join(root, "home"), filepath.Join(root, "outside")
	for _, d := range []string{dir, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", dir)
	return dir, outside
}

func TestUnpackRefuses(t *testing.T) {
	const head = `{"paths":[".config/tool",".netrc"]}`
	link := func(name, target string) tar.Header {
		return tar.Header{Name: name, Linkname: target, Typeflag: tar.TypeSymlink}
	}
	for name, headers := range map[string][]tar.Header{
		"an absolute path":               {{Name: "/etc/passwd"}},
		"a way out of the home folder":   {{Name: ".config/tool/../../../outside/x"}},
		"a file that is no login":        {{Name: ".zshrc"}},
		"a name that starts alike":       {{Name: ".config/toolbox"}},
		"a login that arrives as a link": {link(".netrc", "outside")},
		"a file through its own link":    {link(".config/tool/out", "../../../outside"), {Name: ".config/tool/out/x"}},
		"a folder through its own link":  {link(".config/tool/out", "../../../outside"), {Name: ".config/tool/out/d", Typeflag: tar.TypeDir}},
		"the link itself as a folder":    {link(".config/tool/out", "../../../outside"), {Name: ".config/tool/out", Typeflag: tar.TypeDir, Mode: 0o777}},
		"a device":                       {{Name: ".config/tool/null", Typeflag: tar.TypeChar}},
	} {
		dir, outside := home(t)
		err := Serve("", []string{"unpack"}, stream(t, head, headers...), &bytes.Buffer{})
		if err == nil || !strings.HasPrefix(err.Error(), "refused ") {
			t.Errorf("%s: %v", name, err)
		}
		left, _ := os.ReadDir(outside)
		if _, err := os.Lstat(filepath.Join(dir, ".zshrc")); err == nil || len(left) > 0 {
			t.Errorf("%s: wrote outside its logins", name)
		}
		if fi, err := os.Stat(outside); err != nil || fi.Mode().Perm() != 0o755 {
			t.Errorf("%s: changed the folder a link leads to: %v", name, fi.Mode())
		}
	}

	home(t)
	for _, head := range []string{`{"paths":["/etc"]}`, `{"paths":["../up"]}`, `{"paths":["a/../.."]}`, `{"paths":["."]}`, `{"paths":["~/.netrc"]}`} {
		if err := Serve("", []string{"unpack"}, stream(t, head), &bytes.Buffer{}); err == nil || !strings.HasPrefix(err.Error(), "login ") {
			t.Errorf("%s: %v", head, err)
		}
		if err := Serve("", []string{"pack"}, strings.NewReader(head), &bytes.Buffer{}); err == nil || !strings.HasPrefix(err.Error(), "login ") {
			t.Errorf("pack %s: %v", head, err)
		}
	}
}

func TestUnpackIntoLinks(t *testing.T) {
	dir, outside := home(t)
	for _, err := range []error{
		os.Symlink(outside, filepath.Join(dir, ".config")),
		os.WriteFile(filepath.Join(outside, "shared"), []byte("old"), 0o644),
		os.Symlink(filepath.Join(outside, "shared"), filepath.Join(dir, ".netrc")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(outside, "tool"), 0o700) })
	// The second copy finds what the first made read-only.
	for range 2 {
		in := stream(t, `{"paths":[".config/tool",".netrc"]}`,
			tar.Header{Name: ".config/tool", Typeflag: tar.TypeDir, Mode: 0o500},
			tar.Header{Name: ".config/tool/key", Mode: 0o400},
			tar.Header{Name: ".config/tool/current", Typeflag: tar.TypeSymlink, Linkname: "key"},
			tar.Header{Name: ".netrc"})
		if err := Serve("", []string{"unpack"}, in, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	if fi, err := os.Stat(filepath.Join(outside, "tool")); err != nil || fi.Mode().Perm() != 0o500 {
		t.Errorf("folder: %v, %v", fi, err)
	}
	if b, err := os.ReadFile(filepath.Join(outside, "tool", "current")); err != nil || string(b) != ".config/tool/key" {
		t.Errorf("link: %q, %v", b, err)
	}
	netrc := filepath.Join(dir, ".netrc")
	if fi, err := os.Lstat(netrc); err != nil || fi.Mode() != 0o600 {
		t.Errorf(".netrc: %v, %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "shared")); string(b) != "old" {
		t.Errorf("wrote through a link to %q", b)
	}
}

func TestUnpackFolderTurnedLink(t *testing.T) {
	_, outside := home(t)
	in := stream(t, `{"paths":[".config/tool"]}`,
		tar.Header{Name: ".config/tool/d", Typeflag: tar.TypeDir, Mode: 0o777},
		tar.Header{Name: ".config/tool/d", Typeflag: tar.TypeSymlink, Linkname: "../../../outside"})
	if err := Serve("", []string{"unpack"}, in, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(outside); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("changed the folder the link leads to: %v, %v", fi.Mode(), err)
	}
}

func TestPackLeavesOutOnlyTheLogs(t *testing.T) {
	dir, outside := home(t)
	gcloud := filepath.Join(dir, ".config", "gcloud")
	for _, err := range []error{
		os.MkdirAll(gcloud, 0o700),
		os.Symlink(outside, filepath.Join(gcloud, "logs")),
		os.WriteFile(filepath.Join(gcloud, "virtenv"), nil, 0o600),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := Serve("", []string{"pack"}, strings.NewReader(`{"paths":[".config/gcloud"]}`), &out); err != nil {
		t.Fatal(err)
	}
	var names []string
	for tr := tar.NewReader(&out); ; {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, h.Name)
	}
	if want := []string{".config/gcloud", ".config/gcloud/virtenv"}; !slices.Equal(names, want) {
		t.Errorf("packed %q", names)
	}
}

func TestGHRepo(t *testing.T) {
	for origin, want := range map[string]string{
		"https://github.com/acme/api.git":        "acme/api",
		"https://github.com/acme/api/":           "acme/api",
		"https://x-token:s3cret@github.com/a/b":  "a/b",
		"git@github.com:acme/api.git":            "acme/api",
		"github.com:acme/.github":                "acme/.github",
		"ssh://git@github.com:22/acme/api.git":   "acme/api",
		"https://github.acme.dev/acme/api.git":   "github.acme.dev/acme/api",
		"git@gitlab.com:acme/api.git":            "gitlab.com/acme/api",
		"https://gitlab.com/acme/team/api.git":   "",
		"/srv/git/acme/api.git":                  "",
		"../api":                                 "",
		"./a:b/c":                                "",
		"file:///srv/api.git":                    "",
		"https://github.com/acme":                "",
		"git@github.com:--upload-pack=x/api.git": "",
		"https://github.com/acme/..":             "",
		"https://github.com/acme/.":              "",
		"":                                       "",
	} {
		if got := ghRepo(origin); got != want {
			t.Errorf("%q: %q, want %q", origin, got, want)
		}
	}
}

func TestTrust(t *testing.T) {
	dir, outside := home(t)
	file := filepath.Join(dir, ".claude.json")
	trust := func() {
		t.Helper()
		if err := op("trust", folders{"~/code", []string{"api"}}, &struct{}{}); err != nil {
			t.Fatal(err)
		}
	}
	trust()
	if fi, err := os.Stat(file); err != nil || fi.Mode() != fs.FileMode(0o600) {
		t.Fatalf("made %v, %v", fi, err)
	}
	for _, folder := range []string{filepath.Join(dir, "code"), filepath.Join(dir, "code", "api")} {
		if !trusted(folder) {
			t.Errorf("%s is not trusted", folder)
		}
	}

	real := filepath.Join(outside, "claude.json")
	for _, err := range []error{
		os.WriteFile(real, []byte(`{"projects":null}`), 0o600),
		os.Remove(file),
		os.Symlink(real, file),
		os.RemoveAll(filepath.Join(dir, "code")),
		os.Symlink(outside, filepath.Join(dir, "code")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	trust()
	if fi, err := os.Lstat(file); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("replaced the link: %v, %v", fi, err)
	}
	resolved, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	if !trusted(filepath.Join(dir, "code")) || !trusted(resolved) {
		b, _ := os.ReadFile(real)
		t.Errorf("trusted only some names: %s", b)
	}

	if err := os.WriteFile(real, []byte("not JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := op("trust", folders{Root: "~/code"}, &struct{}{}); err == nil {
		t.Error("took a broken file")
	}
	if b, _ := os.ReadFile(real); string(b) != "not JSON" {
		t.Errorf("rewrote a file it couldn't read: %s", b)
	}
	if err := op("trust", folders{"~/code", []string{"../up"}}, &struct{}{}); err == nil {
		t.Error("trusted a way out of the root")
	}
}

func TestSurvey(t *testing.T) {
	_, clone, _ := clones(t)
	run(t, clone, "remote", "set-url", "origin", "git@github.com:acme/api.git")
	root := filepath.Dir(clone)
	// Neither a worktree, a repo without an origin nor a half-made clone is listed.
	run(t, clone, "worktree", "add", "-q", "../api.task")
	run(t, root, "init", "-q", "scratch")
	for name, origin := range map[string]string{cloningPrefix + "1": "git@github.com:acme/half.git", "local": "/srv/local.git"} {
		run(t, root, "init", "-q", name)
		run(t, filepath.Join(root, name), "remote", "add", "origin", origin)
	}
	var have holdings
	if err := op("survey", wishlist{Root: "~/code"}, &have); err != nil {
		t.Fatal(err)
	}
	local := sourceClone{Folder: "local", Unclonable: "its origin is no repo gh can clone"}
	if want := []sourceClone{{Folder: "api", Repo: "acme/api"}, local}; !slices.Equal(have.Clones, want) {
		t.Errorf("clones: %+v", have.Clones)
	}
	err := op("clone", wantedClone{"~/elsewhere", local}, &cloned{})
	if err == nil || err.Error() != "its origin is no repo gh can clone; clone it by hand" {
		t.Errorf("clone: %v", err)
	}
}
