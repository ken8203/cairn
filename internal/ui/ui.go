// Package ui lays out sessions' trails for the terminal: show, ls, the Claude Code
// statusline, and the panel.
package ui

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/ken8203/cairn/internal/github"
	"github.com/ken8203/cairn/internal/session"
	"github.com/ken8203/cairn/internal/trail"
	"github.com/ken8203/cairn/internal/worker"
)

// Not ✓: that marks a finished step.
var ciMark = map[string]string{"pass": "\x1b[32m●\x1b[0m", "fail": "\x1b[31m✗\x1b[0m", "pending": "\x1b[33m◌\x1b[0m", "none": " "}

// workerColor is how a worker's state is painted; others are dim. blocked is the one
// waiting on whoever reads this.
var workerColor = map[string]string{"blocked": "1;33", "error": "31", "exited": "31", "working": "36", "done": "32"}

// stateStyle is a PR state's chip: its label in white on GitHub's color for the state.
var stateStyle = map[string]struct{ label, color string }{
	"OPEN":    {"open", "48;2;31;136;61"},
	"MERGED":  {"merged", "48;2;130;80;223"},
	"CLOSED":  {"closed", "48;2;207;34;46"},
	"UNKNOWN": {"…", grayChip},
}

const grayChip = "48;2;89;99;110"

// A PR row's width besides its ref, title and hint, and the widest state chip.
const (
	prRowChrome   = 23
	chipWidth     = 8
	hintGap       = 3
	minTitleWidth = 12
)

// barWidth is how many cells a trail's progress bar takes.
const barWidth = 10

// The ✓ of collapsed finished steps lines up with the marks of the steps below it.
const markIndent = "      "

const (
	ownerTitleWidth = 24
	statusStepWidth = 32
	lsNameWidth     = 24
	lsNextWidth     = 60
	// A worker's status in the statusline, which a blocked one's question is part of.
	statusWorkerWidth = 60
)

// App is what the views read: sessions and their trails, and cached PR and worker state.
type App struct {
	Sessions session.Store
	Cache    github.Cache
	Workers  worker.Cache
	// Title is the title of the pane a stored key names, in whichever host it belongs to.
	Title func(pane string) string
	// Dir is the folder of the program in a pane, where its host knows it; nil knows none.
	Dir func(pane string) string
	// Spawn starts a detached `cairn <args>`, which runs background refreshes.
	Spawn func(args ...string) error
	// NamePanel labels the panel's pane after what it shows, where its host can; nil
	// can't.
	NamePanel func(what string)
}

// Editor is $EDITOR, or vi, opening file.
func Editor(file string) *exec.Cmd {
	argv := strings.Fields(cmp.Or(os.Getenv("EDITOR"), "vi"))
	return exec.Command(argv[0], append(argv[1:], file)...)
}

// Find is what the views show for the agent's session, else the pane's, else the folder
// dir; see session.Store.Find.
func (a App) Find(agent, pane, dir string) session.Found {
	return a.Sessions.Find(agent, pane, dir, a.Head)
}

// PanelTrail is the trail the panel shows for a pane, falling back to the folder dir.
func (a App) PanelTrail(pane, dir string) string { return a.findPane(pane, dir).Trail }

// findPane is what the panel shows for a pane: the trail of the session it last ran, else
// of the folder dir, else of the folder of the program in it.
func (a App) findPane(pane, dir string) session.Found {
	f := a.Find("", pane, dir)
	if f.Trail == "" && a.Dir != nil {
		if d := a.Dir(pane); d != "" && d != dir {
			if g := a.Find("", pane, d); g.Trail != "" {
				return g
			}
		}
	}
	return f
}

// Head is a PR's cached head branch, empty until fetched.
func (a App) Head(url string) string {
	p, _ := a.Cache.Read(url)
	return p.Head
}

// Show is a trail and the PRs its session touched as terminal lines, refreshing stale PRs
// first; width 0 leaves titles whole. Workers show as cached and are refreshed in the
// background, so a slow host holds nothing up.
func (a App) Show(f session.Found, width int) []string {
	b := a.load(f)
	a.refreshStale(b.key, nil, a.workers(b, false))
	a.Cache.Refresh(false, b.urls())
	a.read(b)
	a.readOwners(b)
	return render(b, width, nil).lines
}

