//go:build linux

package hci

import (
	"bytes"
	"testing"
	"time"
)

func TestScanTicks(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want uint16
	}{
		{0, 0x0004},
		{1 * time.Millisecond, 0x0004},
		{2500 * time.Microsecond, 0x0004},
		{28800 * time.Microsecond, 46}, // 9% of 320ms
		{30 * time.Millisecond, 48},
		{320 * time.Millisecond, 512},
		{1280 * time.Millisecond, 2048},
		{20 * time.Second, 0x4000},
	}
	for _, tc := range cases {
		if got := ScanTicks(tc.d); got != tc.want {
			t.Errorf("ScanTicks(%v) = %#04x, want %#04x", tc.d, got, tc.want)
		}
	}
}

func TestScanCmdEncoding(t *testing.T) {
	got := scanParamsCmd(false, 512, 46)
	want := []byte{0x01, 0x0b, 0x20, 0x07, 0x00, 0x00, 0x02, 0x2e, 0x00, 0x00, 0x00}
	if !bytes.Equal(got, want) {
		t.Errorf("scanParamsCmd(passive, 512, 46) = % x, want % x", got, want)
	}

	got = scanParamsCmd(true, 512, 48)
	want = []byte{0x01, 0x0b, 0x20, 0x07, 0x01, 0x00, 0x02, 0x30, 0x00, 0x00, 0x00}
	if !bytes.Equal(got, want) {
		t.Errorf("scanParamsCmd(active, 512, 48) = % x, want % x", got, want)
	}

	if got, want := scanEnableCmd(true), []byte{0x01, 0x0c, 0x20, 0x02, 0x01, 0x00}; !bytes.Equal(got, want) {
		t.Errorf("scanEnableCmd(true) = % x, want % x", got, want)
	}
	if got, want := scanEnableCmd(false), []byte{0x01, 0x0c, 0x20, 0x02, 0x00, 0x00}; !bytes.Equal(got, want) {
		t.Errorf("scanEnableCmd(false) = % x, want % x", got, want)
	}
}
