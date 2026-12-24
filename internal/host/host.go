package host

import (
	"bytes"
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

type host struct {
	name   string
	prefix string
	env    string
	key    func(id string) string
	tab    func() string
	label  func() string
	title  func(body string) string
	holds  func(body string) bool
	dir    func(body string) string
	panel  func(body string, w watch, close bool) error
	rename func(body, label string)
}

var hosts = []host{hc, rex}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func Sanitize(s string) string { return strings.Trim(unsafeName.ReplaceAllString(s, "-"), "-") }

func current() (host, string) {
	for _, h := range hosts {
		if id := os.Getenv(h.env); id != "" {
			return h, id
		}
	}
	return host{}, ""
}

func Pane() string {
	h, id := current()
	if id == "" {
		return ""
	}
	body := h.key(id)
	if body == "" {
		return ""
	}
	return h.prefix + "-" + body
}

func Name() string {
	h, _ := current()
	return h.name
}

func Tab() string {
	h, id := current()
	if id == "" {
		return ""
	}
	return h.tab()
}

func Label() string {
	h, id := current()
	if id == "" {
		return ""
	}
	return h.label()
}

func NamePanel(what string) {
	h, id := current()
	if id == "" || h.rename == nil {
		return
	}
	label := panelTitle
	if what != "" {
		label = panelPrefix + what
	}
	h.rename(h.key(id), label)
}

func isPanel(label string) bool {
	return label == panelTitle || strings.HasPrefix(label, panelPrefix)
}

// named is a tab's name, or empty for one still called by its number, as Herdr.app
// calls a tab nobody named.
func named(name string) string {
	if strings.Trim(name, "0123456789") == "" {
		return ""
	}
	return name
}

func Key(s string) string {
	if block, ok := strings.CutPrefix(s, "block:"); ok {
		s = rex.prefix + "-" + block
	}
	h, body, ok := lookup(hosts, s)
	if !ok || body == "" || body == "." || body == ".." || Sanitize(s) != s {
		return ""
	}
	if h.prefix != hc.prefix {
		return s
	}
	addr, suffix, full := strings.Cut(body, ".")
	if !hcAddress.MatchString(addr) || (full && (suffix == "" || suffix == "." || suffix == "..")) {
		return ""
	}
	if full {
		return s
	}
	out, err := cli("", "hc", "get", addr, "--json")
	var terminal struct {
		Address string `json:"address"`
	}
	if err != nil || json.Unmarshal(out, &terminal) != nil || terminal.Address != addr {
		return ""
	}
	if key := hcKey(addr); key != "" {
		return hc.prefix + "-" + key
	}
	return ""
}

func Title(key string) string { return title(hosts, key) }

func title(hs []host, key string) string {
	h, body, ok := lookup(hs, key)
	if !ok {
		return ""
	}
	return h.title(body)
}

func Holds(key string) bool {
	h, body, _ := lookup(hosts, key)
	return h.holds == nil || h.holds(body)
}

func Dir(key string) string {
	h, body, _ := lookup(hosts, key)
	if h.dir == nil {
		return ""
	}
	return h.dir(body)
}

func lineage() []int {
	out, err := cli("", "ps", "-A", "-o", "pid=,ppid=")
	if err != nil {
		return nil
	}
	parent := map[int]int{}
	for line := range strings.Lines(string(out)) {
		var pid, ppid int
		if _, err := fmt.Sscan(line, &pid, &ppid); err == nil {
			parent[pid] = ppid
		}
	}
	var pids []int
	for pid := os.Getpid(); pid > 1 && !slices.Contains(pids, pid); pid = parent[pid] {
		pids = append(pids, pid)
	}
	return pids
}

func lookup(hs []host, key string) (host, string, bool) {
	for _, h := range hs {
		if body, ok := strings.CutPrefix(key, h.prefix+"-"); ok {
			return h, body, true
		}
	}
	return host{}, "", false
}

func decode(out any, name string, args ...string) {
	if b, err := cli("", name, args...); err == nil {
		json.Unmarshal(b, out)
	}
}

var ErrNoPanel = errors.New("this terminal has no API to open it; run `cairn watch` in a split")

const panelTitle = "cairn"

const panelPrefix = panelTitle + " · "

const cliTimeout = 10 * time.Second

func Panel(cairn, home, key, dir, trail string, close bool) error {
	if key == "" {
		if h, _ := current(); h.panel == nil {
			return ErrNoPanel
		}
		if key = Pane(); key == "" {
			return fmt.Errorf("%s can't name this pane", Name())
		}
	}
	h, body, _ := lookup(hosts, key)
	if h.panel == nil {
		return ErrNoPanel
	}
	return h.panel(body, watch{cairn, home, key, dir, trail}, close)
}

type watch struct{ cairn, home, key, dir, trail string }

func (w watch) label() string {
	if w.trail == "" {
		return panelTitle
	}
	return panelPrefix + w.trail
}

func (w watch) argv() []string {
	argv := []string{w.cairn, "watch", w.key}
	if w.dir != "" {
		argv = append(argv, "--dir", w.dir)
	}
	return argv
}

func cli(stdin, name string, args ...string) ([]byte, error) {
	return command(nil, stdin, name+" "+args[0], name, args...)
}

// command is cli with its own environment, nil being this process's, and its own name
// for itself in an error.
func command(env []string, stdin, what, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cliTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := cmp.Or(strings.TrimSpace(stderr.String()), strings.TrimSpace(string(out)), err.Error())
		line, _, _ := strings.Cut(msg, "\n")
		return out, fmt.Errorf("%s: %s", what, line)
	}
	return out, nil
}