// Data is a trail and the PRs its session touched as `cairn show --json` prints them,
// read from the cache alone; stale PRs and workers are refreshed in the background.
func (a App) Data(f session.Found) Data {
	b := a.load(f)
	a.refreshStale(b.key, b.urls(), a.workers(b, false))
	a.read(b)

	d := Data{PRs: []PRData{}}
	var untracked []string
	if b.name != "" {
		headOf := map[string]string{}
		for _, s := range b.steps {
			if s.Kind == trail.PRStep && s.state.Head != "" {
				headOf[repoOf(s.Value)+":"+s.state.Head] = s.Value
			}
		}
		t := &TrailData{Name: b.name, Total: len(b.steps), Steps: []StepData{}, Notes: []string{}}
		for _, n := range b.notes {
			t.Notes = append(t.Notes, trail.Clean(strings.TrimPrefix(n, "- ")))
		}
		for i, s := range b.steps {
			sd := StepData{N: i + 1, Kind: s.Kind, Done: s.done()}
			switch s.Kind {
			case trail.TextStep:
				sd.Text = trail.Clean(s.Value)
			case trail.WorkerStep:
				sd.Text = s.workerLine(false)
				sd.Host, sd.Name = s.Worker.Host, s.Worker.Name
				sd.State, sd.Message, sd.Since = s.status.State, trail.Clean(s.status.Message), s.status.Since
			case trail.PRStep:
				sd.PRData = prData(s.Value, s.state)
				if parent := headOf[repoOf(s.Value)+":"+s.state.Base]; s.state.Base != "" && parent != "" && parent != s.Value {
					sd.StackedOn = trail.Ref(parent)
				}
			}
			if sd.Done {
				t.Done++
			}
			t.Steps = append(t.Steps, sd)
		}
		d.Trail, d.Via = t, b.via
		for _, url := range b.touched {
			if !slices.ContainsFunc(b.steps, func(s step) bool { return s.Value == url }) {
				untracked = append(untracked, url)
			}
		}
	} else {
		untracked = b.touched
	}
	for _, url := range untracked {
		d.PRs = append(d.PRs, prData(url, b.prs[url]))
	}
	return d
}

// Data is what `cairn show --json` prints; Trail is nil for a session without one.
type Data struct {
	Trail *TrailData `json:"trail"`
	// Via is how the trail was found: session, pane or dir.
	Via string `json:"via,omitempty"`
	// PRs are those the session touched that aren't on its trail.
	PRs []PRData `json:"prs"`
}

type TrailData struct {
	Name  string     `json:"name"`
	Done  int        `json:"done"`
	Total int        `json:"total"`
	Steps []StepData `json:"steps"`
	Notes []string   `json:"notes"`
}

// StepData is a step: a text step's Text, a PR step's PR, or a worker step's worker,
// whose status is State, Message and Since, and as one line Text.
type StepData struct {
	N    int        `json:"n"`
	Kind trail.Kind `json:"kind"`
	Text string     `json:"text,omitempty"`
	Done bool       `json:"done"`
	PRData
	// StackedOn is the owner/repo#n of the step whose head is this PR's base.
	StackedOn string    `json:"stacked_on,omitempty"`
	Host      string    `json:"host,omitempty"`
	Name      string    `json:"name,omitempty"`
	Message   string    `json:"message,omitempty"`
	Since     time.Time `json:"since,omitzero"`
}

// PRData is a PR as owner/repo#n and its cached state: State is open, draft, merged,
// closed, or unknown until fetched; CI is none, pending, pass or fail.
type PRData struct {
	Ref   string `json:"ref,omitempty"`
	URL   string `json:"url,omitempty"`
	Title string `json:"title,omitempty"`
	State string `json:"state,omitempty"`
	CI    string `json:"ci,omitempty"`
}

func prData(url string, p github.PR) PRData {
	state := strings.ToLower(p.State)
	if p.State == "OPEN" && p.Draft {
		state = "draft"
	}
	return PRData{Ref: trail.Ref(url), URL: url, Title: trail.Clean(p.Title), State: state, CI: p.CI}
}

