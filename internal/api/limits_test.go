package api

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

// Connections over the limit are closed, and a slot that comes free can be used again.
func TestClientLimit(t *testing.T) {
	l := newPipeListener()
	s := NewServer(Config{Name: "test"}, testAdapter{}, logx.Discard())
	s.perHostMax = maxClients + 1 // the pipe clients all come from one host
	go s.Serve(l)
	t.Cleanup(func() { l.Close() })
	first := hello(t, l.dial(t))
	for range maxClients - 1 {
		hello(t, l.dial(t))
	}
	waitFor(t, "all clients", func() bool { return clientCount(s) == maxClients })

	over := l.dial(t)
	over.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := over.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("over the limit: want the connection closed, got %v", err)
	}
	first.Close()
	waitFor(t, "a free slot", func() bool { return clientCount(s) == maxClients-1 })
	l.dial(t)
	waitFor(t, "the slot used again", func() bool { return clientCount(s) == maxClients })
}

// hello sends a HelloRequest and waits for the answer, so the client has set up.
func hello(t *testing.T, c net.Conn) net.Conn {
	t.Helper()
	if _, err := c.Write(AppendFrame(nil, msgHelloRequest, nil)); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if f, err := ReadFrame(bufio.NewReader(c)); err != nil || f.Type != msgHelloResponse {
		t.Fatalf("hello: got %v, %v", f.Type, err)
	}
	c.SetReadDeadline(time.Time{})
	return c
}

// closed tells whether the server has closed c, waiting up to 5 s.
func closed(c net.Conn) bool {
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := c.Read(make([]byte, 1))
	return errors.Is(err, io.EOF)
}

// One host cannot take more than its share of the slots: a new client from a host that holds them all takes
// the place of its oldest one that has not set up, or else its oldest, as Home Assistant's reconnects must not
// be refused for its own dead connections.
func TestClientLimitPerHost(t *testing.T) {
	l := newPipeListener()
	s := NewServer(Config{Name: "test"}, testAdapter{}, logx.Discard())
	go s.Serve(l)
	t.Cleanup(func() { l.Close() })
	var set []net.Conn
	for range maxClientsPerHost - 1 {
		set = append(set, hello(t, l.dial(t)))
	}
	silent := l.dial(t)
	waitFor(t, "the host's slots", func() bool { return clientCount(s) == maxClientsPerHost })

	hello(t, l.dial(t))
	if !closed(silent) {
		t.Fatal("over the per-host limit: want the client that has not set up dropped")
	}
	hello(t, l.dial(t))
	if !closed(set[0]) {
		t.Fatal("over the per-host limit with all set up: want the oldest client dropped")
	}
	waitFor(t, "the host's slots", func() bool { return clientCount(s) == maxClientsPerHost })
}

// With every slot taken, a new client takes the place of the oldest one that has not set up, and is refused
// when all have.
func TestClientLimitEvictsUnproved(t *testing.T) {
	l := newPipeListener()
	s := NewServer(Config{Name: "test"}, testAdapter{}, logx.Discard())
	s.perHostMax = maxClients + 1
	go s.Serve(l)
	t.Cleanup(func() { l.Close() })
	var silent []net.Conn
	for i := range maxClients {
		c := l.dial(t)
		if i%2 == 0 {
			hello(t, c)
		} else {
			silent = append(silent, c)
		}
	}
	waitFor(t, "all clients", func() bool { return clientCount(s) == maxClients })
	for i := range silent {
		hello(t, l.dial(t)) // takes a silent client's place
		if !closed(silent[i]) {
			t.Fatalf("silent client %d: want it dropped for the new one", i)
		}
	}
	waitFor(t, "the slots full of set-up clients", func() bool { return clientCount(s) == maxClients })
	if !closed(l.dial(t)) {
		t.Fatal("all clients set up: want the new connection closed")
	}
}

// A client that says nothing is dropped after helloTimeout, well before setupTimeout, so connections that never
// set up cannot hold the client slots for long; one that has sent Hello may stay silent.
func TestSetupTimeout(t *testing.T) {
	l := newPipeListener()
	s := NewServer(Config{Name: "test"}, testAdapter{}, logx.Discard())
	s.helloTimeout, s.setupTimeout = 100*time.Millisecond, 2*time.Second
	go s.Serve(l)
	t.Cleanup(func() { l.Close() })

	silent := l.dial(t)
	start := time.Now()
	silent.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := silent.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("silent client: want the connection closed, got %v", err)
	}
	if d := time.Since(start); d >= s.setupTimeout/2 {
		t.Fatalf("silent client dropped after %v, want about %v", d, s.helloTimeout)
	}

	hello := l.dial(t)
	if _, err := hello.Write(AppendFrame(nil, msgHelloRequest, nil)); err != nil {
		t.Fatal(err)
	}
	hello.SetReadDeadline(time.Now().Add(5 * time.Second))
	if f, err := ReadFrame(bufio.NewReader(hello)); err != nil || f.Type != msgHelloResponse {
		t.Fatalf("hello: %v %v", f, err)
	}
	time.Sleep(4 * s.helloTimeout)
	if n := clientCount(s); n != 1 {
		t.Fatalf("client that said hello: %d clients", n)
	}
}

