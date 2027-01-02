package shortcuts

import (
	"path/filepath"
	"testing"
)

func TestForgetRemovesOneApp(t *testing.T) {
	p := New(Options{StatePath: filepath.Join(t.TempDir(), "s.json"), Logf: t.Logf})
	if got := p.Allowed(); len(got) != 0 {
		t.Fatalf("without a file: %v", got)
	}
	one := []Shortcut{{ID: "talk", Description: "Push to talk", Key: "<Control>t"}}
	if err := p.save(map[string][]Shortcut{"b.app": one, "a.app": one}); err != nil {
		t.Fatal(err)
	}
	if got := p.Allowed(); len(got) != 2 || got[0].App != "a.app" || got[1].Shortcuts[0].Description != "Push to talk" {
		t.Fatalf("allowed = %+v", got)
	}
	for range 2 {
		if err := p.Forget("a.app"); err != nil {
			t.Fatal(err)
		}
	}
	if got := p.Allowed(); len(got) != 1 || got[0].App != "b.app" {
		t.Errorf("after removal = %+v", got)
	}
}
