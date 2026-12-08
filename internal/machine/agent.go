package machine

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	briefMark     = "{brief}"
	defaultPrompt = "Read " + briefMark + " and follow it."
)

var builtinArgs = map[string][]string{
	"claude": {"--permission-mode", "auto", "--model", "{model}", "--effort", "{effort}"},
	"codex":  {"--approve-for-me", "-m", "{model}", "-c", "model_reasoning_effort={effort}"},
}

// Command starts an agent of a kind: the program of that name with its arguments.
func (c Config) Command(kind, model, effort string) ([]string, error) {
	agent, configured := c.Agents[kind]
	args := agent.Args
	if args == nil {
		args = builtinArgs[kind]
	}
	if args == nil && !configured {
		return nil, fmt.Errorf("unknown agent kind %q; add [agents.%[1]s] to config.toml", kind)
	}
	fill := strings.NewReplacer("{model}", model, "{effort}", effort)
	command := []string{kind}
	for _, a := range args {
		command = append(command, fill.Replace(a))
	}
	return command, nil
}

func (c Config) Kinds() []string {
	if len(c.Agents) > 0 {
		return slices.Sorted(maps.Keys(c.Agents))
	}
	return slices.Sorted(maps.Keys(builtinArgs))
}

func (c Config) Prompt(brief string) string {
	return strings.ReplaceAll(cmp.Or(c.Dispatch.Prompt, defaultPrompt), briefMark, brief)
}