// Writes over the queue's limits fail at once, and those already queued still wait their turn.
func TestGATTQueueLimit(t *testing.T) {
	for _, c := range []struct {
		name string
		size int
		fits int // writes that fit the queue, after the one the stuck worker holds
	}{
		{"count", 1, maxGATTQueue},
		{"bytes", 30 << 10, maxGATTQueueBytes / (30 << 10)}, // a frame holds at most 32 KB
	} {
		t.Run(c.name, func(t *testing.T) {
			conn := &testConn{stuck: make(chan struct{})}
			tc := startServer(t, testAdapter{connect: func(ble.Events) (ble.Conn, error) { return conn, nil }})
			t.Cleanup(func() { conn.Disconnect() })
			tc.connect()
			write := func(handle uint64) {
				var e enc
				e.uint(1, testAddr)
				e.uint(2, handle)
				e.bytes(4, bytes.Repeat([]byte{1}, c.size))
				tc.send(msgBTGATTWriteRequest, e.b)
			}
			for i := range c.fits + 1 {
				write(uint64(i + 1))
				if i == 0 { // let the worker take the first one off the queue
					time.Sleep(50 * time.Millisecond)
				}
			}
			const over = 0x7777
			write(over)
			if fs := tc.expect(msgBTGATTErrorResponse); fieldValue(fs, 2) != over {
				t.Fatalf("error for handle %d, want the write over the limit", fieldValue(fs, 2))
			}
		})
	}
}

func TestWorkerLimit(t *testing.T) {
	c := &client{log: logx.Discard()}
	release := make(chan struct{})
	for range maxClientWorkers {
		if !c.spawn(func() { <-release }) {
			t.Fatal("refused under the limit")
		}
	}
	if c.spawn(func() { t.Error("ran over the limit") }) {
		t.Fatal("accepted over the limit")
	}
	close(release)
	waitFor(t, "workers to finish", func() bool { return c.workers.Load() == 0 })
	if !c.spawn(func() {}) {
		t.Fatal("refused after the workers finished")
	}
}

// garbage opens n connections to l that each send b and waits until the server has closed them all.
func garbage(t *testing.T, l *pipeListener, n int, b []byte) {
	t.Helper()
	for range n {
		c := l.dial(t)
		c.Write(b)
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.Copy(io.Discard, c); err != nil {
			t.Fatalf("garbage connection: want it closed, got %v", err)
		}
	}
}

// warnings counts the warnings in a log.
func warnings(logs *logBuffer) int { return strings.Count(logs.String(), "level=WARN") }

// Connections that prove nothing and fail, as a host that floods the port with garbage makes them, warn at most
// once a minute: each warning goes to the log, the Last problem sensor and the log subscribers. A client that
// has set up still warns every time.
func TestUnprovedFailuresWarnOnce(t *testing.T) {
	var logs logBuffer
	l := newPipeListener()
	s := NewServer(Config{Name: "test"}, testAdapter{}, logx.New(&logs, logx.LevelInfo, nil))
	go s.Serve(l)
	t.Cleanup(func() { l.Close() })
	garbage(t, l, 5, AppendFrame(nil, msgListEntitiesRequest, nil))      // message before Hello
	garbage(t, l, 5, AppendFrame(nil, msgHelloRequest, []byte{0x0a, 5})) // bad message
	garbage(t, l, 5, []byte("GET / HTTP/1.1\r\n\r\n"))                   // client dropped
	if n := warnings(&logs); n != 1 {
		t.Fatalf("15 garbage connections: %d warnings, want 1; log:\n%s", n, logs.String())
	}
	c := hello(t, l.dial(t))
	c.Write(AppendFrame(nil, msgHelloRequest, []byte{0x0a, 5}))
	if !closed(c) {
		t.Fatal("bad message after Hello: want the client closed")
	}
	waitFor(t, "a warning for the client that set up", func() bool { return warnings(&logs) == 2 })
}
