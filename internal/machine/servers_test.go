package machine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServers(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.toml")
	listing, runs := filepath.Join(dir, "listing"), filepath.Join(dir, "runs")
	list := func(json string) {
		t.Helper()
		if err := os.WriteFile(listing, []byte(json), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ran := func() int {
		b, _ := os.ReadFile(runs)
		return strings.Count(string(b), "\n")
	}
	list(`[{"name":"cloud-a","state":"running","rex":"10.0.0.7:7000"},{"name":"cloud-b","state":"stopped"}]`)
	config := `
[[machines]]
name = "mini"
rex = "10.0.0.2:7000"

[[machines]]
name = "devbox"
`
	if err := os.WriteFile(file, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	s := Servers{Config: file, Cache: filepath.Join(dir, "cache", "rex.json")}
	of := func(want map[string]string) {
		t.Helper()
		for host, server := range want {
			if got := s.Of(host); got != server {
				t.Errorf("Of(%s) = %s, want %s", host, got, server)
			}
		}
	}
	of(map[string]string{"mini": "10.0.0.2:7000", "devbox": "devbox", "elsewhere": "elsewhere"})

	pool := "\n[[pools]]\nname = \"cloud\"\nlist = \"echo >> " + runs + "; cat " + listing + "\"\n"
	if err := os.WriteFile(file, []byte(config+pool), 0o644); err != nil {
		t.Fatal(err)
	}
	of(map[string]string{"mini": "10.0.0.2:7000", "cloud-a": "10.0.0.7:7000", "cloud-b": "cloud-b", "elsewhere": "elsewhere"})
	if ran() != 1 {
		t.Errorf("listed %d times", ran())
	}

	// A listing a command made is kept too, here with a machine added since.
	s.Remember([]Machine{{Name: "cloud-c", Source: "cloud", Rex: "10.0.0.9:7000"}, {Name: "mini", Source: static, Rex: "stale"}})
	of(map[string]string{"cloud-c": "10.0.0.9:7000", "mini": "10.0.0.2:7000"})
	if b, _ := os.ReadFile(s.Cache); strings.Contains(string(b), "stale") {
		t.Errorf("kept a configured machine: %s", b)
	}

	list(`nope`)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(s.Cache, old, old); err != nil {
		t.Fatal(err)
	}
	of(map[string]string{"cloud-a": "10.0.0.7:7000"})
	if ran() != 2 {
		t.Errorf("after the cache aged, listed %d times", ran())
	}

	if err := os.WriteFile(file, []byte("broken ="), 0o644); err != nil {
		t.Fatal(err)
	}
	of(map[string]string{"mini": "mini"})
}
