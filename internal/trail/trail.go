// Package trail reads and edits trail files:
//
//	# name
//
//	- [ ] owner/repo#123        PR step: done once GitHub says merged or closed
//	- [ ] release api 5.7       free-text step: ticked by hand
//	- [ ] worker devbox/flags   worker step: follows an agent's live status, ticked by hand
//
//	## Needs you                a question for the user, only while one is open
//
//	- 2026-11-03T10:00:00+08:00 may I merge owner/repo#123?
//
//	## Notes
//
//	- 2026-11-02 free text
package trail

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

func LeadingURLs(s string) []string {
	var urls []string
	for {
		url := LeadingURL(s)
		if url == "" {
			return urls
		}
		urls = append(urls, url)
		rest := s[len(url):]
		if s = strings.TrimLeft(rest, " ,"); s == rest {
			return urls
		}
	}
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
	return Lock(lockFile(s.Dir, name))
}

func lockFile(dir, name string) string { return filepath.Join(dir, "."+name+".lock") }

func Lock(file string) (unlock func(), err error) {
	for {
		f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			f.Close()
			return nil, err
		}
		// flock locks the open file, not its path: a waiter may get one that Discard deleted.
		held, heldErr := f.Stat()
		now, nowErr := os.Stat(file)
		if heldErr == nil && nowErr == nil && os.SameFile(held, now) {
			return func() { f.Close() }, nil
		}
		f.Close()
		if err := errors.Join(heldErr, nowErr); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
}

