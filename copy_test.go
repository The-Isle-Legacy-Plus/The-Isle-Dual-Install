package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestResumeRecopiesAChangedSameSizeFile: a resumed copy keeps a finished file only while the source is unchanged; a source file
// changed since (same size) is copied again.
func TestResumeRecopiesAChangedSameSizeFile(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFiles(t, src, map[string]string{"a.ini": "old", "b.ini": "same"})
	ctx := context.Background()
	if err := copyTree(ctx, src, dst, nil); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, src, map[string]string{"a.ini": "new"})
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(src, "a.ini"), later, later); err != nil {
		t.Fatal(err)
	}
	var copied []string
	if err := copyTree(ctx, src, dst, func(done, total int64, file string) { copied = append(copied, file) }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "a.ini")); string(b) != "new" {
		t.Fatalf("the changed file was kept: %q", b)
	}
	if len(copied) != 2 { // a.ini once (one read), b.ini skipped once
		t.Fatalf("progress calls %v", copied)
	}
}

// TestStaleSavedLegacyCopyingIsRedone: a Saved_Legacy.copying left by a stopped run is built again from Saved: nothing stale and
// nothing since deleted from Saved comes along.
func TestStaleSavedLegacyCopyingIsRedone(t *testing.T) {
	base := filepath.Join(t.TempDir(), "TheIsle")
	shared, own := savedPaths(base)
	writeFiles(t, shared, map[string]string{"Config/Game.ini": "now"})
	writeFiles(t, own+".copying", map[string]string{"Config/Game.ini": "old", "Config/Gone.ini": "deleted since"})
	if _, err := CopySaved(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(own, "Config", "Game.ini")); string(b) != "now" || fileExists(filepath.Join(own, "Config", "Gone.ini")) {
		t.Fatalf("the stale copy came along: Game.ini %q", b)
	}
}

// TestRenameIsRetriedWhileAFileIsHeld: a finished file that something holds for a moment (a virus scan) still gets its name.
func TestRenameIsRetriedWhileAFileIsHeld(t *testing.T) {
	defer func(f func(string, string) error) { renameFile = f }(renameFile)
	fails := 2
	renameFile = func(a, b string) error {
		if fails > 0 {
			fails--
			return errors.New("the file is in use")
		}
		return os.Rename(a, b)
	}
	src, dst := t.TempDir(), t.TempDir()
	writeFiles(t, src, map[string]string{"x.pak": "pak"})
	if err := copyTree(context.Background(), src, dst, nil); err != nil || !fileExists(filepath.Join(dst, "x.pak")) {
		t.Fatalf("the held file was not renamed: %v", err)
	}
}
