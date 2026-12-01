package update

import "testing"

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.7.0", "0.7.0", 0},
		{"0.7.1", "0.7.0", 1},
		{"0.7.0", "0.7.1", -1},
		{"0.10.0", "0.9.0", 1},
		{"1.0.0-rc1", "1.0.0", -1},
		{"1.0.0", "1.0.0-rc1", 1},
		{"1.0.0-rc2", "1.0.0-rc1", 1},
		{"1.0.0-rc10", "1.0.0-rc9", 1},
		{"0.7.0-1", "0.7.0", 0},
		{"v0.8.0", "0.7.0", 1},
		{"1.0.0~rc1", "1.0.0-rc1", 0},
		{"1.0.0-rc1-1", "1.0.0-rc1", 0},
	} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{"v0.8.0": "0.8.0", "0.7.0-1": "0.7.0", "1.0.0~rc1": "1.0.0-rc1",
		"1.0.0-rc1-1": "1.0.0-rc1", "1.0.0-rc1": "1.0.0-rc1"} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}
