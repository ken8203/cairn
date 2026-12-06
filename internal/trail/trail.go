// Package trail reads and edits trail files:
//
//	# name
//
//	- [ ] owner/repo#123        PR step: done once GitHub says merged or closed
//	- [ ] release api 5.7       free-text step: ticked by hand
//	- [ ] worker devbox/flags   worker step: follows an agent's live status, ticked by hand
//
//	## Notes
//
//	- 2026-11-02 free text
package trail

import (
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
)

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	refPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[0-9]+`)
	urlPattern  = regexp.MustCompile(`https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]+`)
	stepLine    = regexp.MustCompile(`^- \[([ xX])\] (.*)$`)
	datedNote   = regexp.MustCompile(`^([0-9]{4}-)?[0-9]{2}-[0-9]{2}( |$)`)
	workerStep  = regexp.MustCompile(`^worker ([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)$`)
)

func ValidName(s string) bool { return namePattern.MatchString(s) }

func StripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func Ref(url string) string {
	rest := strings.TrimPrefix(url, "https://github.com/")
	repo, n, _ := strings.CutLast(rest, "/pull/")
	return repo + "#" + n
}

func URL(ref string) string {
	repo, n, _ := strings.CutLast(ref, "#")
	return "https://github.com/" + repo + "/pull/" + n
}

func LeadingURL(s string) string {
	if loc := urlPattern.FindStringIndex(s); loc != nil && loc[0] == 0 {
		return s[:loc[1]]
	}
	return ""
}

func ReplaceURLs(s string, f func(url string) string) string {
	return urlPattern.ReplaceAllStringFunc(s, f)
}

func SplitNote(line string) (date, text string) {
	text = strings.TrimPrefix(line, "- ")
	if loc := datedNote.FindStringIndex(text); loc != nil {
		return strings.TrimSpace(text[:loc[1]]), text[loc[1]:]
	}
	return "", text
}

func ParseRef(s string) string {
	if u := LeadingURL(s); u != "" {
		return Ref(u)
	}
	return refPattern.FindString(s)
}

type Store struct {
	Dir string
}

func (s Store) File(name string) string { return filepath.Join(s.Dir, name+".md") }

func (s Store) Names() []string {
	files, _ := filepath.Glob(filepath.Join(s.Dir, "*.md"))
	var out []string
	for _, f := range files {
		out = append(out, strings.TrimSuffix(filepath.Base(f), ".md"))
	}
	return out
}

func readLines(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n"), err
}

func (s Store) Create(name string) (bool, error) {
	if !ValidName(name) {
		return false, errors.New("trail names start with a letter or digit and use letters, digits, '.', '_' and '-'")
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return false, err
	}
	f, err := os.OpenFile(s.File(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = fmt.Fprintf(f, "# %s\n\n## Notes\n", name)
	return err == nil, errors.Join(err, f.Close())
}

// lock takes an advisory lock on a sibling of the trail, since the trail itself is
// replaced on every write.
func (s Store) lock(name string) (unlock func(), err error) {
	return Lock(filepath.Join(s.Dir, "."+name+".lock"))
}

func Lock(file string) (unlock func(), err error) {
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func (s Store) update(name string, edit func([]string) ([]string, error)) error {
	unlock, err := s.lock(name)
	if err != nil {
		return err
	}
	defer unlock()
	lines, err := readLines(s.File(name))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: no such trail", name)
	}
	if err != nil {
		return err
	}
	if lines, err = edit(lines); err != nil || lines == nil {
		return err
	}
	return WriteAtomic(s.File(name), []byte(strings.Join(lines, "\n")+"\n"))
}

func WriteAtomic(file string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Chmod(0o644), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// Kind is what a step is, as `cairn show --json` names it.
type Kind string

const (
	TextStep   Kind = "text"
	PRStep     Kind = "pr"
	WorkerStep Kind = "worker"
)

type Worker struct{ Host, Name string }

func (w Worker) String() string { return w.Host + "/" + w.Name }

func (w Worker) Step() string { return "worker " + w.String() }

func ParseWorker(s string) (Worker, bool) {
	m := workerStep.FindStringSubmatch(s)
	if m == nil {
		return Worker{}, false
	}
	return Worker{Host: m[1], Name: m[2]}, true
}

type Step struct {
	Kind   Kind
	Ticked bool
	Value  string
	Worker Worker
}

func (s Step) Followed() bool { return s.Kind == WorkerStep && !s.Ticked }

func parseStep(m []string) Step {
	if ref := refPattern.FindString(m[2]); ref != "" {
		return Step{Kind: PRStep, Value: URL(ref)}
	}
	s := Step{Kind: TextStep, Ticked: m[1] != " ", Value: m[2]}
	if w, ok := ParseWorker(m[2]); ok {
		s.Kind, s.Worker = WorkerStep, w
	}
	return s
}

func isNotes(line string) bool { return strings.HasPrefix(line, "## Notes") }

func stepLines(lines []string) iter.Seq2[int, []string] {
	return func(yield func(int, []string) bool) {
		for i, line := range lines {
			if isNotes(line) {
				return
			}
			if m := stepLine.FindStringSubmatch(line); m != nil && !yield(i, m) {
				return
			}
		}
	}
}

func (s Store) Load(name string) (steps []Step, notes []string) {
	lines, _ := readLines(s.File(name))
	for _, m := range stepLines(lines) {
		steps = append(steps, parseStep(m))
	}
	if at := slices.IndexFunc(lines, isNotes); at >= 0 {
		for _, line := range lines[at+1:] {
			if strings.TrimSpace(line) != "" {
				notes = append(notes, StripControl(line))
			}
		}
	}
	return steps, notes
}

func (s Store) URLs(name string) []string {
	steps, _ := s.Load(name)
	var out []string
	for _, st := range steps {
		if st.Kind == PRStep {
			out = append(out, st.Value)
		}
	}
	return out
}

func (s Store) Add(name string, next bool, steps ...string) error {
	if _, err := s.Create(name); err != nil {
		return err
	}
	return s.update(name, func(lines []string) ([]string, error) {
		has := map[string]bool{}
		for _, m := range stepLines(lines) {
			has[refPattern.FindString(m[2])] = true
		}
		var add []string
		for _, st := range steps {
			st = StripControl(st)
			if u := LeadingURL(st); u != "" {
				st = Ref(u)
			}
			ref := refPattern.FindString(st)
			if st == "" || ref != "" && has[ref] {
				continue
			}
			has[ref] = true
			add = append(add, "- [ ] "+st)
		}
		if len(add) == 0 {
			return nil, nil
		}
		insertAt, before := -1, -1
		notesAt := slices.IndexFunc(lines, isNotes)
		for i, m := range stepLines(lines) {
			if st := parseStep(m); next && st.Kind != PRStep && !st.Ticked {
				before = i
				break
			}
			insertAt = i
		}
		switch {
		case before >= 0:
			return slices.Insert(lines, before, add...), nil
		case insertAt >= 0:
			return slices.Insert(lines, insertAt+1, add...), nil
		case notesAt >= 0:
			out := append([]string{lines[0], ""}, add...)
			out = append(out, "")
			return append(out, lines[notesAt:]...), nil
		default:
			return append(append(lines, ""), add...), nil
		}
	})
}

func (s Store) Tick(name string, target int) error {
	return s.update(name, func(lines []string) ([]string, error) {
		n := 0
		for i, m := range stepLines(lines) {
			if n++; n != target {
				continue
			}
			if refPattern.MatchString(m[2]) {
				return nil, fmt.Errorf("step %d is a PR; it ticks itself once merged", target)
			}
			if m[1] == " " {
				lines[i] = "- [x] " + m[2]
			} else {
				lines[i] = "- [ ] " + m[2]
			}
			return lines, nil
		}
		return nil, fmt.Errorf("no step %d", target)
	})
}

func (s Store) Link(name string, target int, ref string) error {
	return s.update(name, func(lines []string) ([]string, error) {
		n, at, text := 0, -1, ""
		var dupes []int
		for i, m := range stepLines(lines) {
			if n++; n == target {
				at, text = i, m[2]
				continue
			}
			if refPattern.FindString(m[2]) == ref {
				dupes = append(dupes, i)
			}
		}
		if at < 0 {
			return nil, fmt.Errorf("no step %d", target)
		}
		if refPattern.MatchString(text) {
			return nil, fmt.Errorf("step %d is already a PR", target)
		}
		lines[at] = "- [ ] " + ref
		for _, i := range slices.Backward(dupes) {
			lines = slices.Delete(lines, i, i+1)
		}
		return lines, nil
	})
}

func (s Store) Note(name, text string) error {
	text = StripControl(text)
	if !datedNote.MatchString(text) {
		text = time.Now().Format(time.DateOnly) + " " + text
	}
	unlock, err := s.lock(name)
	if err != nil {
		return err
	}
	defer unlock()
	f, err := os.OpenFile(s.File(name), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "- %s\n", text)
	return errors.Join(err, f.Close())
}
