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
)

// protocol is the version of the `cairn __machine` ops. Raise it when a change would
// make either end misread the other.
const protocol = 1

type version struct {
	Protocol int `json:"protocol"`
}

const sshTimeout = 20 * time.Second

// ssh's own failures exit 255, and a shell that can't find the program 127.
const (
	exitSSH      = 255
	exitNotFound = 127
)

// Serve answers `cairn __machine <op>`, which a coordinator's cairn runs over ssh.
func Serve(args []string, w io.Writer) error {
	var out any
	switch strings.Join(args, " ") {
	case "version":
		out = version{Protocol: protocol}
	case "load":
		l, err := measure()
		if err != nil {
			return err
		}
		out = l
	default:
		return errors.New("usage: cairn __machine version | load")
	}
	if err := json.MarshalWrite(w, out); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w)
	return err
}

func (m Machine) call(op string, out any) error {
	var v version
	if err := m.ssh("version", &v); err != nil {
		return err
	}
	switch {
	case v.Protocol > protocol:
		return fmt.Errorf("upgrade cairn here: %s speaks protocol %d, this cairn %d", m.Name, v.Protocol, protocol)
	case v.Protocol < protocol:
		return fmt.Errorf("upgrade cairn on %s: it speaks protocol %d, this cairn %d", m.Name, v.Protocol, protocol)
	}
	return m.ssh(op, out)
}

func (m Machine) ssh(op string, out any) error {
	b, err := output(sshTimeout, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", m.SSH, "--", m.Cairn, "__machine", op)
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
	if err == nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		return fmt.Errorf("cairn __machine %s on %s: %w", op, m.Name, err)
	}
	return nil
}

func output(timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	// A child of sh or ssh can outlive it and hold the pipes open.
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("no answer within %s", timeout)
	}
	// exec reports ErrWaitDelay only for a command that exited successfully.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		said := strings.TrimSpace(stderr.String())
		if _, last, ok := strings.CutLast(said, "\n"); ok {
			said = last
		}
		if said != "" {
			err = fmt.Errorf("%s (%w)", said, err)
		}
		return nil, err
	}
	return out, nil
}
