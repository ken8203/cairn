package session

import (
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ken8203/cairn/internal/host"
	"github.com/ken8203/cairn/internal/trail"
)

// Codex comes first because a Codex launched from Claude Code inherits its session id.
func Agent() string {
	return cmp.Or(valid(os.Getenv("CODEX_THREAD_ID")), valid(os.Getenv("CLAUDE_CODE_SESSION_ID")))
}

func Pane() string { return valid(host.Pane()) }

func valid(s string) string {
	if trail.ValidName(s) {
		return s
	}
	return ""
}

type Store struct {
	Dir        string
	Trails     trail.Store
	Tab, Label func() string
	Holds      func(pane string) bool
}

type state struct {
	Trail   *string   `json:"trail"`
	PRs     []string  `json:"prs"`
	Places  []Place   `json:"places"`
	Updated time.Time `json:"updated"`
}

type Place struct {
	Dir    string `json:"dir"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

const gitTimeout = 2 * time.Second

func Where(dir string) (Place, bool) {
	if dir == "" {
		return Place{}, false
	}
	top, branch, ok := strings.Cut(git(dir, "rev-parse", "--show-toplevel", "--abbrev-ref", "HEAD"), "\n")
	if !ok || top == "" {
		return Place{}, false
	}
	if branch == "HEAD" {
		branch = ""
	}
	return Place{Dir: top, Repo: remoteRepo(git(dir, "remote", "get-url", "origin")), Branch: branch}, true
}

func git(dir string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func remoteRepo(url string) string {
	if _, rest, ok := strings.Cut(url, "://"); ok {
		_, url, _ = strings.Cut(rest, "/")
	} else if _, path, ok := strings.Cut(url, ":"); ok {
		url = path
	} else {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimSuffix(url, "/"), ".git"), "/")
	if len(parts) < 2 || parts[len(parts)-2] == "" || parts[len(parts)-1] == "" {
		return ""
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1]
}

func (s Store) sessionsDir() string { return filepath.Join(s.Dir, "sessions") }
func (s Store) panesDir() string    { return filepath.Join(s.Dir, "panes") }
func (s Store) hookedDir() string   { return filepath.Join(s.Dir, "hooked") }

func (s Store) sessionFile(key string) string { return filepath.Join(s.sessionsDir(), key+".json") }

func (s Store) pointerFile(pane string) string { return filepath.Join(s.panesDir(), pane) }

func readState(file string) state {
	var st state
	if b, err := os.ReadFile(file); err == nil {
		json.Unmarshal(b, &st)
	}
	return st
}

func (s Store) load(key string) state { return readState(s.sessionFile(key)) }

func (s Store) update(key string, edit func(*state)) error {
	if err := os.MkdirAll(s.sessionsDir(), 0o755); err != nil {
		return err
	}
	unlock, err := trail.Lock(filepath.Join(s.sessionsDir(), "."+key+".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	st := s.load(key)
	edit(&st)
	st.Updated = time.Now().Truncate(time.Second)
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return trail.WriteAtomic(s.sessionFile(key), append(b, '\n'))
}

func (s Store) Trail(key string) string {
	if t := s.load(key).Trail; t != nil {
		return *t
	}
	return ""
}

func (s Store) URLs(key string) []string { return s.load(key).PRs }

func readName(file string) string {
	b, _ := os.ReadFile(file)
	return strings.TrimRight(string(b), "\n")
}

func (s Store) Bind(key, name string) error {
	unlock, err := s.Trails.Hold(name)
	if err != nil {
		return err
	}
	defer unlock()
	return s.update(key, func(st *state) { st.Trail = &name })
}

func (s Store) PaneSession(pane string) string { return cmp.Or(readName(s.pointerFile(pane)), pane) }

const (
	stateTTL = 30 * 24 * time.Hour
	touchAge = 24 * time.Hour
)

func (s Store) NotePane(agent, pane string) error {
	if agent == "" || pane == "" {
		return nil
	}
	file := s.pointerFile(pane)
	same := readName(file) == agent
	if same && !aged(file) {
		return nil
	}
	if s.Holds != nil && !s.Holds(pane) {
		return nil
	}
	if same {
		now := time.Now()
		return os.Chtimes(file, now, now)
	}
	if err := os.MkdirAll(s.panesDir(), 0o755); err != nil {
		return err
	}
	if err := trail.WriteAtomic(file, []byte(agent+"\n")); err != nil {
		return err
	}
	expire(s.panesDir())
	return nil
}

func aged(file string) bool {
	fi, err := os.Stat(file)
	return err == nil && time.Since(fi.ModTime()) > touchAge
}

func touch(file string) {
	if aged(file) {
		now := time.Now()
		os.Chtimes(file, now, now)
	}
}

func expire(dir string) {
	for _, f := range listed(dir) {
		if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) > stateTTL {
			os.Remove(f)
		}
	}
}

func (s Store) NoteHooked(agent string) error {
	file := filepath.Join(s.hookedDir(), agent)
	if _, err := os.Stat(file); err == nil {
		touch(file)
		return nil
	}
	if err := os.MkdirAll(s.hookedDir(), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		return err
	}
	expire(s.hookedDir())
	return nil
}

func (s Store) Hooked(agent string) bool {
	_, err := os.Stat(filepath.Join(s.hookedDir(), agent))
	return err == nil
}

func (s Store) pointers() []string { return listed(s.panesDir()) }

func listed(dir string) []string {
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	return slices.DeleteFunc(files, func(f string) bool { return strings.HasPrefix(filepath.Base(f), ".") })
}

type Found struct {
	Key   string
	Trail string
	Via   string
	Place Place
}

func (s Store) Find(agent, pane, dir string, head func(url string) string) Found {
	own, last := cmp.Or(agent, pane), ""
	if pane != "" {
		last = s.PaneSession(pane)
	}
	keys := []string{agent, last}
	if agent == "" {
		keys = []string{last, pane}
	}
	keys = slices.DeleteFunc(slices.Compact(keys), func(k string) bool { return k == "" })
	for _, key := range keys {
		if t := s.Trail(key); t != "" {
			if key == own {
				return Found{Key: key, Trail: t, Via: "session"}
			}
			return Found{Key: key, Trail: t, Via: "pane"}
		}
	}
	var f Found
	if len(keys) > 0 {
		f.Key = keys[0]
	}
	if t, at := s.ResolveDir(dir, head); t != "" {
		f.Trail, f.Via, f.Place = t, "dir", at
	}
	return f
}

func (s Store) ResolveDir(dir string, head func(url string) string) (string, Place) {
	at, ok := Where(dir)
	if !ok || at.Branch == "" {
		return "", at
	}
	var found []string
	if at.Repo != "" {
		for _, name := range s.Trails.Names() {
			if slices.ContainsFunc(s.Trails.URLs(name), func(url string) bool {
				repo, _, _ := strings.Cut(trail.Ref(url), "#")
				return strings.EqualFold(repo, at.Repo) && head(url) == at.Branch
			}) {
				found = append(found, name)
			}
		}
	}
	if len(found) == 0 {
		for _, st := range s.sessions() {
			if st.Trail != nil && slices.ContainsFunc(st.Places, func(p Place) bool { return p.Dir == at.Dir && p.Branch == at.Branch }) {
				found = append(found, *st.Trail)
			}
		}
	}
	return s.newest(found), at
}

func (s Store) newest(names []string) string {
	slices.Sort(names)
	var best string
	var at time.Time
	for _, name := range slices.Compact(names) {
		if fi, err := os.Stat(s.Trails.File(name)); err == nil && (best == "" || fi.ModTime().After(at)) {
			best, at = name, fi.ModTime()
		}
	}
	return best
}

func (s Store) Record(key, url string, own bool, head string, at Place) error {
	err := s.update(key, func(st *state) {
		if !slices.Contains(st.PRs, url) {
			st.PRs = append(st.PRs, url)
		}
		if at != (Place{}) && !slices.Contains(st.Places, at) {
			st.Places = append(st.Places, at)
		}
	})
	if err != nil {
		return err
	}

	if !own {
		return nil
	}
	name := s.Trail(key)
	if name == "" {
		var err error
		if name, err = s.claim(key, head); err != nil {
			return err
		}
		if err := s.Bind(key, name); err != nil {
			return err
		}
	}
	return s.Trails.Add(name, true, url)
}

const sessionPrefixLen = 8

func (s Store) claim(key, head string) (string, error) {
	base := cmp.Or(trailName(s.Tab()), trailName(head), trailName(s.Label()), "trail-"+key[:min(len(key), sessionPrefixLen)])
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		created, err := s.Trails.Create(name)
		if err != nil || created {
			return name, err
		}
	}
}

func trailName(s string) string { return strings.TrimLeft(host.Sanitize(s), "._-") }

func (s Store) sessions() map[string]state {
	files, _ := filepath.Glob(filepath.Join(s.sessionsDir(), "*.json"))
	out := map[string]state{}
	for _, f := range files {
		out[strings.TrimSuffix(filepath.Base(f), ".json")] = readState(f)
	}
	return out
}

// Remove deletes a trail and its caches and detaches its sessions, once check, run under
// the trail's lock, returns nil. unmark clears its questions' marks from terminals.
func (s Store) Remove(name string, check func(trail.Content) error, unmark func(name string) error) error {
	if err := s.Trails.Check(name); err != nil {
		return err
	}
	cache := filepath.Join(s.Dir, "cache")
	// `cairn wait` takes this lock and then the trail's, so take them in that order.
	return trail.Discard(filepath.Join(cache, "reported"), name, ".json", func() error {
		return s.Trails.Remove(name, func(c trail.Content) error {
			if err := check(c); err != nil {
				return err
			}
			if err := errors.Join(s.detach(name), unmark(name)); err != nil {
				return err
			}
			return trail.Discard(filepath.Join(cache, "asks"), name, ".json", func() error { return nil })
		})
	})
}

func (s Store) detach(name string) error {
	on := func(st state) bool { return st.Trail != nil && *st.Trail == name }
	var errs []error
	for key, st := range s.sessions() {
		if !on(st) {
			continue
		}
		errs = append(errs, s.update(key, func(st *state) {
			if on(*st) {
				st.Trail = nil
			}
		}))
	}
	return errors.Join(errs...)
}

func (s Store) TouchedBy() map[string][]string {
	all := s.sessions()
	out := map[string][]string{}
	for _, key := range slices.Sorted(maps.Keys(all)) {
		for _, url := range all[key].PRs {
			out[url] = append(out[url], key)
		}
	}
	return out
}

func (s Store) Panes() map[string]string {
	panes := map[string]string{}
	for _, f := range s.pointers() {
		if key := readName(f); key != "" && panes[key] == "" {
			panes[key] = filepath.Base(f)
		}
	}
	return panes
}

func (s Store) Attached() map[string]int {
	out := map[string]int{}
	for _, st := range s.sessions() {
		if st.Trail != nil {
			out[*st.Trail]++
		}
	}
	return out
}
