package ui

import (
	"fmt"
	"strings"

	"github.com/ken8203/cairn/internal/trail"
)

type group int

const (
	inProgress group = iota
	upNext
	finished
	groupCount
)

func (s step) group() group {
	switch {
	case s.done():
		return finished
	case s.Kind == trail.WorkerStep, s.Kind == trail.PRStep && s.state.State == "OPEN":
		return inProgress
	}
	return upNext
}

func (s step) stateKnown() bool { return s.Kind != trail.PRStep || s.state.State != "UNKNOWN" }

// arrangement is how the panel lays out a trail: placed keeps each row it has shown in its
// group, whatever becomes of the step, until d folds the finished ones.
type arrangement struct {
	trail             string
	placed            map[trail.StepID]group
	allDone, allNotes bool
}

func (a *arrangement) place(name string, steps []step) (rows [groupCount][]int) {
	if a.placed == nil || a.trail != name {
		a.trail, a.placed = name, map[trail.StepID]group{}
	}
	for i, s := range steps {
		g, ok := a.placed[s.ID()]
		if !ok {
			g = s.group()
			if s.stateKnown() && (g != finished || a.allDone) {
				a.placed[s.ID()] = g
			}
		}
		rows[g] = append(rows[g], i)
	}
	return rows
}

func (a *arrangement) toggleDone() {
	a.allDone = !a.allDone
	if !a.allDone {
		clear(a.placed)
	}
}

// latestNote is the lines of the last note, which someone may have written over several,
// and how many notes come before it.
func latestNote(lines []string) (latest []string, older int) {
	at := 0
	for i, l := range lines {
		if i > 0 && strings.HasPrefix(l, "- ") {
			at = i
			older++
		}
	}
	return lines[at:], older
}

func (v *view) groupLines(b *board, arranged *arrangement, row func(int)) {
	above := false
	for g, rows := range arranged.place(b.name, b.steps) {
		if len(rows) == 0 {
			continue
		}
		if above {
			v.lines = append(v.lines, "")
		}
		above = true
		switch group(g) {
		case inProgress:
			v.lines = append(v.lines, bold("In progress"))
		case upNext:
			v.lines = append(v.lines, bold("Next"))
		case finished:
			done, does := 0, "show"
			for _, i := range rows {
				if b.steps[i].done() {
					done++
				}
			}
			if arranged.allDone {
				does = "hide"
			}
			v.lines = append(v.lines, dim(fmt.Sprintf("✓ %d done  d %s", done, does)))
			if !arranged.allDone {
				continue
			}
		}
		for _, i := range rows {
			row(i)
		}
	}
}