// step is a trail step with the cached state of its PR or worker, once read.
type step struct {
	trail.Step
	state  github.PR
	status worker.Status
}

// done is a PR step once GitHub says merged or closed, any other once ticked: a worker's
// status never ticks it.
func (s step) done() bool {
	if s.Kind == trail.PRStep {
		return s.state.Finished()
	}
	return s.Ticked
}

// workerLine is a worker step as `host/name  status`: how long a working or idle one has
// been so, else its state with its message. paint colors the status.
func (s step) workerLine(paint bool) string {
	status := s.status.State
	switch {
	case status == "working" || status == "idle":
		if !s.status.Since.IsZero() {
			status += " " + age(time.Since(s.status.Since))
		}
	case s.status.Message != "":
		status += ": " + trail.Clean(s.status.Message)
	}
	if paint {
		status = "\x1b[" + cmp.Or(workerColor[s.status.State], "2") + "m" + status + "\x1b[0m"
	}
	return s.Worker.String() + "  " + status
}

// age is d in its largest whole unit, as 12m, 3h or 2d.
func age(d time.Duration) string {
	const day = 24 * time.Hour
	d = max(d, 0) // a host's clock may run ahead
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < day:
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return fmt.Sprintf("%dd", d/day)
}

func shortRef(ref string) string {
	_, rest, _ := strings.Cut(ref, "/")
	return rest
}

// loadSteps reads a trail's steps, without PR or worker state yet, and its notes.
func (a App) loadSteps(name string) ([]step, []string) {
	ts, notes := a.Sessions.Trails.Load(name)
	ss := make([]step, len(ts))
	for i, s := range ts {
		ss[i].Step = s
	}
	return ss, notes
}

func dim(s string) string  { return "\x1b[2m" + s + "\x1b[0m" }
func bold(s string) string { return "\x1b[1m" + s + "\x1b[0m" }

// view is a session's trail as terminal lines, and what each number key acts on: a PR URL to
// open, or step:<n> to tick.
type view struct {
	lines   []string
	targets []string
}

// board is what a session shows, each file read once: its trail's steps and notes and how
// the trail was found, the PRs it touched, and once read, every PR's and worker's cached
// state and the other sessions on the PRs.
type board struct {
	key, name string
	via       string
	place     session.Place
	steps     []step
	notes     []string
	touched   []string
	prs       map[string]github.PR
	owners    map[string]string // pane titles of the other sessions that touched a PR
}

func (a App) load(f session.Found) *board {
	b := &board{key: f.Key, name: f.Trail, via: f.Via, place: f.Place, touched: a.Sessions.URLs(f.Key)}
	if b.name != "" {
		b.steps, b.notes = a.loadSteps(b.name)
	}
	return b
}

// gather loads a board for the panel, refreshing stale PRs and workers first, or all of
// them with force.
func (a App) gather(f session.Found, force bool) *board {
	b := a.load(f)
	a.refresh(force, b.urls(), a.workers(b, force))
	a.read(b)
	a.readOwners(b)
	return b
}

// refresh fetches the stale PRs and workers, or all with force, at the same time, so a
// slow host doesn't hold up GitHub.
func (a App) refresh(force bool, urls []string, workers []trail.Worker) {
	var wg sync.WaitGroup
	wg.Go(func() { a.Workers.Refresh(force, workers) })
	a.Cache.Refresh(force, urls)
	wg.Wait()
}

// urls are the PRs a session watches: those it touched and those on its trail.
func (b *board) urls() []string {
	urls := slices.Clone(b.touched)
	for _, s := range b.steps {
		if s.Kind == trail.PRStep {
			urls = append(urls, s.Value)
		}
	}
	slices.Sort(urls)
	return slices.Compact(urls)
}

// workers are those of the trail's worker steps to ask about: all of them, or those still
// followed. A ticked one is finished with, so as with a merged PR one answer is enough.
func (a App) workers(b *board, all bool) []trail.Worker {
	var out []trail.Worker
	for _, s := range b.steps {
		if s.Kind == trail.WorkerStep && (all || s.Followed() || !a.Workers.Asked(s.Worker)) {
			out = append(out, s.Worker)
		}
	}
	return out
}

