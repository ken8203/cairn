package machine

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ken8203/cairn/internal/trail"
)

type logins struct {
	Paths []string `json:"paths"`
}

// gcloud keeps its logs beside its logins, and they only grow.
const unwanted = ".config/gcloud/logs"

func loginPaths(paths []string) ([]string, error) {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = path.Clean(p)
		if !filepath.IsLocal(out[i]) || out[i] == "." || strings.HasPrefix(out[i], "~") || slices.Contains(strings.Split(p, "/"), "..") {
			return nil, fmt.Errorf("login %q: write a path in the home folder relative to it, without ..", p)
		}
	}
	return out, nil
}

func copyLogins(from, to Checked, paths []string) error {
	allowed, err := json.Marshal(logins{paths})
	if err != nil {
		return err
	}
	allowed = append(allowed, '\n')
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	var packSaid, unpackSaid bytes.Buffer
	unpack := command(ctx, "", "ssh", to.sshArgs("unpack")...)
	unpack.Stdin, unpack.Stderr = r, &unpackSaid
	pack := command(ctx, "", "ssh", from.sshArgs("pack")...)
	pack.Stdin, pack.Stdout, pack.Stderr = bytes.NewReader(allowed), w, &packSaid
	if err := unpack.Start(); err != nil {
		return err
	}
	// Only unpack holds this end now, so pack fails rather than waits if unpack ends.
	r.Close()
	_, packed := w.Write(allowed)
	if packed == nil {
		packed = pack.Run()
	}
	w.Close()
	unpacked := unpack.Wait()
	if ctx.Err() != nil {
		return fmt.Errorf("no answer within %s", gitTimeout)
	}
	ended := func(m Checked, op string, err error, stderr string) error {
		if err = commandError(err, stderr); err != nil {
			return m.failure(op, err)
		}
		return nil
	}
	return errors.Join(ended(from, "pack", packed, packSaid.String()), ended(to, "unpack", unpacked, unpackSaid.String()))
}

func pack(r io.Reader, w io.Writer) error {
	var in logins
	if err := json.UnmarshalRead(r, &in); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	paths, err := loginPaths(in.Paths)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	for _, p := range paths {
		real, err := filepath.EvalSymlinks(filepath.Join(home, p))
		if err != nil {
			return err
		}
		err = filepath.WalkDir(real, func(at string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(real, at)
			if err != nil {
				return err
			}
			name := path.Join(p, filepath.ToSlash(rel))
			if name == unwanted {
				// SkipDir for what is no folder skips the rest of the folder it is in.
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			return archive(tw, name, at, entry)
		})
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

func archive(tw *tar.Writer, name, at string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	h := &tar.Header{Name: name, Mode: int64(info.Mode().Perm())}
	switch {
	case info.IsDir():
		h.Typeflag = tar.TypeDir
	case info.Mode().IsRegular():
		h.Typeflag, h.Size = tar.TypeReg, info.Size()
	case info.Mode()&fs.ModeSymlink != 0:
		h.Typeflag = tar.TypeSymlink
		if h.Linkname, err = os.Readlink(at); err != nil {
			return err
		}
	default:
		return nil
	}
	if err := tw.WriteHeader(h); err != nil || h.Typeflag != tar.TypeReg {
		return err
	}
	f, err := os.Open(at)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyN(tw, f, h.Size)
	return err
}

// unpack writes the files of the stream into the home folder, and only those under the
// paths its first line names. It adds and replaces; it removes nothing else. This
// machine's own links are followed down to a login's path, and none below it, as the
// stream can put one there.
func unpack(r io.Reader) error {
	br := bufio.NewReader(r)
	head, err := br.ReadBytes('\n')
	var in logins
	if err == nil {
		err = json.Unmarshal(head, &in)
	}
	if err != nil {
		return fmt.Errorf("input: %w", err)
	}
	paths, err := loginPaths(in.Paths)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	// A folder gets its mode once it is filled, which a read-only one would forbid.
	modes := map[string]fs.FileMode{}
	tr := tar.NewReader(br)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := extract(tr, h, home, paths, modes); err != nil {
			return err
		}
	}
	// Deepest first, as a folder without x hides what is in it.
	for _, dir := range slices.Backward(slices.Sorted(maps.Keys(modes))) {
		if err := os.Chmod(dir, modes[dir]); err != nil {
			return err
		}
	}
	return nil
}

func extract(r io.Reader, h *tar.Header, home string, paths []string, modes map[string]fs.FileMode) error {
	name := h.Name
	login := ""
	for _, p := range paths {
		if (name == p || strings.HasPrefix(name, p+"/")) && (login == "" || len(p) < len(login)) {
			login = p
		}
	}
	if login == "" || path.Clean(name) != name || !filepath.IsLocal(name) {
		return fmt.Errorf("refused %q, which is no part of a login", h.Name)
	}
	at := filepath.Join(home, name)
	refuseLink := func(dir string) error {
		if fi, err := os.Lstat(filepath.Join(home, dir)); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refused %q: %s is a link here", h.Name, dir)
		}
		return nil
	}
	for dir := path.Dir(name); strings.HasPrefix(dir, login+"/"); dir = path.Dir(dir) {
		if err := refuseLink(dir); err != nil {
			return err
		}
	}
	mode := fs.FileMode(h.Mode).Perm()
	switch h.Typeflag {
	case tar.TypeDir:
		if name != login {
			if err := refuseLink(name); err != nil {
				return err
			}
		}
		modes[at] = mode
		if err := os.MkdirAll(at, 0o700); err != nil {
			return err
		}
		// One an earlier copy left read-only would refuse its files.
		return os.Chmod(at, 0o700)
	case tar.TypeReg:
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			return err
		}
		return trail.Replace(at, mode, r)
	case tar.TypeSymlink:
		if name == login {
			return fmt.Errorf("refused %q: a login can't arrive as a link", h.Name)
		}
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			return err
		}
		if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		// chmod follows a link, so a folder this one replaces gets no mode later.
		delete(modes, at)
		return os.Symlink(h.Linkname, at)
	}
	return fmt.Errorf("refused %q: not a file, folder or link", h.Name)
}
