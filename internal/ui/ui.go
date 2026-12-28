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

var ciMark = map[string]string{"pass": "\x1b[32m●\x1b[0m", "fail": "\x1b[31m✗\x1b[0m", "pending": "\x1b[33m◌\x1b[0m", "none": " "}

var settledStates = []string{"done", "error", "exited", "gone"}

var workerColor = map[string]string{"blocked": "1;33", "error": "31", "exited": "31", "working": "36", "done": "32"}

var stateStyle = map[string]struct{ label, color string }{
	"OPEN":    {"open", "48;2;31;136;61"},
	"MERGED":  {"merged", "48;2;130;80;223"},
	"CLOSED":  {"closed", "48;2;207;34;46"},
	"UNKNOWN": {"…", grayChip},
}

const grayChip = "48;2;89;99;110"

const (
	prRowChrome   = 23
	chipWidth     = 8
	hintGap       = 3
	minTitleWidth = 12
)

const barWidth = 10

const noteIndent = "         "

const (
	ownerTitleWidth   = 24
	statusStepWidth   = 32
	lsNameWidth       = 24
	lsNextWidth       = 60
	statusWorkerWidth = 60
)

type App struct {
	Sessions  session.Store
	Cache     github.Cache
	Workers   worker.Cache
	Title     func(pane string) string
	Dir       func(pane string) string
	Spawn     func(args ...string) error
	NamePanel func(what string)
	// OpenWorker shows a worker's session in the user's Rex app.
	OpenWorker func(w trail.Worker) error
	// ClearMarks takes a trail's closed questions off the terminals that asked them.
	ClearMarks func(trail string) error
	// WorkersRecord is what the panel tells its terminal, given blockedWorkers.
	WorkersRecord func(kind, message string) string
}

func Editor(file string) *exec.Cmd {
	argv := strings.Fields(cmp.Or(os.Getenv("EDITOR"), "vi"))
	return exec.Command(argv[0], append(argv[1:], file)...)
}

func (a App) Find(agent, pane, dir string) session.Found {
	return a.Sessions.Find(agent, pane, dir, a.Head)
}

func (a App) PanelTrail(pane, dir string) string { return a.findPane(pane, dir).Trail }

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

func (a App) Head(url string) string {
	p, _ := a.Cache.Read(url)
	return p.Head
}

