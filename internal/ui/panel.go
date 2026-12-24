package ui

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/cli/go-gh/v2/pkg/browser"
	"github.com/ken8203/cairn/internal/trail"
)

const keysHelp = "1-9 open/tick · d done · e edit · r refresh · q close"

type panel struct {
	app           App
	target, title string
	dir           string
	b             *board
	v             *view
	clock         string
	top           int
	width, height int
	all           bool
	listed        map[string]bool
	named         string
	reported      string
	clearing      sync.WaitGroup
	gen           int
	err           error
}

type (
	refreshedMsg struct {
		gen int
		b   *board
	}
	cachedMsg struct{ b *board }
	tickMsg   struct{ gen int }
	editedMsg struct{}
)

func (a App) Watch(pane, dir string) error {
	m := &panel{app: a, target: pane, dir: dir, title: trail.StripControl(a.Title(pane)), v: &view{}}
	_, err := tea.NewProgram(m).Run()
	fmt.Print(altScrollOff)
	if m.reported != "" {
		fmt.Print(a.WorkersRecord("", ""))
	}
	m.clearing.Wait()
	return cmp.Or(err, m.err)
}

// The panel leaves the mouse to the terminal, so clicks, links and selection keep working;
// alternate scroll mode turns the wheel into arrow keys instead.
const (
	altScrollOn  = "\x1b[?1007h"
	altScrollOff = "\x1b[?1007l"
)

func (m *panel) Init() tea.Cmd { return tea.Batch(tea.Raw(altScrollOn), m.cached(), m.refresh(false)) }

func (m *panel) cached() tea.Cmd {
	target, dir, a := m.target, m.dir, m.app
	return func() tea.Msg {
		b := a.load(a.findPane(target, dir))
		a.read(b)
		return cachedMsg{b}
	}
}

func (m *panel) refresh(force bool) tea.Cmd {
	m.gen++
	gen, target, dir, a := m.gen, m.target, m.dir, m.app
	return func() tea.Msg {
		return refreshedMsg{gen, a.gather(a.findPane(target, dir), force)}
	}
}

func (m *panel) interval() time.Duration {
	if slices.ContainsFunc(m.b.steps, step.Followed) {
		return m.app.Workers.TTL
	}
	return m.app.Cache.TTL
}

func (m *panel) layout() {
	if m.b != nil {
		if m.listed == nil {
			m.listed = map[string]bool{}
		}
		for _, s := range m.b.steps {
			if !s.done() {
				m.listed[s.Value] = true
			}
		}
		var fold func(step) bool
		if !m.all {
			fold = func(s step) bool { return s.done() && !m.listed[s.Value] }
		}
		m.v = render(m.b, m.width, true, fold)
	}
	m.scroll(0)
}

const (
	frameLines = 3
	minRoom    = 3
)

func (m *panel) room() int { return max(m.height-frameLines, minRoom) }

func (m *panel) scroll(by int) {
	m.top = max(0, min(m.top+by, len(m.v.lines)-m.room()))
}

func (m *panel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
	case cachedMsg:
		if m.b == nil {
			m.b = msg.b
			m.layout()
			return m, m.name()
		}
	case refreshedMsg:
		if msg.gen == m.gen {
			m.b, m.clock = msg.b, time.Now().Format("15:04")
			m.layout()
			return m, tea.Batch(m.name(), m.report(), tea.Tick(m.interval(), func(time.Time) tea.Msg { return tickMsg{msg.gen} }))
		}
	case tickMsg:
		if msg.gen == m.gen {
			return m, m.refresh(false)
		}
	case editedMsg:
		m.clearMarks()
		return m, m.refresh(false)
	case tea.KeyPressMsg:
		return m, m.key(msg.String())
	}
	return m, nil
}

func (m *panel) key(k string) tea.Cmd {
	switch k {
	case "q", "ctrl+c":
		return tea.Quit
	case "r":
		return m.refresh(true)
	case "d":
		m.all = !m.all
		if !m.all {
			m.listed = nil
		}
		m.layout()
	case "j", "down":
		m.scroll(1)
	case "k", "up":
		m.scroll(-1)
	case "e":
		if m.b == nil || m.b.name == "" {
			return nil
		}
		return tea.ExecProcess(Editor(m.app.Sessions.Trails.File(m.b.name)), func(error) tea.Msg { return editedMsg{} })
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		i := int(k[0] - '0')
		if i > len(m.v.targets) {
			return nil
		}
		switch picked := m.v.targets[i-1].(type) {
		case openPR:
			return func() tea.Msg {
				browser.New("", io.Discard, io.Discard).Browse(picked.url)
				return nil
			}
		case closeQuestion:
			_, err := m.app.Sessions.Trails.AnsweredWhole(m.b.name, picked.text)
			m.clearMarks()
			return m.edited(err)
		case tickStep:
			return m.edited(m.app.Sessions.Trails.SetStep(m.b.name, picked.id, picked.ticked))
		}
	}
	return nil
}

func (m *panel) clearMarks() {
	name := m.b.name
	m.clearing.Go(func() { m.app.ClearMarks(name) })
}

// edited shows the trail as a key just left it, ahead of the refresh.
func (m *panel) edited(err error) tea.Cmd {
	if err != nil {
		m.err = err
		return tea.Quit
	}
	m.app.loadTrail(m.b)
	m.app.read(m.b)
	m.layout()
	return m.refresh(false)
}

func (m *panel) View() tea.View {
	room, total := m.room(), len(m.v.lines)
	footer := keysHelp
	if total > room {
		footer = fmt.Sprintf("%d-%d/%d · j/k · %s", m.top+1, m.top+room, total, footer)
	}
	var b strings.Builder
	for _, l := range m.v.lines[m.top:min(m.top+room, total)] {
		b.WriteString(l + "\n")
	}
	clock := " · " + m.clock
	b.WriteString("\n" + dim(ansi.Truncate(cmp.Or(m.title, "this pane"), m.width-ansi.StringWidth(clock), "")+clock) + "\n")
	b.WriteString(dim(ansi.Truncate(footer, m.width, "")))
	v := tea.NewView(b.String())
	v.AltScreen = true
	return v
}

func (m *panel) name() tea.Cmd {
	what := ""
	if m.b.name != "" {
		done, total, _ := progress(m.b.steps)
		what = fmt.Sprintf("%s %d/%d", m.b.name, done, total)
	}
	if what == m.named || m.app.NamePanel == nil {
		return nil
	}
	m.named = what
	name := m.app.NamePanel
	return func() tea.Msg {
		name(what)
		return nil
	}
}

// report tells the panel's own terminal which workers need the user: they start to only
// by time passing, when no other cairn runs.
func (m *panel) report() tea.Cmd {
	if m.app.WorkersRecord == nil {
		return nil
	}
	var record string
	if kind, message := blockedWorkers(m.b.needs(time.Now())); kind != "" {
		record = m.app.WorkersRecord(kind, message)
	}
	if record == m.reported {
		return nil
	}
	m.reported = record
	return tea.Raw(cmp.Or(record, m.app.WorkersRecord("", "")))
}
