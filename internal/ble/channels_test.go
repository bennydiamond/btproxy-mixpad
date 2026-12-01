package ble

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yuzi-co/btproxy/internal/logx"
)

func TestDataChannelMHz(t *testing.T) {
	for n, want := range map[int]int{0: 2404, 10: 2424, 11: 2428, 36: 2478} {
		if got := dataChannelMHz(n); got != want {
			t.Errorf("channel %d: %d MHz, want %d", n, got, want)
		}
	}
}

func TestParseAvoidWiFi(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string // the avoided channels
	}{
		// Channel 1, 2412 MHz: 2402 to 2422, so BLE 2404 to 2422.
		{"1", "0-9"},
		// Channel 6, 2437 MHz: BLE 2428 to 2446.
		{"6", "11-20"},
		{"2437/20", "11-20"},
		// Channel 11, 2462 MHz: BLE 2452 to 2472.
		{"11", "23-33"},
		{"1, 11", "0-9,23-33"},
		// Channel 6 with the secondary above, centre 2447: 2428 to 2466.
		{"2447/40", "11-30"},
		// Channel 14, 2484 MHz: BLE 2474 to 2478.
		{"14", "34-36"},
	} {
		m, err := ParseAvoidWiFi(tc.in)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got := m.String(); got != tc.want {
			t.Errorf("%q avoids %s, want %s", tc.in, got, tc.want)
		}
		for _, n := range m.Avoided() {
			if m.Good(n) {
				t.Errorf("%q: channel %d both avoided and good", tc.in, n)
			}
		}
	}
}

func TestParseAvoidWiFiEmpty(t *testing.T) {
	m, err := ParseAvoidWiFi(" ")
	if m != nil || err != nil {
		t.Fatalf("got %v, %v; want nil, nil", m, err)
	}
}

func TestParseAvoidWiFiBits(t *testing.T) {
	m, err := ParseAvoidWiFi("1")
	if err != nil {
		t.Fatal(err)
	}
	// Channels 0-9 bad, 10-36 good; bits 37-39 stay 0 as the command requires.
	want := ChannelMap{0x00, 0xfc, 0xff, 0xff, 0x1f}
	if *m != want {
		t.Fatalf("map % x, want % x", m[:], want[:])
	}
}

func TestParseAvoidWiFiErrors(t *testing.T) {
	for _, in := range []string{"0", "15", "x", "2437", "2437/80", "5180/20", "2437/x",
		"1,2462/40,2412/40,2432/40,2452/40"} {
		if _, err := ParseAvoidWiFi(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
	if m, err := ParseAvoidWiFi("1,6,11"); err != nil || !slices.Contains(m.Avoided(), 15) {
		t.Errorf("1,6,11: %v, %v", m, err)
	}
}

// The classifier reports a change of outcome once, not every power cycle.
func TestChannelClassifierLogsChanges(t *testing.T) {
	avoid, _ := ParseAvoidWiFi("6")
	var logs bytes.Buffer
	var sent []ChannelMap
	var fail error
	c := &ChannelClassifier{Avoid: avoid, Log: logx.New(&logs, logx.LevelInfo, nil),
		Send: func(m ChannelMap) error { sent = append(sent, m); return fail }}
	c.Apply()
	c.Apply()
	if n := strings.Count(logs.String(), "avoiding BLE data channels"); n != 1 {
		t.Errorf("logged %d times:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "11-20") {
		t.Errorf("channels not logged:\n%s", logs.String())
	}
	fail = errors.New("no")
	c.Apply()
	c.Apply()
	if n := strings.Count(logs.String(), "not avoided"); n != 1 {
		t.Errorf("failure logged %d times:\n%s", n, logs.String())
	}
	fail = nil
	c.Apply()
	if n := strings.Count(logs.String(), "avoiding BLE data channels"); n != 2 {
		t.Errorf("recovery not logged:\n%s", logs.String())
	}
	if len(sent) != 5 || sent[0] != *avoid {
		t.Errorf("sent %x", sent)
	}
}

// Without a map every channel is marked usable, and a failure stays out of the warnings.
func TestChannelClassifierOff(t *testing.T) {
	var logs bytes.Buffer
	var sent []ChannelMap
	c := &ChannelClassifier{Log: logx.New(&logs, logx.LevelInfo, nil),
		Send: func(m ChannelMap) error { sent = append(sent, m); return errors.New("unknown command") }}
	c.Apply()
	if len(sent) != 1 || sent[0] != AllChannels() || logs.Len() != 0 {
		t.Errorf("sent %x, logs %q", sent, logs.String())
	}
	(&ChannelClassifier{}).Apply() // no Send: nothing to do
}
