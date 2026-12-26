//go:build linux

package kernel

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"
)

// packetFile delivers the packets of a script, each a 16-bit little-endian length and the packet, one per Read,
// as the management socket does. Writes are dropped.
type packetFile struct{ script []byte }

func (p *packetFile) Read(b []byte) (int, error) {
	if len(p.script) < 2 {
		return 0, io.EOF
	}
	n := min(int(binary.LittleEndian.Uint16(p.script)), len(p.script)-2)
	pkt := p.script[2 : 2+n]
	p.script = p.script[2+n:]
	return copy(b, pkt), nil
}

func (p *packetFile) Write(b []byte) (int, error) { return len(b), nil }
func (p *packetFile) Close() error                { return nil }

// FuzzMgmtRead runs the management socket's reader on any packets, with commands waiting for replies: one
// without a device and two about devices. The reader must end, pass events on whole, and give each waiting
// command at most one reply, a device's only if it names the device.
func FuzzMgmtRead(f *testing.F) {
	dev1, dev2 := addrInfo(0x112233445566, bdAddrLEPublic), addrInfo(0xc12233445566, bdAddrLERandom)
	pkt := func(ev, index uint16, data []byte) []byte {
		b := binary.LittleEndian.AppendUint16(nil, uint16(6+len(data)))
		b = binary.LittleEndian.AppendUint16(b, ev)
		b = binary.LittleEndian.AppendUint16(b, index)
		b = binary.LittleEndian.AppendUint16(b, uint16(len(data)))
		return append(b, data...)
	}
	reply := func(op uint16, status byte, param []byte) []byte {
		return append(binary.LittleEndian.AppendUint16(nil, op), append([]byte{status}, param...)...)
	}
	f.Add(pkt(evCmdComplete, 0, reply(opReadInfo, 0, make([]byte, 20))))
	f.Add(append(pkt(evCmdComplete, 0, reply(opPairDevice, 0, dev2)),
		pkt(evCmdComplete, 0, reply(opPairDevice, 0, dev1))...))
	f.Add(pkt(evCmdStatus, 0, reply(opPairDevice, mgmtStatusBusy, nil)))
	f.Add(pkt(evCmdComplete, 0xffff, reply(opUnpairDevice, mgmtStatusNotPaired, dev1)))
	f.Add(append(pkt(evNewLTK, 0, ltkEvent(0x112233445566, 1)), pkt(evUserConfirm, 0, append(dev1, 0, 0, 0, 0, 0))...))
	f.Add(pkt(evCmdComplete, 0, []byte{4, 0}))
	f.Fuzz(func(t *testing.T, in []byte) {
		type waiter struct {
			op   uint16
			addr []byte
			ch   chan mgmtReply
		}
		ws := []waiter{{op: opReadInfo}, {op: opPairDevice, addr: dev1}, {op: opPairDevice, addr: dev2}}
		m := &mgmtSocket{f: &packetFile{script: in}, onEvent: func(op uint16, data []byte) {
			if op == evCmdComplete || op == evCmdStatus || len(data) > 4096-6 {
				t.Errorf("event %#x with %d bytes", op, len(data)) // on the reader, which must not call Fatal
			}
		}, waiters: map[uint16][]mgmtWaiter{}}
		for i := range ws {
			ws[i].ch = make(chan mgmtReply, 1)
			m.waiters[ws[i].op] = append(m.waiters[ws[i].op], mgmtWaiter{ch: ws[i].ch, addr: ws[i].addr})
		}
		done := make(chan struct{})
		go func() {
			m.read()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the reader did not end")
		}
		for _, w := range ws {
			select {
			case r := <-w.ch:
				if w.addr != nil && r.err == nil && len(r.data) >= addrInfoSize &&
					!bytes.Equal(r.data[:addrInfoSize], w.addr) {
					t.Fatalf("reply %x for device %x", r.data, w.addr)
				}
			default:
			}
		}
	})
}
