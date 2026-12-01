//go:build linux

package hci

import (
	"bytes"
	"testing"

	"github.com/yuzi-co/btproxy/internal/ble"
)

func TestChannelMapCmd(t *testing.T) {
	m := ble.ChannelMap{0x00, 0xfc, 0xff, 0xff, 0x1f}
	want := []byte{0x01, 0x14, 0x20, 5, 0x00, 0xfc, 0xff, 0xff, 0x1f}
	if got := channelMapCmd(m); !bytes.Equal(got, want) {
		t.Fatalf("% x, want % x", got, want)
	}
}

func TestCmdComplete(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pkt    []byte
		status byte
		ok     bool
	}{
		{"complete", []byte{0x04, 0x0e, 4, 1, 0x14, 0x20, 0x00}, 0, true},
		{"complete, unknown command", []byte{0x04, 0x0e, 4, 1, 0x14, 0x20, 0x01}, 1, true},
		{"status, unknown command", []byte{0x04, 0x0f, 4, 0x01, 1, 0x14, 0x20}, 1, true},
		{"another command", []byte{0x04, 0x0e, 4, 1, 0x13, 0x20, 0x00}, 0, false},
		{"short", []byte{0x04, 0x0e, 3, 1, 0x14, 0x20}, 0, false},
		{"not an event", []byte{0x02, 0x0e, 4, 1, 0x14, 0x20, 0x00}, 0, false},
	} {
		st, ok := cmdComplete(tc.pkt, opLESetChannelMap)
		if st != tc.status || ok != tc.ok {
			t.Errorf("%s: %#x, %v; want %#x, %v", tc.name, st, ok, tc.status, tc.ok)
		}
	}
}

func TestCmdCompleteFilter(t *testing.T) {
	f := cmdCompleteFilter(opLESetChannelMap)
	if len(f) != 14 || f[12] != 0x14 || f[13] != 0x20 {
		t.Fatalf("filter % x", f)
	}
}
