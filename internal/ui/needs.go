package ui

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/ken8203/cairn/internal/trail"
	"github.com/ken8203/cairn/internal/worker"
)

// Until then a blocked worker is its coordinator's to answer.
const coordinatorAnswers = 5 * time.Minute

const (
	needQuestion = "question"
	needWorker   = "worker"
	kindAuth     = "auth"
)

type need struct {
	kind   string
	text   string
	since  time.Time
	worker trail.Worker
	step   trail.StepID
	auth   bool
}

func waitsOnUser(s worker.Status, now time.Time) bool {
	return s.State == "blocked" &&
		(s.Kind == kindAuth || !s.Since.IsZero() && now.Sub(s.Since) >= coordinatorAnswers)
}

func (b *board) needs(now time.Time) []need {
	var out []need
	for _, q := range b.questions {
		out = append(out, need{kind: needQuestion, text: q.Text, since: q.Since})
	}
	for _, s := range b.steps {
		if s.Followed() && waitsOnUser(s.status, now) {
			out = append(out, need{
				kind: needWorker, text: trail.StripControl(s.status.Message), since: s.status.Since,
				worker: s.Worker, step: s.ID(), auth: s.status.Kind == kindAuth,
			})
		}
	}
	return out
}

func (n need) line() string {
	if n.kind == needWorker {
		return n.worker.String() + "  " + cmp.Or(n.text, "blocked")
	}
	return n.text
}

func urgent(s string) string { return "\x1b[" + workerColor["blocked"] + "m" + s + "\x1b[0m" }

func (v *view) needLines(needs []need, now time.Time, width int, keys bool) []string {
	lines := []string{urgent(fmt.Sprintf("Needs you (%d)", len(needs)))}
	for i, n := range needs {
		key, waited := "  ", ""
		if n.kind == needWorker {
			key = cmp.Or(v.workerKeys[n.step], key)
		} else if keys {
			key = rowKey(i + 1)
		}
		if !n.since.IsZero() {
			waited = age(now.Sub(n.since))
		}
		head := " " + dim(key) + " " + dim(fmt.Sprintf("%4s", waited)) + "  "
		lines = append(lines, hang(head, linkPRs(n.line()), width, urgent)...)
	}
	return append(lines, "")
}

// blockedWorkers is what the panel's own terminal reports: a program status kind and a
// message, both empty while no worker needs the user.
func blockedWorkers(needs []need) (kind, message string) {
	needs = slices.DeleteFunc(slices.Clone(needs), func(n need) bool { return n.kind != needWorker })
	if len(needs) == 0 {
		return "", ""
	}
	kind = "question"
	if slices.ContainsFunc(needs, func(n need) bool { return n.auth }) {
		kind = kindAuth
	}
	message = cmp.Or(needs[0].text, needs[0].worker.String())
	if more := len(needs) - 1; more > 0 {
		message += fmt.Sprintf(" (+%d more)", more)
	}
	return kind, message
}
