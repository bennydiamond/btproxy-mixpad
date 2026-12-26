package winrt

import (
	"errors"
	"testing"
)

func TestAdvertRSSI(t *testing.T) {
	for _, c := range []struct {
		in   int16
		err  error
		want int8
	}{
		{-77, nil, -77},
		{-126, nil, -126},
		{20, nil, 20},
		{-127, nil, 0},
		{-128, nil, 0},
		{127, nil, 0},
		{-60, errors.New("no reading"), 0},
	} {
		if got := advertRSSI(c.in, c.err); got != c.want {
			t.Errorf("advertRSSI(%d, %v) = %d, want %d", c.in, c.err, got, c.want)
		}
	}
}
