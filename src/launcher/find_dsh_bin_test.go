package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindDshBin(t *testing.T) {
	tmp := t.TempDir()

	// Scenario A: deduped top-level location (preferred)
	a := filepath.Join(tmp, "caseA", "node_modules")
	mustMkdir(t, filepath.Join(a, "@deepseek-ai", "dsh", "lib"))
	mustWrite(t, filepath.Join(a, "@deepseek-ai", "dsh", "lib", "bin.js"), "// deduped")
	got := findDshBin(a)
	want := filepath.Join(a, "@deepseek-ai", "dsh", "lib", "bin.js")
	if got != want {
		t.Errorf("caseA: got %q want %q", got, want)
	}

	// Scenario B: only nested (npm couldn't dedupe)
	b := filepath.Join(tmp, "caseB", "node_modules")
	mustMkdir(t, filepath.Join(b, "node_modules", "@deepseek-ai", "dsh", "lib"))
	mustWrite(t, filepath.Join(b, "node_modules", "@deepseek-ai", "dsh", "lib", "bin.js"), "// nested")
	got = findDshBin(b)
	want = filepath.Join(b, "node_modules", "@deepseek-ai", "dsh", "lib", "bin.js")
	if got != want {
		t.Errorf("caseB: got %q want %q", got, want)
	}

	// Scenario C: missing entirely (launcher should report incomplete, not crash)
	c := filepath.Join(tmp, "caseC", "node_modules")
	mustMkdir(t, c)
	if got := findDshBin(c); got != "" {
		t.Errorf("caseC: expected empty, got %q", got)
	}
}

func mustMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}