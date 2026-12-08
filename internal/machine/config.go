package machine

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
	"github.com/ken8203/cairn/internal/trail"
)

type Config struct {
	Agents   map[string]Agent `toml:"agents"`
	Dispatch Dispatch         `toml:"dispatch"`
	Machines []Entry          `toml:"machines"`
	Pools    []Pool           `toml:"pools"`
}

type Agent struct {
	Args []string `toml:"args"`
}

type Dispatch struct {
	Settings
	// Prompt is a new worker's first turn, {brief} standing for its brief's path on
	// the machine.
	Prompt string `toml:"prompt"`
}

// Settings are how a machine runs workers. A machine's own win over its pool's, which
// win over [dispatch]'s; an empty list still wins over one further out.
type Settings struct {
	Root   string   `toml:"root"`
	Wrap   []string `toml:"wrap"`
	Logins []string `toml:"logins"`
	// Cairn is read by the machine's shell, so ~ means its home there.
	Cairn string `toml:"cairn"`
}

func (s Settings) or(outer Settings) Settings {
	if s.Wrap == nil {
		s.Wrap = outer.Wrap
	}
	if s.Logins == nil {
		s.Logins = outer.Logins
	}
	s.Root = cmp.Or(s.Root, outer.Root)
	s.Cairn = cmp.Or(s.Cairn, outer.Cairn)
	return s
}

var defaults = Settings{Root: "~/code", Cairn: "cairn"}

// Entry is a machine as [[machines]] or a pool's list names it.
type Entry struct {
	Name string `toml:"name" json:"name"`
	SSH  string `toml:"ssh" json:"ssh"`
	Rex  string `toml:"rex" json:"rex"`
	// Settings come from config.toml alone, never from a pool's list.
	Settings `json:"-"`
}

type Pool struct {
	Name string `toml:"name"`
	List string `toml:"list"`
	Settings
}

func ReadConfig(file string) (Config, error) {
	var c Config
	md, err := toml.DecodeFile(file, &c)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err == nil {
		err = c.check(md.Undecoded())
	}
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", file, err)
	}
	return c, nil
}

func (c Config) check(unknown []toml.Key) error {
	if len(unknown) > 0 {
		return fmt.Errorf("unknown key %s", unknown[0])
	}
	if c.Dispatch.Prompt != "" && !strings.Contains(c.Dispatch.Prompt, briefMark) {
		return fmt.Errorf("[dispatch]: prompt has no %s", briefMark)
	}
	names := map[string]bool{}
	for _, m := range c.Machines {
		if err := checkEntry(m, names); err != nil {
			return fmt.Errorf("[[machines]]: %w", err)
		}
	}
	for _, p := range c.Pools {
		if err := checkName(p.Name, names); err != nil {
			return fmt.Errorf("[[pools]]: %w", err)
		}
		if p.Name == static {
			return fmt.Errorf("[[pools]]: the name %s is taken by [[machines]]", static)
		}
		if p.List == "" {
			return fmt.Errorf("[[pools]]: %s has no list command", p.Name)
		}
	}
	return nil
}

func checkName(name string, seen map[string]bool) error {
	if !trail.ValidName(name) {
		return fmt.Errorf("invalid name %q", name)
	}
	if seen[name] {
		return fmt.Errorf("%s is named twice", name)
	}
	seen[name] = true
	return nil
}

func checkEntry(e Entry, seen map[string]bool) error {
	if err := checkName(e.Name, seen); err != nil {
		return err
	}
	// ssh would read a destination like -oProxyCommand=… as an option.
	if strings.HasPrefix(e.SSH, "-") || strings.ContainsFunc(e.SSH, unicode.IsSpace) {
		return fmt.Errorf("%s: invalid ssh destination %q", e.Name, e.SSH)
	}
	return nil
}
