package mdns

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/logx"
)

// FuzzParseQuery parses any packet a host on the LAN can send and answers it as the responder does. A parsed
// query must hold to the limits, and the answer must parse, with a legacy answer's question section the query's
// own, byte for byte.
func FuzzParseQuery(f *testing.F) {
	browse := question{name: serviceType, qtype: typePTR, qclass: classIN}
	host := question{name: "BTProxy-Bedroom.local.", qtype: typeA, qclass: classIN, unicast: true}
	f.Add(buildQuery(0, browse), false)
	f.Add(buildQuery(0x1234, host), true)
	f.Add(buildQuery(0, question{name: "btproxy-bedroom._esphomelib._tcp.local.", qtype: typeANY, qclass: classANY},
		question{name: servicesName, qtype: typePTR, qclass: classIN}), false)
	f.Add(withKnown(buildQuery(0, browse), rr{name: serviceType, rtype: typePTR, class: classIN, ttl: ttlOther,
		data: appendName(nil, testSvc.instance)}), false)
	f.Add(withKnown(buildQuery(0, browse), rr{name: serviceType, rtype: typePTR, class: classIN, ttl: ttlOther,
		data: []byte{0xc0, 12}}), false)
	f.Add(withKnown(buildQuery(0, host), rr{name: "a.local.", rtype: typeSRV, class: classIN, ttl: 1,
		data: append([]byte{0, 0, 0, 0, 0x17, 0xa5}, appendName(nil, "x.local.")...)}), true)
	f.Add(withRawQuestion(buildQuery(9, host), "btproxy-bedroom.local"), true)
	f.Add(withRawQuestion(buildQuery(9), "\xff\xfeHOST", "local"), true)
	loop := buildQuery(0, question{name: "a.local.", qtype: typeA, qclass: classIN})
	f.Add(append(loop[:12], 0xc0, 12, 0, 1, 0, 1), false)
	f.Add(buildQuery(0, question{name: strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("a", 61) + ".",
		qtype: typeA, qclass: classIN}), true)
	f.Add(encodeResponse(0, nil, testSvc.all(testIPs), nil, false, false), false)
	f.Fuzz(func(t *testing.T, in []byte, legacy bool) {
		q, err := parseQuery(in)
		if err == nil {
			checkQuery(t, q)
			an, ex, _ := testSvc.answer(q, testIPs)
			if len(an) > 0 {
				checkResponse(t, q, encodeResponse(q.id, q.questions, an, ex, true, false), true)
				checkResponse(t, q, encodeResponse(0, nil, an, ex, false, false), false)
			}
		}
		// The whole path, rate limits included, from a host on ifA.
		r := newResponder(testSvc, logx.Discard(), nil)
		r.ifaces = []iface{ifA}
		r.write = func(_ iface, _ *net.UDPAddr, pkt []byte) error {
			checkResponse(t, q, pkt, legacy)
			return nil
		}
		src := &net.UDPAddr{IP: net.IPv4(10, 0, 10, 7).To4(), Port: port}
		if legacy {
			src.Port = 40000
		}
		now := time.Unix(1000, 0)
		r.handle(in, src, now)
		r.handle(in, src, now.Add(time.Second))
	})
}

func checkQuery(t *testing.T, q query) {
	t.Helper()
	if len(q.questions) > maxQuestions {
		t.Fatalf("%d questions", len(q.questions))
	}
	for _, qs := range q.questions {
		if len(qs.wire) > maxNameBytes || len(qs.wire) == 0 || qs.wire[len(qs.wire)-1] != 0 {
			t.Fatalf("question name %x", qs.wire)
		}
		if qs.name != dotted(qs.wire) || qs.name != lower(qs.name) || !strings.HasSuffix(qs.name, ".") {
			t.Fatalf("question name %q from %x", qs.name, qs.wire)
		}
	}
	for _, k := range q.known {
		if k.name != lower(k.name) || !strings.HasSuffix(k.name, ".") {
			t.Fatalf("known answer name %q", k.name)
		}
	}
}

// checkResponse parses an answer to q. A legacy answer must echo q's questions as they were sent.
func checkResponse(t *testing.T, q query, pkt []byte, legacy bool) {
	t.Helper()
	if len(pkt) > 9000 {
		t.Fatalf("answer of %d bytes", len(pkt))
	}
	id, qd, an, _ := parseResponse(t, pkt)
	if len(an) == 0 {
		t.Fatal("answer without answers")
	}
	if !legacy {
		if id != 0 || qd != 0 {
			t.Fatalf("multicast answer with id %#x and %d questions", id, qd)
		}
		return
	}
	if id != q.id || qd != len(q.questions) {
		t.Fatalf("legacy answer with id %#x and %d questions, want %#x and %d", id, qd, q.id, len(q.questions))
	}
	off := 12
	for _, qs := range q.questions {
		wire, next, err := readLabels(pkt, off)
		if err != nil || !bytes.Equal(wire, qs.wire) || next != off+len(qs.wire) {
			t.Fatalf("question %x echoed as %x, %v", qs.wire, wire, err)
		}
		off = next + 4
	}
}