// Hold creates the trail if it is missing and locks it, so Remove waits for unlock.
func (s Store) Hold(name string) (unlock func(), err error) {
	if _, err := s.Create(name); err != nil {
		return nil, err
	}
	if unlock, err = s.lock(name); err != nil {
		return nil, err
	}
	// Again, as a Remove may have finished in between.
	if _, err := s.Create(name); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// Discard deletes dir/name+ext and its lock file, under that lock, once before returns nil.
func Discard(dir, name, ext string, before func() error) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	lock := lockFile(dir, name)
	unlock, err := Lock(lock)
	if err != nil {
		return err
	}
	defer unlock()
	if err := before(); err != nil {
		return err
	}
	for _, file := range []string{filepath.Join(dir, name+ext), lock} {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Remove deletes a trail once check, which sees it under its lock, returns nil.
func (s Store) Remove(name string, check func(Content) error) error {
	if err := s.Check(name); err != nil {
		return err
	}
	return Discard(s.Dir, name, ".md", func() error {
		lines, err := s.lines(name)
		if err != nil {
			return err
		}
		return check(parse(lines))
	})
}

// Check errors unless name is a trail; a valid one is safe to build a path from.
func (s Store) Check(name string) error {
	// Not a stat, which on a case-insensitive filesystem finds a trail under another name,
	// one that its sessions don't have.
	if !ValidName(name) || !slices.Contains(s.Names(), name) {
		return noTrail(name)
	}
	return nil
}

func noTrail(name string) error { return fmt.Errorf("%s: no such trail", name) }

func (s Store) lines(name string) ([]string, error) {
	lines, err := readLines(s.File(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, noTrail(name)
	}
	return lines, err
}

func (s Store) update(name string, edit func([]string) ([]string, error)) error {
	unlock, err := s.lock(name)
	if err != nil {
		return err
	}
	defer unlock()
	return s.rewrite(name, edit)
}

// rewrite is update for a caller that holds the lock.
func (s Store) rewrite(name string, edit func([]string) ([]string, error)) error {
	lines, err := s.lines(name)
	if err != nil {
		return err
	}
	if lines, err = edit(lines); err != nil || lines == nil {
		return err
	}
	return WriteAtomic(s.File(name), []byte(strings.Join(lines, "\n")+"\n"))
}

func WriteAtomic(file string, data []byte) error {
	return Replace(file, 0o644, bytes.NewReader(data))
}

// Replace writes beside file and renames into place, so a link there is replaced rather
// than followed.
func Replace(file string, mode fs.FileMode, data io.Reader) error {
	// CreateTemp makes it readable by its owner alone.
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".tmp-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, data)
	err = errors.Join(err, tmp.Chmod(mode), tmp.Close())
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
	// Nth is how many steps before it have the same Value.
	Nth int
}

// StepID still names a step once others join the trail.
type StepID struct {
	Value string
	Nth   int
}

func (s Step) ID() StepID { return StepID{s.Value, s.Nth} }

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

const (
	notesHeading = "## Notes"
	needsHeading = "## Needs you"
)

func isNotes(line string) bool { return strings.HasPrefix(line, notesHeading) }

// needsSection is the lines of the Needs you section, heading included, or the empty
// range where it would go.
func needsSection(lines []string) (start, end int) {
	start = slices.IndexFunc(lines, func(l string) bool { return isNotes(l) || strings.TrimSpace(l) == needsHeading })
	if start < 0 {
		return len(lines), len(lines)
	}
	if isNotes(lines[start]) {
		return start, start
	}
	next := slices.IndexFunc(lines[start+1:], func(l string) bool { return strings.HasPrefix(l, "## ") })
	if next < 0 {
		return start, len(lines)
	}
	return start, start + 1 + next
}

func stepLines(lines []string) iter.Seq2[int, []string] {
	return func(yield func(int, []string) bool) {
		needs, end := needsSection(lines)
		for i, line := range lines {
			if isNotes(line) {
				return
			}
			if needs <= i && i < end {
				continue
			}
			if m := stepLine.FindStringSubmatch(line); m != nil && !yield(i, m) {
				return
			}
		}
	}
}

// Content is one reading of a trail.
type Content struct {
	Steps     []Step
	Questions []Question
	Notes     []string
}

func (s Store) Load(name string) (steps []Step, notes []string) {
	c := s.Read(name)
	return c.Steps, c.Notes
}

func (s Store) Read(name string) Content {
	lines, _ := readLines(s.File(name))
	return parse(lines)
}

func parse(lines []string) (c Content) {
	for _, m := range matches(lines) {
		c.Steps = append(c.Steps, m.Step)
	}
	for _, q := range openQuestions(lines) {
		c.Questions = append(c.Questions, q.Question)
	}
	if at := slices.IndexFunc(lines, isNotes); at >= 0 {
		for _, line := range lines[at+1:] {
			if strings.TrimSpace(line) != "" {
				c.Notes = append(c.Notes, StripControl(line))
			}
		}
	}
	return c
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
	unlock, err := s.Hold(name)
	if err != nil {
		return err
	}
	defer unlock()
	return s.rewrite(name, func(lines []string) ([]string, error) {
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
		sectionsAt, _ := needsSection(lines)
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
		case sectionsAt < len(lines):
			return slices.Insert(lines, sectionsAt, append(add, "")...), nil
		default:
			return append(append(lines, ""), add...), nil
		}
	})
}

type Row struct {
	N    int
	Text string
}

type match struct {
	Step
	n, line int
}

func (m match) row() Row { return Row{N: m.n, Text: StripControl(m.Value)} }

func (m match) name() string {
	if m.Kind == WorkerStep {
		return m.Worker.String()
	}
	return StripControl(m.Value)
}

func matches(lines []string) []match {
	var rows []match
	same := map[string]int{}
	for i, m := range stepLines(lines) {
		st := parseStep(m)
		st.Nth = same[st.Value]
		same[st.Value]++
		rows = append(rows, match{Step: st, n: len(rows) + 1, line: i})
	}
	return rows
}

func listed(matches []match) string {
	var out []string
	for _, m := range matches {
		out = append(out, fmt.Sprintf("%d %q", m.n, m.Value))
	}
	return strings.Join(out, ", ")
}

func find(lines []string, step string, pending func(Step) bool) (match, error) {
	rows := matches(lines)
	if strings.Trim(step, "0123456789") == "" {
		n, _ := strconv.Atoi(step)
		if n < 1 || n > len(rows) {
			return match{}, fmt.Errorf("no step %s", step)
		}
		return rows[n-1], nil
	}
	var whole, part, workers []match
	for _, r := range rows {
		switch {
		case r.Kind == PRStep:
		case r.name() == step:
			whole = append(whole, r)
		case r.Kind == WorkerStep && strings.Contains(r.Value, step):
			workers = append(workers, r)
		case r.Kind == TextStep && strings.Contains(r.name(), step):
			part = append(part, r)
		}
	}
	strict := pending == nil
	found := whole
	if len(found) == 0 && !strict {
		found = part
	}
	switch {
	case len(found) == 0 && len(part) > 0:
		return match{}, fmt.Errorf("no step %q; link takes a step's whole text: %s", step, listed(part))
	case len(found) == 0 && len(workers) > 0:
		return match{}, fmt.Errorf("no step %q; name a worker as <host>/<name>: %s", step, listed(workers))
	case len(found) == 0:
		return match{}, fmt.Errorf("no step %q", step)
	case strict && len(found) > 1:
		return match{}, fmt.Errorf("%q is on several steps, link one by its number: %s", step, listed(found))
	case slices.ContainsFunc(found, func(r match) bool { return r.name() != found[0].name() }):
		return match{}, fmt.Errorf("%q matches several steps: %s", step, listed(found))
	case strict:
		return found[0], nil
	}
	return found[max(0, slices.IndexFunc(found, func(r match) bool { return pending(r.Step) }))], nil
}

func (m match) tick(lines []string, ticked bool) []string {
	box := "- [ ] "
	if ticked {
		box = "- [x] "
	}
	lines[m.line] = box + m.Value
	return lines
}

func (s Store) SetTicked(name, step string, ticked bool) (row Row, changed bool, err error) {
	err = s.update(name, func(lines []string) ([]string, error) {
		at, err := find(lines, step, func(st Step) bool { return st.Ticked != ticked })
		if err != nil {
			return nil, err
		}
		if at.Kind == PRStep {
			return nil, fmt.Errorf("step %d is a PR; it ticks itself once merged", at.n)
		}
		row = at.row()
		if changed = at.Ticked != ticked; !changed {
			return nil, nil
		}
		return at.tick(lines, ticked), nil
	})
	return row, changed, err
}

// SetStep ticks or unticks exactly that step, and does nothing once it is gone.
func (s Store) SetStep(name string, id StepID, ticked bool) error {
	return s.update(name, func(lines []string) ([]string, error) {
		rows := matches(lines)
		at := slices.IndexFunc(rows, func(r match) bool { return r.Kind != PRStep && r.ID() == id })
		if at < 0 {
			return nil, nil
		}
		return rows[at].tick(lines, ticked), nil
	})
}

func (s Store) Link(name, step, ref string) (row Row, err error) {
	err = s.update(name, func(lines []string) ([]string, error) {
		at, err := find(lines, step, nil)
		if err != nil {
			return nil, err
		}
		if at.Kind == PRStep {
			return nil, fmt.Errorf("step %d is already a PR", at.n)
		}
		row = at.row()
		var dupes []int
		for i, m := range stepLines(lines) {
			if i != at.line && refPattern.FindString(m[2]) == ref {
				dupes = append(dupes, i)
			}
		}
		lines[at.line] = "- [ ] " + ref
		for _, i := range slices.Backward(dupes) {
			lines = slices.Delete(lines, i, i+1)
			if i < at.line {
				row.N--
			}
		}
		return lines, nil
	})
	return row, err
}

func noteLine(text string) string {
	text = StripControl(text)
	if !datedNote.MatchString(text) {
		text = time.Now().Format(time.DateOnly) + " " + text
	}
	return "- " + text
}

func (s Store) Note(name, text string) error {
	unlock, err := s.lock(name)
	if err != nil {
		return err
	}
	defer unlock()
	line := noteLine(text)
	lines, err := s.lines(name)
	if err != nil {
		return err
	}
	// Written at the end of the file, it would join a last section of questions.
	if start, end := needsSection(lines); start < end && end == len(lines) {
		line = "\n" + notesHeading + "\n" + line
	}
	f, err := os.OpenFile(s.File(name), os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	return errors.Join(err, f.Close())
}
