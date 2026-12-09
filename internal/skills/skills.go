package skills

import (
	"embed"
	"fmt"
	"strings"
)

//go:embed guides/*.md
var guides embed.FS

var Topics = []struct{ Name, Summary string }{
	{"cairn", "how an agent uses cairn: trails, steps, notes, and what the hook records"},
	{"dispatch", "starting workers on other machines with `cairn worker`, and answering them"},
	{"setup", "setting cairn up step by step: install, `cairn setup`, `cairn doctor`, panel, workers"},
}

const fullMarker = "<!-- full -->\n"

func Get(topic string, full bool) (string, error) {
	b, err := guides.ReadFile("guides/" + topic + ".md")
	if err != nil {
		return "", fmt.Errorf("no guide for %q; see `cairn skills list`", topic)
	}
	short, rest, found := strings.Cut(string(b), fullMarker)
	if full {
		return short + rest, nil
	}
	if found {
		short += "Run `cairn skills get " + topic + " --full` for the rest.\n"
	}
	return short, nil
}