func (a App) Show(f session.Found, width int) []string {
	b := a.load(f)
	a.refreshStale(b.key, nil, a.workers(b, false))
	a.Cache.Refresh(false, b.urls())
	a.read(b)
	a.readOwners(b)
	return render(b, width, nil).lines
}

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
		t := &TrailData{Name: b.name, Total: len(b.steps), NeedsYou: []NeedData{}, Steps: []StepData{}, Notes: []string{}}
		for _, n := range b.notes {
			t.Notes = append(t.Notes, trail.StripControl(strings.TrimPrefix(n, "- ")))
		}
		for _, n := range b.needs(time.Now()) {
			t.NeedsYou = append(t.NeedsYou, NeedData{Kind: n.kind, Text: n.text, Since: n.since, Host: n.worker.Host, Name: n.worker.Name})
		}
		for i, s := range b.steps {
			sd := StepData{N: i + 1, Kind: s.Kind, Done: s.done()}
			switch s.Kind {
			case trail.TextStep:
				sd.Text = trail.StripControl(s.Value)
			case trail.WorkerStep:
				sd.Text = s.workerLine(false)
				sd.Host, sd.Name = s.Worker.Host, s.Worker.Name
				sd.State, sd.Message, sd.Since = s.status.State, trail.StripControl(s.status.Message), s.status.Since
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
	Name     string     `json:"name"`
	Done     int        `json:"done"`
	Total    int        `json:"total"`
	NeedsYou []NeedData `json:"needs_you"`
	Steps    []StepData `json:"steps"`
	Notes    []string   `json:"notes"`
}

// NeedData is what waits on the user: a question asked on the trail, or a worker's, which
// has Host and Name.
type NeedData struct {
	Kind  string    `json:"kind"`
	Text  string    `json:"text,omitempty"`
	Since time.Time `json:"since,omitzero"`
	Host  string    `json:"host,omitempty"`
	Name  string    `json:"name,omitempty"`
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
	return PRData{Ref: trail.Ref(url), URL: url, Title: trail.StripControl(p.Title), State: state, CI: p.CI}
}

type step struct {
	trail.Step
	state  github.PR
	status worker.Status
}

func (s step) done() bool {
	if s.Kind == trail.PRStep {
		return s.state.Finished()
	}
	return s.Ticked
}

func (s step) workerLine(paint bool) string {
	status := s.status.State
	if status == "" {
		return s.Worker.String()
	}
	switch {
	case status == "working" || status == "idle":
		if !s.status.Since.IsZero() {
			status += " " + age(time.Since(s.status.Since))
		}
	case s.status.Message != "":
		status += ": " + trail.StripControl(s.status.Message)
	}
	if paint {
		status = s.statusColor() + status + "\x1b[0m"
	}
	return s.Worker.String() + "  " + status
}

func (s step) statusColor() string {
	return "\x1b[" + cmp.Or(workerColor[s.status.State], "2") + "m"
}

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

func (a App) loadSteps(name string) []step { return withoutState(a.Sessions.Trails.Read(name).Steps) }

func withoutState(steps []trail.Step) []step {
	ss := make([]step, len(steps))
	for i, s := range steps {
		ss[i].Step = s
	}
	return ss
}

func dim(s string) string  { return "\x1b[2m" + s + "\x1b[0m" }
func bold(s string) string { return "\x1b[1m" + s + "\x1b[0m" }

type view struct {
	lines   []string
	targets []target
	// workerKeys is each worker step's number, which its row under Needs you shows too, so
	// a worker that joins or leaves that list shifts no other row's.
	workerKeys map[trail.StepID]string
}

// target is what a row's digit key acts on: an openPR, an openWorker, a tickStep or a
// closeQuestion.
type target any

type openPR struct{ url string }

type closeQuestion struct{ text string }

// openWorker's step is ticked by its digit only after x.
type openWorker struct {
	worker trail.Worker
	tick   tickStep
}

type tickStep struct {
	id     trail.StepID
	ticked bool
}

type board struct {
	key, name string
	via       string
	place     session.Place
	steps     []step
	questions []trail.Question
	notes     []string
	touched   []string
	prs       map[string]github.PR
	owners    map[string]string
}

func (a App) load(f session.Found) *board {
	b := &board{key: f.Key, name: f.Trail, via: f.Via, place: f.Place, touched: a.Sessions.URLs(f.Key)}
	if b.name != "" {
		a.loadTrail(b)
	}
	return b
}

func (a App) loadTrail(b *board) {
	c := a.Sessions.Trails.Read(b.name)
	b.steps, b.questions, b.notes = withoutState(c.Steps), c.Questions, c.Notes
}

func (a App) gather(f session.Found, force bool) *board {
	b := a.load(f)
	a.refresh(force, b.urls(), a.workers(b, force))
	a.read(b)
	a.readOwners(b)
	return b
}

func (a App) refresh(force bool, urls []string, workers []trail.Worker) {
	var wg sync.WaitGroup
	wg.Go(func() { a.Workers.Refresh(force, workers) })
	a.Cache.Refresh(force, urls)
	wg.Wait()
}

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

func (a App) workers(b *board, all bool) []trail.Worker {
	var out []trail.Worker
	for _, s := range b.steps {
		if s.Kind == trail.WorkerStep && (all || s.Followed() || !a.Workers.Asked(s.Worker)) {
			out = append(out, s.Worker)
		}
	}
	return out
}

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
			status := a.Workers.Status(s.Worker)
			if s.Ticked && !slices.Contains(settledStates, status.State) {
				status = worker.Status{}
			}
			b.steps[i].status = status
		}
	}
}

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

func (v *view) key() string { return rowKey(len(v.targets)) }