// read fills a board with the cached state of its PRs and workers.
func (a App) read(b *board) {
	b.prs = map[string]github.PR{}
	for _, url := range b.urls() {
		b.prs[url] = a.Cache.Info(url)
	}
	for i, s := range b.steps {
		switch s.Kind {
		case trail.PRStep:
			b.steps[i].state = b.prs[s.Value]
		case trail.WorkerStep:
			b.steps[i].status = a.Workers.Status(s.Worker)
		}
	}
}

// readOwners names the other sessions that touched each trail PR this one didn't by the
// title of the pane each last ran in; a session whose pane is gone has no title and is
// left out.
func (a App) readOwners(b *board) {
	var want []string
	for _, s := range b.steps {
		if s.Kind == trail.PRStep && !slices.Contains(b.touched, s.Value) {
			want = append(want, s.Value)
		}
	}
	if len(want) == 0 {
		return
	}
	touchedBy := a.Sessions.TouchedBy()
	for url, keys := range touchedBy {
		touchedBy[url] = slices.DeleteFunc(keys, func(k string) bool { return k == b.key })
	}
	if !slices.ContainsFunc(want, func(url string) bool { return len(touchedBy[url]) > 0 }) {
		return
	}
	panes := a.Sessions.Panes()
	var need []string
	for _, url := range want {
		for _, other := range touchedBy[url] {
			if p := panes[other]; p != "" && !slices.Contains(need, p) {
				need = append(need, p)
			}
		}
	}
	titles := a.paneTitles(need)
	b.owners = map[string]string{}
	for _, url := range want {
		var names []string
		for _, other := range touchedBy[url] {
			if t := titles[panes[other]]; t != "" {
				names = append(names, ansi.Truncate(t, ownerTitleWidth, ""))
			}
		}
		b.owners[url] = strings.Join(names, ", ")
	}
}

// key is the number of the target just added, which is its step's `cairn done` number
// unless the panel folds finished steps away.
func (v *view) key() string {
	s := fmt.Sprintf("%2d", len(v.targets))
	return s[len(s)-2:]
}

func (v *view) prLine(p github.PR, url string, width int, marker string, refWidth int, indent string, hints []string) {
	title := trail.Clean(p.Title)
	style := stateStyle[p.State]
	if p.State == "OPEN" && p.Draft {
		style.label, style.color = "draft", grayChip
	}
	switch p.Review {
	case "APPROVED":
		hints = append(hints, "approved")
	case "CHANGES_REQUESTED":
		hints = append(hints, "changes requested")
	}
	if p.State == "OPEN" && p.CI == "fail" {
		hints = append(hints, "CI failing")
	}
	hint := strings.Join(hints, " · ")
	ref := shortRef(trail.Ref(url))
	// Open PRs show CI; merged or closed ones are finished steps, ticked like the rest.
	mark := cmp.Or(ciMark[p.CI], " ")
	if p.Finished() {
		mark = dim("✓")
	}
	v.targets = append(v.targets, url)
	if width > 0 {
		rest := width - refWidth - prRowChrome - ansi.StringWidth(hint)
		if hint != "" {
			rest -= hintGap
		}
		title = ansi.Truncate(title, max(rest, minTitleWidth), "…")
	}
	// OSC 8 links the ref, blue and underlined so it reads as one; an underline color
	// alone is too faint. A failing CI curls it red. Padding stays outside the link.
	underline := "4"
	if p.State == "OPEN" && p.CI == "fail" {
		underline = "4:3;58:5:1"
	}
	chip := fmt.Sprintf("\x1b[38;2;255;255;255;%sm %s \x1b[0m%*s", style.color, style.label, chipWidth-ansi.StringWidth(style.label)-2, "")
	line := fmt.Sprintf(" %s %s %s %s\x1b]8;;%s\x1b\\\x1b[34;%sm%s\x1b[24;59;39m\x1b]8;;\x1b\\%*s %s %s",
		dim(v.key()), marker, mark, indent, url, underline, ref, refWidth-ansi.StringWidth(indent+ref), "", chip, title)
	if hint != "" {
		line += "  " + dim(hint)
	}
	v.lines = append(v.lines, line)
}

