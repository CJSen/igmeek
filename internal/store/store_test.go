package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadIndexAcceptsArrayShape(t *testing.T) {
	dir := t.TempDir()
	// Save has always written a bare array; loading must accept it.
	if err := os.WriteFile(filepath.Join(dir, "index.json"),
		[]byte(`[{"issue":1,"file":"posts/a.md","title":"A"},{"issue":2,"file":"posts/b.md","title":"B"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := LoadIndex(dir)
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	if len(idx.Posts) != 2 || idx.Posts[0].Issue != 1 || idx.Posts[1].File != "posts/b.md" {
		t.Fatalf("unexpected index: %+v", idx.Posts)
	}
	if idx.Recovered != "" {
		t.Fatalf("valid file was quarantined: %s", idx.Recovered)
	}
}

func TestLoadIndexAcceptsObjectShape(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.json"),
		[]byte(`{"posts":[{"issue":7,"file":"posts/c.md","title":"C"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := LoadIndex(dir)
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	if len(idx.Posts) != 1 || idx.Posts[0].Issue != 7 {
		t.Fatalf("unexpected index: %+v", idx.Posts)
	}
}

func TestLoadIndexQuarantinesBrokenFile(t *testing.T) {
	dir := t.TempDir()
	broken := filepath.Join(dir, "index.json")
	if err := os.WriteFile(broken, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := LoadIndex(dir)
	if err != nil {
		t.Fatalf("corrupt index must not fail the command: %v", err)
	}
	if idx.Recovered == "" {
		t.Fatal("expected a backup path")
	}
	if _, err := os.Stat(idx.Recovered); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if _, err := os.Stat(broken); !os.IsNotExist(err) {
		t.Fatalf("broken index should be moved away, stat err = %v", err)
	}
	// A fresh save must land in the original path.
	idx.Upsert(Entry{Issue: 3, File: "posts/x.md", Title: "X"})
	if err := idx.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	again, err := LoadIndex(dir)
	if err != nil || len(again.Posts) != 1 {
		t.Fatalf("roundtrip failed: %v %+v", err, again)
	}
}
