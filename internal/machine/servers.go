package machine

import (
	"cmp"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ken8203/cairn/internal/trail"
)

const serversTTL = 5 * time.Minute

// Servers finds the Rex server a worker step's host names. Listing the pools runs the
// user's commands, so what they listed is kept in the file Cache.
type Servers struct{ Config, Cache string }

// Of is the Rex server of the machine named host, else host itself.
func (s Servers) Of(host string) string {
	c, err := ReadConfig(s.Config)
	if err != nil {
		return host
	}
	if e, ok := c.static(host); ok {
		return cmp.Or(e.Rex, host)
	}
	if len(c.Pools) == 0 {
		return host
	}
	// A fresh file is read without the lock, which is held while the pools are listed.
	if !s.fresh() {
		unlock, err := s.lock()
		if err != nil {
			return host
		}
		defer unlock()
		if !s.fresh() {
			s.keep(s.read(), c.List())
		}
	}
	return cmp.Or(s.read()[host], host)
}

func (s Servers) fresh() bool {
	fi, err := os.Stat(s.Cache)
	return err == nil && time.Since(fi.ModTime()) <= serversTTL
}

// Remember keeps what a listing says of the pools' machines.
func (s Servers) Remember(ms []Machine) {
	// Writing the file back for no pool would pass its old entries off as fresh.
	if !slices.ContainsFunc(ms, func(m Machine) bool { return m.Source != static }) {
		return
	}
	unlock, err := s.lock()
	if err != nil {
		return
	}
	defer unlock()
	s.keep(s.read(), ms)
}

func (s Servers) lock() (func(), error) {
	if err := os.MkdirAll(filepath.Dir(s.Cache), 0o755); err != nil {
		return nil, err
	}
	return trail.Lock(s.Cache + ".lock")
}

func (s Servers) read() map[string]string {
	known := map[string]string{}
	if b, err := os.ReadFile(s.Cache); err == nil {
		json.Unmarshal(b, &known)
	}
	return known
}

// keep adds to what is known, so a pool that failed this time keeps its machines.
func (s Servers) keep(known map[string]string, ms []Machine) {
	for _, m := range ms {
		if m.Source != static && m.Rex != "" {
			known[m.Name] = m.Rex
		}
	}
	if b, err := json.Marshal(known); err == nil {
		trail.WriteAtomic(s.Cache, b)
	}
}
