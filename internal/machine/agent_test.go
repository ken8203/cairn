package machine

import (
	"slices"
	"testing"
)

func TestCommand(t *testing.T) {
	c := config(t, `
[agents.codex]
args = ["exec", "--model={model}", "{effort}", "{brief}"]

[agents.bare]

[agents.quiet]
args = []

[agents.claude]
`)
	none := Config{}
	for _, tt := range []struct {
		config Config
		kind   string
		want   []string
	}{
		{none, "claude", []string{"claude", "--permission-mode", "auto", "--model", "m1", "--effort", "high"}},
		{none, "codex", []string{"codex", "--approve-for-me", "-m", "m1", "-c", "model_reasoning_effort=high"}},
		{c, "claude", []string{"claude", "--permission-mode", "auto", "--model", "m1", "--effort", "high"}},
		{c, "codex", []string{"codex", "exec", "--model=m1", "high", "{brief}"}},
		{c, "bare", []string{"bare"}},
		{c, "quiet", []string{"quiet"}},
	} {
		if got, err := tt.config.Command(tt.kind, "m1", "high"); err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%s = %q, %v", tt.kind, got, err)
		}
	}
	if _, err := c.Command("gemini", "m1", "high"); err == nil || err.Error() != `unknown agent kind "gemini"; add [agents.gemini] to config.toml` {
		t.Errorf("unknown kind: %v", err)
	}
}

func TestPrompt(t *testing.T) {
	if got := (Config{}).Prompt("/w/delegate/fix/brief.md"); got != "Read /w/delegate/fix/brief.md and follow it." {
		t.Errorf("default = %q", got)
	}
	c := config(t, "[dispatch]\nprompt = \"You are a worker. Read {brief}. Again: {brief}\"")
	if got := c.Prompt("/b.md"); got != "You are a worker. Read /b.md. Again: /b.md" {
		t.Errorf("template = %q", got)
	}
}
