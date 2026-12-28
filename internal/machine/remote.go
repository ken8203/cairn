package machine

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

// protocol is the version of the `cairn __machine` ops. Raise it when a change would
// make either end misread the other.
const protocol = 4

type version struct {
	Protocol int    `json:"protocol"`
	Version  string `json:"version,omitempty"`
}

const (
	sshTimeout = 20 * time.Second
	// gitTimeout is for what fetches, checks out or pushes.
	gitTimeout = 5 * time.Minute
)

// ssh's own failures exit 255, and a shell that can't find the program 127.
const (
	exitSSH      = 255
	exitNotFound = 127
)

// Serve answers `cairn __machine <op>`, which a coordinator's cairn runs over ssh. An op
// that takes input reads it as JSON from r, so none of it passes through the shell here.
func Serve(ownVersion string, args []string, r io.Reader, w io.Writer) error {
	var out any
	var err error
	switch strings.Join(args, " ") {
	case "version":
		out = version{Protocol: protocol, Version: ownVersion}
	case "load":
		out, err = measure()
	case "prepare":
		out, err = serve(r, prepare)
	case "mailbox":
		out, err = serve(r, createMailbox)
	case "put":
		out, err = serve(r, put)
	case "clear":
		out, err = serve(r, clearSignal)
	case "has":
		out, err = serve(r, has)
	case "collect":
		out, err = serve(r, collect)
	case "clean":
		out, err = serve(r, clean)
	case "scan":
		out, err = serve(r, scan)
	case "prune":
		out, err = serve(r, prune)
	case "survey":
		out, err = serve(r, survey)
	case "pack":
		return pack(r, w)
	case "unpack":
		return unpack(r)
	case "clone":
		out, err = serve(r, cloneRepo)
	case "trust":
		out, err = serve(r, trustFolders)
	case "tools":
		out, err = serve(r, tools)
	default:
		return errors.New("usage: cairn __machine version | load | prepare | mailbox | put | clear | has | collect | clean | scan | prune | survey | pack | unpack | clone | trust | tools")
	}
	if err != nil {
		return err
	}
	if err := json.MarshalWrite(w, out); err != nil {
		return err
	}
	_, err = fmt.Fprintln(w)
	return err
}

func serve[In, Out any](r io.Reader, op func(In) (Out, error)) (any, error) {
	var in In
	if err := json.UnmarshalRead(r, &in); err != nil {
		return nil, fmt.Errorf("input: %w", err)
	}
	return op(in)
}

// Checked is a machine whose cairn speaks this protocol, which the ops that change a
// machine need.
type Checked struct{ Machine }

func (m Machine) Check() (Checked, error) {
	if err := m.check(); err != nil {
		return Checked{}, err
	}
	return Checked{m}, nil
}

func (m *Machine) check() error {
	var v version
	if err := m.run(sshTimeout, "version", nil, &v); err != nil {
		return err
	}
	m.Version = trail.StripControl(v.Version)
	switch {
	case v.Protocol > protocol:
		return fmt.Errorf("upgrade cairn here: %s speaks protocol %d, this cairn %d", m.Name, v.Protocol, protocol)
	case v.Protocol < protocol:
		return fmt.Errorf("upgrade cairn on %s: it speaks protocol %d, this cairn %d", m.Name, v.Protocol, protocol)
	}
	return nil
}

func (m *Machine) call(op string, out any) error {
	if err := m.check(); err != nil {
		return err
	}
	return m.run(sshTimeout, op, nil, out)
}

func (m Machine) run(timeout time.Duration, op string, in, out any) error {
	var stdin []byte
	if in != nil {
		var err error
		if stdin, err = json.Marshal(in); err != nil {
			return err
		}
	}
	b, err := output(timeout, "", stdin, "ssh", m.sshArgs(op)...)
	if err == nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		return m.failure(op, err)
	}
	return nil
}

func (m Machine) sshArgs(op string) []string {
	return []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", m.SSH, "--", m.Cairn, "__machine", op}
}

func (m Machine) failure(op string, err error) error {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		switch {
		case exit.ExitCode() == exitSSH:
			return fmt.Errorf("ssh %s: %w", m.SSH, err)
		case exit.ExitCode() == exitNotFound:
			return fmt.Errorf("no cairn on %s: install it, or set `cairn` to its path in config.toml", m.Name)
		case strings.Contains(err.Error(), "unknown command '__machine'"):
			return fmt.Errorf("upgrade cairn on %s", m.Name)
		}
	}
	return fmt.Errorf("cairn __machine %s on %s: %w", op, m.Name, err)
}

func command(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	// Nobody is there to answer git's password prompt.
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	// A child of sh or ssh can outlive it and hold the pipes open.
	cmd.WaitDelay = time.Second
	return cmd
}

// commandError is nil for a command that succeeded, and else puts the last line it wrote
// to stderr before its error.
func commandError(err error, stderr string) error {
	// exec reports ErrWaitDelay only for a command that exited successfully.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	last := strings.TrimSpace(stderr)
	if _, l, ok := strings.CutLast(last, "\n"); ok {
		last = l
	}
	if last == "" {
		return err
	}
	return fmt.Errorf("%s (%w)", last, err)
}

func output(timeout time.Duration, dir string, stdin []byte, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := command(ctx, dir, name, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("no answer within %s", timeout)
	}
	if err := commandError(err, stderr.String()); err != nil {
		return nil, err
	}
	return out, nil
}