func repoOf(url string) string {
	repo, _, _ := strings.Cut(trail.Ref(url), "#")
	return repo
}

// render lays a session's board out; width 0 leaves titles whole. The steps fold leaves
// out, nil for none, are counted on one line instead.
func render(b *board, width int, fold func(step) bool) *view {
	v := &view{}
	var untracked []string

	if b.name != "" {
		headOf := map[string]string{}
		next, done, refWidth := -1, 0, 0
		for i, s := range b.steps {
			if s.Kind == trail.PRStep {
				if s.state.Head != "" {
					headOf[repoOf(s.Value)+":"+s.state.Head] = s.Value
				}
				refWidth = max(refWidth, ansi.StringWidth(shortRef(trail.Ref(s.Value)))+2)
			}
			if s.done() {
				done++
			} else if next < 0 {
				next = i
			}
		}

		v.lines = append(v.lines, bold(b.name)+"  "+bar(done, len(b.steps))+"  "+dim(fmt.Sprintf("%d/%d", done, len(b.steps))))
		if b.via == "dir" {
			v.lines = append(v.lines, dim(fmt.Sprintf("found by folder: %s on %s — `cairn use %s` to join", filepath.Base(b.place.Dir), b.place.Branch, b.name)))
		}
		v.lines = append(v.lines, "")
		if fold == nil {
			fold = func(step) bool { return false }
		}
		folded := 0
		for _, s := range b.steps {
			if fold(s) {
				folded++
			}
		}
		if folded > 0 {
			v.lines = append(v.lines, markIndent+dim(fmt.Sprintf("✓ %d done  d show", folded)))
		}
		for i, s := range b.steps {
			if fold(s) {
				continue
			}
			marker := " "
			if i == next {
				marker = "\x1b[1;36m▶\x1b[0m"
			}
			if s.Kind != trail.PRStep {
				v.targets = append(v.targets, fmt.Sprintf("step:%d", i+1))
				text := trail.Clean(s.Value)
				if s.Kind == trail.WorkerStep {
					// A ticked step is dim all over, which a color inside would end.
					text = linkPRs(s.workerLine(!s.done()))
				}
				if s.done() {
					text = dim("✓ " + text)
				} else {
					text = "☐ " + text
				}
				line := fmt.Sprintf(" %s %s %s", dim(v.key()), marker, text)
				// A worker's message is as long as its program made it.
				if s.Kind == trail.WorkerStep && width > 0 {
					line = ansi.Truncate(line, width, "…")
				}
				v.lines = append(v.lines, line)
				continue
			}
			url, p := s.Value, s.state
			var indent string
			var hints []string
			if parent := headOf[repoOf(url)+":"+p.Base]; p.Base != "" && parent != "" && parent != url {
				indent = "└ "
				if p.State == "OPEN" && b.prs[parent].State == "MERGED" {
					hints = append(hints, "base merged, retarget")
				}
			}
			if slices.Contains(b.touched, url) {
				hints = append(hints, "this session")
			} else if others := b.owners[url]; others != "" {
				hints = append(hints, others)
			}
			v.prLine(p, url, width, marker, refWidth, indent, hints)
		}

		if len(b.notes) > 0 {
			v.lines = append(v.lines, "", bold("Notes"))
			for _, n := range b.notes {
				v.lines = append(v.lines, noteLines(n, width)...)
			}
		}
		for _, url := range b.touched {
			if !slices.ContainsFunc(b.steps, func(s step) bool { return s.Value == url }) {
				untracked = append(untracked, url)
			}
		}
	} else {
		untracked = b.touched
	}

	if len(untracked) > 0 {
		heading := "PRs touched in this session"
		if b.name != "" {
			heading = "Other " + heading
		}
		v.lines = append(v.lines, "", bold(heading))
		refWidth := 0
		for _, url := range untracked {
			refWidth = max(refWidth, ansi.StringWidth(shortRef(trail.Ref(url))))
		}
		for _, url := range untracked {
			v.prLine(b.prs[url], url, width, " ", refWidth, "", nil)
		}
	}
	if b.name == "" {
		v.lines = append(v.lines, "", dim("No trail yet. `cairn use <name>` starts one for this session."))
	}
	return v
}

