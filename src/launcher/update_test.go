package main

import "testing"

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.1.0", 0},
		{"0.1.0", "0.2.0", -1},
		{"0.2.0", "0.1.0", 1},
		{"0.1.0-rc.6", "0.1.0-rc.7", -1},
		{"0.1.0-rc.7", "0.1.0-rc.6", 1},
		{"0.1.0-rc.6", "0.1.0", -1}, // prerelease < release
		{"0.1.0", "0.1.0-rc.6", 1},
		{"v0.1.0", "0.1.0", 0}, // leading 'v' is ignored
		{"0.9.0", "0.10.0", -1},
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestCurrentVersionMissing(t *testing.T) {
	if v := currentVersion(`Z:\nonexistent\dir`); v != "" {
		t.Errorf("expected empty version for missing file, got %q", v)
	}
}
