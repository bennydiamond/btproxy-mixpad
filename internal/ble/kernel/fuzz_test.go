package kernel

import (
	"bytes"
	"encoding/binary"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// fuzzPeer is a peripheral that sends the PDUs of a script, each a length byte and the PDU. For every request
// of the client it sends the next PDUs up to one the request takes: its response, or an error response for it.
// Responses to other requests are left out, since the client would drop them while it waits. Other PDUs, such
// as notifications and the peripheral's own requests, go out as they come. When the script runs out, the link
// drops, so every procedure ends.
type fuzzPeer struct {
	mu     sync.Mutex
	script []byte
	in     chan []byte
	closed chan struct{}
	once   sync.Once
}

func newFuzzPeer(script []byte) *fuzzPeer {
	return &fuzzPeer{script: script, in: make(chan []byte, len(script)+1), closed: make(chan struct{})}
}

func (p *fuzzPeer) Read(b []byte) (int, error) {
	select {
	case pdu := <-p.in:
		return copy(b, pdu), nil
	case <-p.closed:
		return 0, io.EOF
	}
}

func (p *fuzzPeer) Write(b []byte) (int, error) {
	select {
	case <-p.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	switch op := b[0]; {
	case op == opError || op == opMTURsp || op == opConfirm || op&opCommandBit != 0:
		return len(b), nil // the client answering the peripheral, or a command
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.script) > 0 {
		n := min(int(p.script[0]), len(p.script)-1)
		pdu := p.script[1 : 1+n]
		p.script = p.script[1+n:]
		if n == 0 {
			continue
		}
		takes := pdu[0] == b[0]+1 || pdu[0] == opError && len(pdu) >= 5 && pdu[1] == b[0]
		if pdu[0]&1 == 1 && pdu[0]&opCommandBit == 0 && !takes {
			continue // a response to something else
		}
		p.in <- pdu
		if takes {
			return len(b), nil
		}
	}
	p.Close()
	return len(b), nil
}

func (p *fuzzPeer) Close() error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

// script encodes PDUs for fuzzPeer.
func script(pdus ...[]byte) []byte {
	var b []byte
	for _, p := range pdus {
		b = append(append(b, byte(len(p))), p...)
	}
	return b
}

// FuzzATT runs the client's procedures against a peripheral that answers with any PDUs: MTU exchange, service
// discovery, a long read, a long write and enabling notifications. Each must end, and discovery must return
// what checkServices expects.
func FuzzATT(f *testing.F) {
	notFound := func(op byte) []byte { return attErrorPDU(op, 1, attErrNotFound) }
	group := func(h, end, uuid uint16) []byte {
		e := binary.LittleEndian.AppendUint16(nil, h)
		e = binary.LittleEndian.AppendUint16(e, end)
		return binary.LittleEndian.AppendUint16(e, uuid)
	}
	decl := func(h uint16, props byte, value, uuid uint16) []byte {
		e := binary.LittleEndian.AppendUint16(nil, h)
		e = binary.LittleEndian.AppendUint16(append(e, props), value)
		return binary.LittleEndian.AppendUint16(e, uuid)
	}
	f.Add(script(
		[]byte{opMTURsp, 247, 0},
		append([]byte{opReadGroupRsp, 6}, append(group(1, 5, 0x180d), group(6, 9, 0x180f)...)...),
		notFound(opReadGroupReq),
		notFound(opReadGroupReq),
		append([]byte{opReadTypeRsp, 7}, append(decl(2, propNotify, 3, 0x2a37), decl(4, 0x02, 5, 0x2a38)...)...),
		notFound(opReadTypeReq),
		[]byte{opFindInfoRsp, 1, 4, 0, 0x02, 0x29},
		notFound(opFindInfoReq),
		append([]byte{opReadTypeRsp, 7}, decl(7, propIndicate, 8, 0x2a05)...),
		notFound(opReadTypeReq),
		[]byte{opFindInfoRsp, 1, 9, 0, 0x02, 0x29},
		[]byte{opNotify, 3, 0, 1, 2},
		[]byte{opIndicate, 8, 0, 1, 0, 0xff, 0xff},
		append([]byte{opReadRsp}, bytes.Repeat([]byte{7}, 246)...),
		append([]byte{opReadBlobRsp}, bytes.Repeat([]byte{8}, 10)...),
	))
	long := append([]byte{opReadGroupRsp, 20}, binary.LittleEndian.AppendUint16([]byte{1, 0}, 0xffff)...)
	f.Add(script(attErrorPDU(opMTUReq, 0, attErrNotSupported), append(long, make([]byte, 16)...)))
	f.Add(script([]byte{opMTURsp, 23, 0}, []byte{opReadGroupRsp, 6, 1, 0, 0, 0, 0, 0}))
	f.Add(script([]byte{opMTUReq, 0xff, 0xff}, []byte{opReadReq, 1, 0}, []byte{opMTURsp, 0x10, 0}))
	f.Add(script([]byte{opMTURsp, 23, 0}, notFound(opReadGroupReq), notFound(opReadGroupReq),
		[]byte{opReadRsp, 1, 2}, []byte{opFindInfoRsp, 1, 0xff, 0xff, 0x01, 0x29, 0, 0, 0x01, 0x29}))
	f.Fuzz(func(t *testing.T, in []byte) {
		p := newFuzzPeer(in)
		c := newATTClient(p, func(uint16, []byte) {})
		c.timeout = 5 * time.Second // a fuzzPeer answers at once or drops the link
		go c.run()
		defer p.Close()

		c.exchangeMTU(maxMTU)
		if m := c.MTU(); m < defaultMTU || m > maxMTU {
			t.Fatalf("MTU %d", m)
		}
		svcs, err := c.Services()
		if err == nil {
			checkServices(t, svcs)
		}
		if data, err := c.Read(3); err == nil && len(data) > 0x10000+maxMTU {
			t.Fatalf("read %d bytes", len(data))
		}
		c.Write(3, bytes.Repeat([]byte{1}, 600), true)
		c.Notify(3, true)
	})
}

// checkServices checks what discovery can promise about a database it was given: services in handle order, and
// the descriptors of each characteristic after its value, in handle order. Primary and secondary services are
// discovered apart, so a peripheral can give both kinds the same handle.
func checkServices(t *testing.T, svcs []ble.Service) {
	t.Helper()
	for i, s := range svcs {
		if i > 0 && s.Handle < svcs[i-1].Handle {
			t.Fatalf("service at %#x after one at %#x", s.Handle, svcs[i-1].Handle)
		}
		for _, ch := range s.Characteristics {
			prev := ch.Handle
			for _, d := range ch.Descriptors {
				if d.Handle <= prev {
					t.Fatalf("characteristic %#x: descriptor at %#x after %#x", ch.Handle, d.Handle, prev)
				}
				prev = d.Handle
			}
		}
	}
}