// bar is a trail's progress as a bar of barWidth cells.
func bar(done, total int) string {
	n := 0
	if total > 0 {
		n = done * barWidth / total
	}
	var s string
	if n > 0 {
		s = "\x1b[36m" + strings.Repeat("▰", n) + "\x1b[0m"
	}
	if n < barWidth {
		s += dim(strings.Repeat("▱", barWidth-n))
	}
	return s
}

// linkPRs shortens the PR URLs in a line to repo#n, linked and underlined dotted.
func linkPRs(s string) string {
	return trail.ReplaceURLs(s, func(url string) string {
		return "\x1b]8;;" + url + "\x1b\\\x1b[4:4m" + shortRef(trail.Ref(url)) + "\x1b[24m\x1b]8;;\x1b\\"
	})
}

// noteLines lays a note out as its month and day, then its text wrapped beside them; width
// 0 leaves it whole.
func noteLines(n string, width int) []string {
	date, text := trail.SplitNote(n)
	head := "  - "
	if date != "" {
		head = "  " + dim(date[len(date)-len("01-02"):]) + "  "
	}
	text = linkPRs(text)
	indent := ansi.StringWidth(head)
	if width > indent+minTitleWidth {
		text = ansi.Wrap(text, width-indent, "")
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.Repeat(" ", indent) + lines[i]
	}
	lines[0] = head + lines[0][indent:]
	return lines
}

// progress counts a trail's finished steps and finds the first unfinished one.
func progress(ss []step) (finished, total int, next *step) {
	for i, s := range ss {
		if s.done() {
			finished++
		} else if next == nil {
			next = &ss[i]
		}
	}
	return finished, len(ss), next
}

// withStates reads each PR step's cached state.
func (a App) withStates(ss []step) []step {
	for i, s := range ss {
		if s.Kind == trail.PRStep {
			ss[i].state = a.Cache.Info(s.Value)
		}
	}
	return ss
}

func withMark(s, ci string) string {
	if m := ciMark[ci]; m != "" {
		return s + " " + m
	}
	return s
}

// Statusline is the trail, its progress and next step, or without a trail the open PRs
// its session touched. It answers from the cache and refreshes stale PRs and workers in
// the background.
func (a App) Statusline(f session.Found) string {
	b := a.load(f)
	a.refreshStale(b.key, b.urls(), a.workers(b, false))
	a.read(b)

	if b.name != "" {
		finished, total, next := progress(b.steps)
		s := fmt.Sprintf("%s %d/%d", b.name, finished, total)
		switch {
		case next == nil:
		case next.Kind == trail.PRStep:
			s += " · ▶ " + withMark(shortRef(trail.Ref(next.Value)), next.state.CI)
		case next.Kind == trail.WorkerStep:
			s += " · ▶ " + ansi.Truncate(next.workerLine(true), statusWorkerWidth, "…")
		default:
			s += " · ▶ " + ansi.Truncate(trail.Clean(next.Value), statusStepWidth, "")
		}
		return s
	}

	var segments []string
	for _, url := range b.touched {
		p := b.prs[url]
		if p.Finished() {
			continue
		}
		segments = append(segments, withMark(fmt.Sprintf("#%d", p.Number), p.CI))
	}
	if len(segments) == 0 {
		return ""
	}
	return "PR " + strings.Join(segments, " · ")
}

// Context tells an agent starting a session which trail it's on, how far along and
// what's next, from the cache alone. A session without a trail hears of the trail of its
// folder dir instead, and how to join it; without either it is empty.
func (a App) Context(key, dir string) string {
	if name := a.Sessions.Trail(key); name != "" {
		return fmt.Sprintf("cairn: this session is on trail %s, %s. Run `cairn` to see it; `cairn skills get cairn` has the guide.", name, a.summary(name))
	}
	name, at := a.Sessions.ResolveDir(dir, a.Head)
	if name == "" {
		return ""
	}
	return fmt.Sprintf("cairn: this folder's branch %s is on trail %s (%s). If you're continuing that work, run `cairn use %s`.", at.Branch, name, a.summary(name), name)
}

