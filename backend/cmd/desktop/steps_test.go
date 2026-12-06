package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadStepsKeepsTheTaskWindowAndSkipsBadLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "steps.jsonl")
	lines := `{"id":"00000000000000aa","at":"2026-10-19T10:00:00Z","tool":"terminal","summary":"Ran ls"}
not json
{"id":"../../etc/passwd","at":"2026-10-19T10:05:00Z","tool":"terminal","summary":"bad id"}
{"id":"00000000000000bb","at":"2026-10-19T10:06:00Z","tool":"orbit_browser","summary":"Opened example.com","shot":true}
`
	if e := os.WriteFile(path, []byte(lines), 0600); e != nil {
		t.Fatal(e)
	}
	found, e := readSteps(path, time.Date(2026, 10, 19, 10, 1, 0, 0, time.UTC))
	if e != nil || len(found) != 1 || found[0].ID != "00000000000000bb" || !found[0].Shot {
		t.Fatalf("%+v %v", found, e)
	}
	none, e := readSteps(filepath.Join(t.TempDir(), "missing.jsonl"), time.Time{})
	if e != nil || none == nil || len(none) != 0 {
		t.Fatalf("missing log: %+v %v", none, e)
	}
}
