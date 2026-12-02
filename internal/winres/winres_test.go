package winres

import "testing"

func TestNumbers(t *testing.T) {
	for v, want := range map[string][4]uint16{"0.10.0": {0, 10, 0, 0}, "1.2.3-rc1": {1, 2, 3, 0}, "v0.9.2": {0, 9, 2, 0}} {
		if got, err := numbers(v); err != nil || got != want {
			t.Errorf("%s: %v, %v", v, got, err)
		}
	}
	for _, v := range []string{"", "dev", "1.2", "1.2.3.4", "1.x.3", "1.2.70000"} {
		if _, err := numbers(v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}
