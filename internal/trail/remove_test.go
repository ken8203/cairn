package trail

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestRemove(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	writeTrail(t, s, "t", sample)
	refused := errors.New("no")
	var steps int
	err := s.Remove("t", func(c Content) error { steps = len(c.Steps); return refused })
	if !errors.Is(err, refused) || steps != 3 || readTrail(t, s, "t") != sample {
		t.Fatalf("refused: %v, saw %d steps", err, steps)
	}
	if err := s.Remove("t", func(Content) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.Dir, "*")); len(left) > 0 {
		t.Errorf("left %q", left)
	}
	if left, _ := filepath.Glob(filepath.Join(s.Dir, ".*")); len(left) > 0 {
		t.Errorf("left %q", left)
	}
	if err := s.Remove("t", func(Content) error { return nil }); err == nil || err.Error() != "t: no such trail" {
		t.Errorf("twice: %v", err)
	}
	if err := s.Note("t", "late"); err == nil || err.Error() != "t: no such trail" {
		t.Errorf("note after removal: %v", err)
	}
	if created, err := s.Create("t"); !created || err != nil {
		t.Errorf("name not free: %v, %v", created, err)
	}
}