// summary is a trail's progress and next step, from the cache alone.
func (a App) summary(name string) string {
	steps, _ := a.loadSteps(name)
	finished, total, next := progress(a.withStates(steps))
	s := fmt.Sprintf("%d/%d steps done", finished, total)
	switch {
	case next == nil:
	case next.Kind == trail.PRStep:
		s += ", next " + trail.Ref(next.Value)
	default:
		s += ", next " + strconv.Quote(trail.Clean(next.Value))
	}
	return s
}

// refreshStale starts a background refresh, `cairn __refresh`, when any of the PRs or
// workers is stale, unless one for the session is running.
func (a App) refreshStale(key string, urls []string, workers []trail.Worker) {
	stale := slices.ContainsFunc(urls, func(u string) bool { return !a.Cache.Fresh(u) }) ||
		slices.ContainsFunc(workers, func(w trail.Worker) bool { return !a.Workers.Fresh(w) })
	if !stale || !a.Cache.TryLock(key) {
		return
	}
	args := append([]string{"__refresh", key}, urls...)
	for _, w := range workers {
		args = append(args, w.Step())
	}
	if a.Spawn(args...) != nil {
		a.Cache.Unlock(key)
	}
}

// Refresh fetches what's stale among items, each a PR URL or a worker step, as
// refreshStale hands them to `cairn __refresh`.
func (a App) Refresh(items []string) {
	var urls []string
	var workers []trail.Worker
	for _, item := range items {
		if w, ok := trail.ParseWorker(item); ok {
			workers = append(workers, w)
		} else {
			urls = append(urls, item)
		}
	}
	a.refresh(false, urls, workers)
}

// List is every trail with its progress and next step, most recently changed first.
// Finished ones, with steps and all of them done, are only counted unless all.
func (a App) List(all bool) string {
	names := a.Sessions.Trails.Names()
	if len(names) == 0 {
		return "No trails yet. `cairn use <name>` starts one.\n"
	}
	mtimes := map[string]time.Time{}
	for _, name := range names {
		if fi, err := os.Stat(a.Sessions.Trails.File(name)); err == nil {
			mtimes[name] = fi.ModTime()
		}
	}
	slices.SortStableFunc(names, func(a, b string) int { return mtimes[b].Compare(mtimes[a]) })
	stepsOf := map[string][]step{}
	var urls []string
	for _, name := range names {
		stepsOf[name], _ = a.loadSteps(name)
		for _, s := range stepsOf[name] {
			if s.Kind == trail.PRStep {
				urls = append(urls, s.Value)
			}
		}
	}
	a.Cache.Refresh(false, urls)

	attached := a.Sessions.Attached()
	var b strings.Builder
	hidden := 0
	for _, name := range names {
		finished, total, next := progress(a.withStates(stepsOf[name]))
		if !all && total > 0 && next == nil {
			hidden++
			continue
		}
		var desc string
		switch {
		case next == nil:
		case next.Kind == trail.PRStep:
			desc = "▶ " + ansi.Truncate(shortRef(trail.Ref(next.Value))+" "+trail.Clean(next.state.Title), lsNextWidth, "")
		default:
			desc = "▶ " + ansi.Truncate(trail.Clean(next.Value), lsNextWidth, "")
		}
		suffix := ""
		if n := attached[name]; n > 0 {
			suffix = "  " + dim(fmt.Sprintf("%d session(s)", n))
		}
		fmt.Fprintf(&b, "\x1b[1m%-*s\x1b[0m %5s  %s%s\n", lsNameWidth, name, fmt.Sprintf("%d/%d", finished, total), desc, suffix)
	}
	if hidden > 0 {
		fmt.Fprintln(&b, dim(fmt.Sprintf("finished trails hidden: %d (`cairn ls --all` shows them)", hidden)))
	}
	return b.String()
}

// paneTitles asks the hosts for every pane's title at once.
func (a App) paneTitles(panes []string) map[string]string {
	titles := make([]string, len(panes))
	var wg sync.WaitGroup
	for i, pane := range panes {
		wg.Go(func() { titles[i] = trail.Clean(a.Title(pane)) })
	}
	wg.Wait()
	out := map[string]string{}
	for i, pane := range panes {
		out[pane] = titles[i]
	}
	return out
}
