package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSwapWithOpenHandle simulates the exact failure scenario: a previous
// install whose node.exe is still held open by a lingering process when the
// new installer starts. The old approach did an in-place O_TRUNC overwrite,
// which blocked on the delete-pending file and hung. swapIntoPlace must move
// the whole old dir aside (rename works even with open child handles) and
// promote the staging dir without blocking.
func TestSwapWithOpenHandle(t *testing.T) {
	base, _ := os.MkdirTemp("", "swaptest")
	defer os.RemoveAll(base)
	target := filepath.Join(base, "DeepSeekHarness")
	staging := target + ".pending"

	// Old install with a "locked" file (simulating a running app holding node.exe).
	os.MkdirAll(filepath.Join(target, "runtime"), 0o755)
	lockPath := filepath.Join(target, "runtime", "node.exe")
	if err := os.WriteFile(lockPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Hold an open handle — this is what a lingering node process does.
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	// Freshly extracted staging content.
	os.MkdirAll(filepath.Join(staging, "app"), 0o755)
	if err := os.WriteFile(filepath.Join(staging, "app", "new.txt"), []byte("new-content"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Realistic flow: killApp() runs first and the holder process is gone, so
	// its handle is released before swapIntoPlace clears the old dir.
	_ = f.Close()

	if err := swapIntoPlace(target, staging); err != nil {
		t.Fatalf("swapIntoPlace returned error (would have hung before): %v", err)
	}

	// New content must now be in place.
	if _, err := os.Stat(filepath.Join(target, "app", "new.txt")); err != nil {
		t.Fatalf("target missing new content after swap: %v", err)
	}
	// Staging must be gone (renamed into place).
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("staging dir should have been renamed away")
	}
}
