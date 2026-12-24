package trail

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Question is one only the user can answer. Since is zero when its line has no time.
type Question struct {
	Text  string
	Since time.Time
}

// QuestionText is the text as a question's line holds it.
func QuestionText(s string) string {
	spaced := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(StripControl(spaced)), " ")
}

func parseQuestion(line string) (Question, bool) {
	text := QuestionText(strings.TrimPrefix(line, "- "))
	if at, rest, ok := strings.Cut(text, " "); ok {
		if since, err := time.Parse(time.RFC3339, at); err == nil {
			return Question{Text: rest, Since: since}, true
		}
	}
	return Question{Text: text}, text != ""
}

type openQuestion struct {
	Question
	line int
}

func openQuestions(lines []string) []openQuestion {
	var open []openQuestion
	start, end := needsSection(lines)
	for i := start + 1; i < end; i++ {
		if q, ok := parseQuestion(lines[i]); ok {
			open = append(open, openQuestion{q, i})
		}
	}
	return open
}

func quoted(open []openQuestion) string {
	var out []string
	for _, q := range open {
		out = append(out, fmt.Sprintf("%q", q.Text))
	}
	return strings.Join(out, ", ")
}

func withNotes(lines []string) []string {
	if slices.ContainsFunc(lines, isNotes) {
		return lines
	}
	return append(lines, "", notesHeading)
}

// Ask opens a question, and reports false for one already open.
func (s Store) Ask(name, text string) (asked bool, err error) {
	text = QuestionText(text)
	if text == "" {
		return false, errors.New("a question needs a text")
	}
	err = s.update(name, func(lines []string) ([]string, error) {
		open := openQuestions(lines)
		if whole(open, text) >= 0 {
			return nil, nil
		}
		asked = true
		line := "- " + time.Now().Format(time.RFC3339) + " " + text
		if len(open) > 0 {
			return slices.Insert(lines, open[len(open)-1].line+1, line), nil
		}
		if start, end := needsSection(lines); start < end {
			return slices.Insert(lines, start+1, "", line), nil
		}
		lines = withNotes(lines)
		start, _ := needsSection(lines)
		return slices.Insert(lines, start, needsHeading, "", line, ""), nil
	})
	return asked, err
}

// Answered closes the question with this whole text, or the only one with it as a part,
// and keeps its text as a note.
func (s Store) Answered(name, text string) (Question, error) {
	closed, _, err := s.answered(name, func(open []openQuestion) (int, error) {
		return findQuestion(open, QuestionText(text))
	})
	return closed, err
}

// AnsweredWhole closes only the question with exactly this text, and reports false once
// it is gone.
func (s Store) AnsweredWhole(name, text string) (bool, error) {
	_, closed, err := s.answered(name, func(open []openQuestion) (int, error) { return whole(open, text), nil })
	return closed, err
}

func (s Store) answered(name string, pick func([]openQuestion) (int, error)) (q Question, closed bool, err error) {
	err = s.update(name, func(lines []string) ([]string, error) {
		open := openQuestions(lines)
		i, err := pick(open)
		if err != nil || i < 0 {
			return nil, err
		}
		q, closed = open[i].Question, true
		from, to := open[i].line, open[i].line+1
		if len(open) == 1 {
			from, to = needsSection(lines)
		}
		return append(withNotes(slices.Delete(lines, from, to)), noteLine("asked: "+q.Text)), nil
	})
	return q, closed, err
}

func whole(open []openQuestion, text string) int {
	return slices.IndexFunc(open, func(q openQuestion) bool { return q.Text == text })
}

func findQuestion(open []openQuestion, text string) (int, error) {
	if i := whole(open, text); i >= 0 {
		return i, nil
	}
	var part []openQuestion
	for _, q := range open {
		if strings.Contains(q.Text, text) {
			part = append(part, q)
		}
	}
	switch {
	case len(open) == 0:
		return 0, fmt.Errorf("no open question %q", text)
	case len(part) == 0:
		return 0, fmt.Errorf("no open question %q; open: %s", text, quoted(open))
	case slices.ContainsFunc(part, func(q openQuestion) bool { return q.Text != part[0].Text }):
		return 0, fmt.Errorf("%q matches several open questions: %s", text, quoted(part))
	}
	return whole(open, part[0].Text), nil
}
