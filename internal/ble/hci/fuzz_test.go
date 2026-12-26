package hci

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// fuzzEvents are the events of the tests above, for the seed corpus.
func fuzzEvents() [][]byte {
	var evs [][]byte
	for _, s := range []string{evAdvInd, evScanRsp, evExtNonconn, evExtScanRsp, evExtAdvInd} {
		b, _ := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
		evs = append(evs, b)
	}
	mfr := append([]byte{48, 0xff}, make([]byte, 47)...)
	name := []byte{5, 0x09, 'A', 'b', 'c', 'd'}
	return append(evs,
		event(subLEExtAdvReport, extReport(1<<5, 1, "c00000000001", 0xc0, append(mfr, name...))),
		event(subLEExtAdvReport, extReport(0, 1, "c00000000001", 0x7f, name)),
		event(subLEExtAdvReport, extReport(0x10, 1, "c00000000001", 0xc0, nil),
			extReport(0x00, 0xff, "000000000000", 0xc0, nil)),
		event(subLEAdvReport, []byte{0x00, 0x00, 1, 2, 3, 4, 5, 6, 3, 2, 1, 6, 0xc0}))
}

// FuzzParseEvent parses any HCI event, which carries what nearby devices send. Each report must lie within the
// event, with an address type the proxy knows and an RSSI other than "not available".
func FuzzParseEvent(f *testing.F) {
	for _, ev := range fuzzEvents() {
		f.Add(ev)
	}
	f.Fuzz(func(t *testing.T, ev []byte) {
		n := 0
		parseEvent(ev, func(r report) {
			n++
			if len(ev) < 4 || n > int(ev[3]) {
				t.Fatalf("report %d of an event that holds %d", n, ev[3])
			}
			if len(r.data) > 255 || !bytes.Contains(ev, r.data) {
				t.Fatalf("data %x not in the event", r.data)
			}
			if r.rssi == 127 || r.addr>>48 != 0 || (r.addrType != ble.AddrPublic && r.addrType != ble.AddrRandom) {
				t.Fatalf("report %+v", r)
			}
		})
	})
}

// FuzzDecoder runs a sequence of events through the decoder. Each event in the input is a time step in
// milliseconds, a length and the event. Every advertisement the decoder emits must be within MaxAdvert (data
// that fits is passed on as sent, padding and all), and the decoder must emit no more advertisements than there were reports, held ones included once
// the scan goes passive.
func FuzzDecoder(f *testing.F) {
	var seq []byte
	for i, ev := range fuzzEvents() {
		f.Add(append([]byte{byte(i), byte(len(ev))}, ev...), i%2 == 0)
		seq = append(append(seq, 1, byte(len(ev))), ev...)
	}
	f.Add(seq, true)
	f.Fuzz(func(t *testing.T, in []byte, active bool) {
		emitted := 0
		d := decoder{active: active, emit: func(a ble.Advert) {
			emitted++
			if len(a.Data) > ble.MaxAdvert {
				t.Fatalf("advertisement data %x", a.Data)
			}
			if a.RSSI == 127 || a.Addr>>48 != 0 {
				t.Fatalf("advertisement %+v", a)
			}
		}}
		now := time.Unix(1000, 0)
		reports := 0
		for len(in) >= 2 {
			now = now.Add(time.Duration(in[0]) * time.Millisecond)
			n := min(int(in[1]), len(in)-2)
			ev := in[2 : 2+n]
			in = in[2+n:]
			parseEvent(ev, func(report) { reports++ })
			d.event(ev, now)
		}
		d.active = false
		d.expire(now)
		if emitted > reports {
			t.Fatalf("%d advertisements from %d reports", emitted, reports)
		}
		for _, h := range d.held {
			if h.key != 0 {
				t.Fatalf("held after the scan went passive: %+v", h.ad)
			}
		}
	})
}