func rowKey(n int) string {
	s := fmt.Sprintf("%2d", n)
	return s[len(s)-2:]
}

func (v *view) prLine(p github.PR, url string, width int, marker string, refWidth int, indent string, hints []string) {
	title := trail.StripControl(p.Title)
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
	mark := cmp.Or(ciMark[p.CI], " ")
	if p.Finished() {
		mark = dim("✓")
	}
	v.targets = append(v.targets, openPR{url})
	if width > 0 {
		rest := width - refWidth - prRowChrome - ansi.StringWidth(hint)
		if hint != "" {
			rest -= hintGap
		}
		title = ansi.Truncate(title, max(rest, minTitleWidth), "…")
	}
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

// render lays the trail out in its own order, or as the panel arranged it.
func render(b *board, width int, arranged *arrangement) *view {
	v := &view{workerKeys: map[trail.StepID]string{}}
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
		now := time.Now()
		needs, needsAt := b.needs(now), len(v.lines)
		if arranged != nil {
			for _, q := range b.questions {
				v.targets = append(v.targets, closeQuestion{q.Text})
			}
		}
		row := func(i int) {
			s := b.steps[i]
			marker := " "
			if i == next {
				marker = "\x1b[1;36m▶\x1b[0m"
			}
			if s.Kind != trail.PRStep {
				tick := tickStep{s.ID(), !s.Ticked}
				if s.Kind == trail.WorkerStep {
					v.targets = append(v.targets, openWorker{s.Worker, tick})
					v.workerKeys[s.ID()] = v.key()
				} else {
					v.targets = append(v.targets, tick)
				}
				v.stepLines(s, marker, width)
				return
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
		notes, older := b.notes, 0
		if arranged == nil {
			for i := range b.steps {
				row(i)
			}
			clear(v.workerKeys)
		} else {
			v.groupLines(b, arranged, row)
			if !arranged.allNotes {
				notes, older = latestNote(notes)
			}
		}
		if len(needs) > 0 {
			v.lines = slices.Insert(v.lines, needsAt, v.needLines(needs, now, width, arranged != nil)...)
		}

		if len(notes) > 0 {
			v.lines = append(v.lines, "", bold("Notes"))
			for _, n := range notes {
				v.lines = append(v.lines, noteLines(n, width)...)
			}
			if older > 0 {
				v.lines = append(v.lines, noteIndent+dim(fmt.Sprintf("%d older  n show", older)))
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

func (v *view) stepLines(s step, marker string, width int) {
	mark, text, paint := "☐ ", trail.StripControl(s.Value), func(l string) string { return l }
	if s.Kind == trail.WorkerStep {
		text = linkPRs(s.workerLine(!s.done()))
		paint = carryColor(s.statusColor())
	}
	if s.done() {
		mark, paint = dim("✓ "), dim
	}
	head := fmt.Sprintf(" %s %s %s", dim(v.key()), marker, mark)
	v.lines = append(v.lines, hang(head, text, width, paint)...)
}

// carryColor paints lines wrapped from one text in which color starts and lasts to the end.
func carryColor(color string) func(string) string {
	started := false
	return func(l string) string {
		if started {
			return color + l + "\x1b[0m"
		}
		if started = strings.Contains(l, color); started {
			l += "\x1b[0m"
		}
		return l
	}
}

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

func linkPRs(s string) string {
	return trail.ReplaceURLs(s, func(url string) string {
		return "\x1b]8;;" + url + "\x1b\\\x1b[4:4m" + shortRef(trail.Ref(url)) + "\x1b[24m\x1b]8;;\x1b\\"
	})
}

func noteLines(n string, width int) []string {
	date, text := trail.SplitNote(n)
	head := "  - "
	if date != "" {
		head = "  " + dim(date[len(date)-len("01-02"):]) + "  "
	}
	return hang(head, linkPRs(text), width, func(s string) string { return s })
}

// hang wraps text beside head, painting each line on its own, since a view may show only
// some of them.
func hang(head, text string, width int, paint func(string) string) []string {
	indent := ansi.StringWidth(head)
	if width > indent+minTitleWidth {
		text = ansi.Wrap(text, width-indent, "")
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.Repeat(" ", indent) + paint(l)
	}
	lines[0] = head + lines[0][indent:]
	return lines
}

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

func isFinished(ss []step) bool {
	_, total, next := progress(ss)
	return total > 0 && next == nil
}

// Left names the steps and questions still open, going by cached PR states.
func (a App) Left(c trail.Content) string {
	ss := a.withStates(withoutState(c.Steps))
	var left []string
	if !isFinished(ss) {
		for _, s := range ss {
			switch {
			case s.done():
			case s.Kind == trail.PRStep:
				left = append(left, trail.Ref(s.Value))
			case s.Kind == trail.WorkerStep:
				left = append(left, s.Worker.String())
			default:
				left = append(left, strconv.Quote(trail.StripControl(s.Value)))
			}
		}
		if len(ss) == 0 {
			left = append(left, "it has no steps")
		}
	}
	for _, q := range c.Questions {
		left = append(left, "the question "+strconv.Quote(q.Text))
	}
	return strings.Join(left, ", ")
}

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

func (a App) Statusline(f session.Found) string {
	b := a.load(f)
	a.refreshStale(b.key, b.urls(), a.workers(b, false))
	a.read(b)

	if b.name != "" {
		finished, total, next := progress(b.steps)
		s := fmt.Sprintf("%s %d/%d", b.name, finished, total)
		if n := len(b.needs(time.Now())); n > 0 {
			s += " " + urgent(fmt.Sprintf("⚠ %d", n))
		}
		switch {
		case next == nil:
		case next.Kind == trail.PRStep:
			s += " · ▶ " + withMark(shortRef(trail.Ref(next.Value)), next.state.CI)
		case next.Kind == trail.WorkerStep:
			s += " · ▶ " + ansi.Truncate(next.workerLine(true), statusWorkerWidth, "…")
		default:
			s += " · ▶ " + ansi.Truncate(trail.StripControl(next.Value), statusStepWidth, "")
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

func (a App) summary(name string) string {
	steps := a.loadSteps(name)
	finished, total, next := progress(a.withStates(steps))
	s := fmt.Sprintf("%d/%d steps done", finished, total)
	switch {
	case next == nil:
	case next.Kind == trail.PRStep:
		s += ", next " + trail.Ref(next.Value)
	default:
		s += ", next " + strconv.Quote(trail.StripControl(next.Value))
	}
	return s
}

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
		stepsOf[name] = a.loadSteps(name)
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
		ss := a.withStates(stepsOf[name])
		done, total, next := progress(ss)
		if !all && isFinished(ss) {
			hidden++
			continue
		}
		var desc string
		switch {
		case next == nil:
		case next.Kind == trail.PRStep:
			desc = "▶ " + ansi.Truncate(shortRef(trail.Ref(next.Value))+" "+trail.StripControl(next.state.Title), lsNextWidth, "")
		default:
			desc = "▶ " + ansi.Truncate(trail.StripControl(next.Value), lsNextWidth, "")
		}
		suffix := ""
		if n := attached[name]; n > 0 {
			suffix = "  " + dim(fmt.Sprintf("%d session(s)", n))
		}
		fmt.Fprintf(&b, "\x1b[1m%-*s\x1b[0m %5s  %s%s\n", lsNameWidth, name, fmt.Sprintf("%d/%d", done, total), desc, suffix)
	}
	if hidden > 0 {
		fmt.Fprintln(&b, dim(fmt.Sprintf("finished trails hidden: %d (`cairn ls --all` shows them)", hidden)))
	}
	return b.String()
}

func (a App) paneTitles(panes []string) map[string]string {
	titles := make([]string, len(panes))
	var wg sync.WaitGroup
	for i, pane := range panes {
		wg.Go(func() { titles[i] = trail.StripControl(a.Title(pane)) })
	}
	wg.Wait()
	out := map[string]string{}
	for i, pane := range panes {
		out[pane] = titles[i]
	}
	return out
}
