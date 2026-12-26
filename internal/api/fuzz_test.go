package api

import (
	"bufio"
	"bytes"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

// FuzzReadFrame reads plaintext frames from any bytes a client could send. Every frame it returns must be within
// the size and type limits, and read back the same after AppendFrame.
func FuzzReadFrame(f *testing.F) {
	f.Add(AppendFrame(nil, msgHelloRequest, nil))
	f.Add(AppendFrame(AppendFrame(nil, msgPingRequest, nil), msgBTGATTWriteRequest, []byte{8, 1, 16, 7, 34, 3, 1, 2, 3}))
	f.Add([]byte{0x00, 0x80, 0x80, 0x02, 0x01})              // size over the limit
	f.Add([]byte{0x00, 0x00, 0x80, 0x80, 0x04})              // type over the limit
	f.Add([]byte{0x00, 0xff, 0xff, 0xff, 0xff, 0x0f})        // size beyond 32 bits
	f.Add([]byte{0x01, 0x00, 0x00})                          // a Noise client
	f.Add(AppendFrame(nil, 0xffff, make([]byte, 300))[:200]) // cut short
	f.Fuzz(func(t *testing.T, in []byte) {
		r := bufio.NewReader(bytes.NewReader(in))
		for {
			fr, err := ReadFrame(r)
			if err != nil {
				return
			}
			if len(fr.Payload) > MaxMessageSize || fr.Type > 0xffff {
				t.Fatalf("frame of type %d with %d bytes", fr.Type, len(fr.Payload))
			}
			back, err := ReadFrame(bufio.NewReader(bytes.NewReader(AppendFrame(nil, fr.Type, fr.Payload))))
			if err != nil || back.Type != fr.Type || !bytes.Equal(back.Payload, fr.Payload) {
				t.Fatalf("type %d payload %x read back as type %d payload %x, %v", fr.Type, fr.Payload, back.Type,
					back.Payload, err)
			}
		}
	})
}

// FuzzDecode runs the message decoders on any payload. A request decodes when its fields do, its write data is
// a copy, and the log level stays in range.
func FuzzDecode(f *testing.F) {
	var e enc
	e.uint(1, testAddr)
	e.uint(2, 7)
	e.bool(3, true)
	e.bytes(4, []byte{1, 2, 3})
	f.Add(e.b)
	e = enc{}
	e.uint(1, 0xAABBCCDDEEFF)
	e.uint(2, 6)
	e.uint(3, 0x12345)
	e.uint(4, 499)
	e.uint(5, 3200)
	f.Add(e.b)
	e = enc{}
	e.str(1, "aioesphomeapi")
	e.uint(2, 1)
	e.uint(3, 12)
	f.Add(e.b)
	battery := ble.UUID{Hi: 0x180f<<32 | 0x1000, Lo: 0x800000805f9b34fb}
	f.Add(encServices(1, []ble.Service{{UUID: battery, Handle: 1}}, true))
	f.Add([]byte{0x0b, 0x08, 0x01, 0x0c}) // a group
	f.Add([]byte{0x0d, 1, 2, 3, 4, 0x09, 1, 2, 3, 4, 5, 6, 7, 8})
	f.Add([]byte{0x22, 0x80}) // bytes field with a cut length
	f.Fuzz(func(t *testing.T, in []byte) {
		fs, ferr := fields(in)
		if ferr == nil && 2*len(fs) > len(in) {
			t.Fatalf("%d fields from %d bytes", len(fs), len(in))
		}
		for _, fl := range fs {
			if len(fl.data) > len(in) {
				t.Fatalf("field %d holds %d bytes of %d", fl.num, len(fl.data), len(in))
			}
		}
		decHello(in)
		decConnParams(in)
		if level, _, _ := decSubscribeLogs(in); level < 0 || level > logVeryVerbose {
			t.Fatalf("log level %d", level)
		}
		for typ := range uint32(len(reqLayouts)) + 1 {
			buf := bytes.Clone(in)
			r, err := decRequest(typ, buf)
			if (err == nil) != (ferr == nil) {
				t.Fatalf("type %d: decRequest %v, fields %v", typ, err, ferr)
			}
			for i := range buf { // overwrite the frame, as a reused buffer would be
				buf[i] ^= 0xff
			}
			if want, _ := decRequest(typ, in); !bytes.Equal(r.data, want.data) {
				t.Fatalf("type %d: data %x follows the frame, want %x", typ, r.data, want.data)
			}
		}
	})
}

// FuzzSession sends Hello and then any bytes to a plaintext server, as a client on the LAN can. Whatever it
// sends, the server must not crash and must close the connection once the client stops sending.
func FuzzSession(f *testing.F) {
	frame := func(typ uint32, build func(e *enc)) []byte {
		var e enc
		if build != nil {
			build(&e)
		}
		return AppendFrame(nil, typ, e.b)
	}
	addr := func(e *enc) { e.uint(1, testAddr) }
	f.Add(frame(msgPingRequest, nil))
	f.Add(frame(msgDeviceInfoRequest, nil))
	f.Add(frame(msgListEntitiesRequest, nil))
	f.Add(frame(msgSubscribeStatesRequest, nil))
	f.Add(frame(msgSubscribeLogsRequest, func(e *enc) { e.uint(1, 7); e.bool(2, true) }))
	f.Add(frame(msgSubscribeBTAdvertisements, func(e *enc) { e.uint(1, 1) }))
	f.Add(frame(msgBTScannerSetModeRequest, func(e *enc) { e.uint(1, 1) }))
	f.Add(frame(msgSubscribeBTConnectionsFree, nil))
	f.Add(frame(msgBTDeviceRequest, func(e *enc) { addr(e); e.uint(2, reqConnectV3WithCache) }))
	f.Add(append(frame(msgBTDeviceRequest, func(e *enc) { addr(e); e.uint(2, reqConnectV3WithoutCache) }),
		frame(msgBTGATTWriteRequest, func(e *enc) { addr(e); e.uint(2, 3); e.bytes(4, []byte{1, 2}) })...))
	f.Add(frame(msgBTGATTReadRequest, func(e *enc) { addr(e); e.uint(2, 3) }))
	f.Add(frame(msgBTGATTNotifyRequest, func(e *enc) { addr(e); e.uint(2, 3); e.bool(3, true) }))
	f.Add(frame(msgBTGATTGetServicesRequest, addr))
	f.Add(frame(msgBTDeviceRequest, func(e *enc) { addr(e); e.uint(2, reqClearCache) }))
	f.Add(frame(msgBTDeviceRequest, func(e *enc) { addr(e); e.uint(2, reqPair) }))
	f.Add(frame(msgBTSetConnParamsRequest, func(e *enc) { addr(e); e.uint(2, 6); e.uint(3, 12); e.uint(5, 400) }))
	f.Add(frame(msgNoiseEncryptionSetKeyRequest, func(e *enc) {
		e.str(1, "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	}))
	f.Add(frame(msgSwitchCommandRequest, func(e *enc) { e.fixed32(1, entityKey(scanSwitchID)) }))
	f.Add(frame(msgUpdateCommandRequest, func(e *enc) { e.fixed32(1, entityKey(updateID)); e.uint(2, updateCheck) }))
	f.Add(frame(msgDisconnectRequest, nil))
	f.Add([]byte{0x00, 0x05, 0x4b, 0x08}) // cut inside a frame

	a := testAdapter{connect: func(ble.Events) (ble.Conn, error) { return &testConn{}, nil }}
	s := NewServer(Config{Name: "test"}, a, logx.Discard())
	l := &connListener{conns: make(chan net.Conn), done: make(chan struct{})}
	f.Cleanup(l.stop)
	go s.Serve(l)
	hello := frame(msgHelloRequest, func(e *enc) { e.uint(2, 1); e.uint(3, 12) })

	f.Fuzz(func(t *testing.T, in []byte) {
		c := &scriptConn{r: bytes.NewReader(append(hello[:len(hello):len(hello)], in...)), closed: make(chan struct{})}
		l.conns <- c
		select {
		case <-c.closed:
		case <-time.After(10 * time.Second):
			t.Fatal("the server kept the connection open after the client stopped sending")
		}
	})
}

// connListener hands the server the connections sent on conns. A TCP connection for each input of a fuzz run
// runs out of ports, on Windows within seconds.
type connListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) stop()          { l.once.Do(func() { close(l.done) }) }
func (l *connListener) Close() error   { l.stop(); return nil }
func (l *connListener) Addr() net.Addr { return fuzzAddr }

var fuzzAddr = &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 6053}

// scriptConn is a client connection that sends r and then nothing more, as one that has closed its side, and
// drops what the server sends. closed closes when the server closes the connection.
type scriptConn struct {
	r      *bytes.Reader
	closed chan struct{}
	once   sync.Once
}

func (c *scriptConn) Read(b []byte) (int, error)       { return c.r.Read(b) }
func (c *scriptConn) Write(b []byte) (int, error)      { return len(b), nil }
func (c *scriptConn) Close() error                     { c.once.Do(func() { close(c.closed) }); return nil }
func (c *scriptConn) LocalAddr() net.Addr              { return fuzzAddr }
func (c *scriptConn) RemoteAddr() net.Addr             { return fuzzAddr }
func (c *scriptConn) SetDeadline(time.Time) error      { return nil }
func (c *scriptConn) SetReadDeadline(time.Time) error  { return nil }
func (c *scriptConn) SetWriteDeadline(time.Time) error { return nil }
