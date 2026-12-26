//go:build !nonoise

package api

import (
	"bufio"
	"bytes"
	"crypto/ecdh"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/logx"
)

// Test keys only: the PSK is bytes 0..31, the ephemeral private keys 0x40.. and 0x80...
var (
	testPSK        = seq(0x00)
	testInitiatorE = seq(0x40)
	testResponderE = seq(0x80)
)

func seq(start byte) []byte {
	b := make([]byte, 32)
	for i := range b {
		b[i] = start + byte(i)
	}
	return b
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestNoiseRespondVector checks the responder against a transcript made with the Python noiseprotocol
// package (the one aioesphomeapi uses), with the keys above and ESPHome's prologue for an empty client hello.
func TestNoiseRespondVector(t *testing.T) {
	msg1 := unhex(t, "79a631eede1bf9c98f12032cdeadd0e7a079398fc786b88cc846ec89af85a51af6140b42e9427aa9d3e7d6d9506e1613")
	reply, recv, send, err := noiseRespond(testPSK, []byte("NoiseAPIInit\x00\x00"), msg1, testResponderE)
	if err != nil {
		t.Fatal(err)
	}
	if want := "493e82fc74464a59268817623d2053c5eb8e2cc4a988b4fee179ec6b010d531df8dd769f6865dda59e90b81a8de78a4c"; hex.EncodeToString(reply) != want {
		t.Fatalf("reply %x, want %s", reply, want)
	}
	for _, m := range []struct{ ct, plain string }{
		{"8f4ed6ad0cea38d87c50fb3c2c5daee414ed87db002376", "00010003616263"},
		{"b1b6a5c568a8b2f6b96f6153a6596446df62042e", "00070000"},
	} {
		got, err := recv.open(nil, nil, unhex(t, m.ct))
		if err != nil || hex.EncodeToString(got) != m.plain {
			t.Fatalf("decrypt %s: %x, %v; want %s", m.ct, got, err, m.plain)
		}
	}
	if got := hex.EncodeToString(send.seal(nil, nil, []byte("\x00\x02\x00\x02hi"))); got != "ece3d0af7c8b5f360bc66ebb993d916d79e79c499650" {
		t.Fatalf("encrypt: %s", got)
	}
}

func TestNoiseRespondWrongKey(t *testing.T) {
	msg1 := unhex(t, "79a631eede1bf9c98f12032cdeadd0e7a079398fc786b88cc846ec89af85a51af6140b42e9427aa9d3e7d6d9506e1613")
	if _, _, _, err := noiseRespond(seq(1), []byte("NoiseAPIInit\x00\x00"), msg1, nil); !errors.Is(err, errNoiseMAC) {
		t.Fatalf("err = %v, want a MAC failure", err)
	}
	if _, _, _, err := noiseRespond(testPSK, []byte("NoiseAPIInit\x00\x01x"), msg1, nil); !errors.Is(err, errNoiseMAC) {
		t.Fatalf("other prologue: err = %v, want a MAC failure", err)
	}
}

// noiseClient is the initiator side, as aioesphomeapi runs it.
type noiseClient struct {
	t          *testing.T
	c          net.Conn
	r          *bufio.Reader
	send, recv *noiseCipher
}

// startNoiseServer starts a server with the given encryption key and returns a raw connection to it, with a
// deadline, for the client side of the handshake.
func startNoiseServer(t *testing.T, key []byte, opts ...serverOption) net.Conn {
	t.Helper()
	cfg := Config{Name: "test", MAC: "AA:BB:CC:00:11:22", EncryptionKey: key}
	c := dialServer(t, testAdapter{}, append([]serverOption{withConfig(cfg)}, opts...)...).c
	c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

// noiseHandshakeAsClient sends the client hello and handshake with psk and returns the server hello and the
// server's handshake frame.
func noiseHandshakeAsClient(t *testing.T, c net.Conn, psk []byte) (*noiseClient, []byte, []byte) {
	t.Helper()
	e, err := ecdh.X25519().NewPrivateKey(testInitiatorE)
	if err != nil {
		t.Fatal(err)
	}
	s := newNoiseSymmetric([]byte("NoiseAPIInit\x00\x00"))
	s.mixKeyAndHash(psk)
	pub := e.PublicKey().Bytes()
	s.mixHash(pub)
	s.mixKey(pub)
	msg1 := append(append([]byte{0x00}, pub...), s.encryptAndHash(nil)...)
	if _, err := c.Write(appendNoiseFrame([]byte{0x01, 0x00, 0x00}, msg1)); err != nil {
		t.Fatal(err)
	}
	nc := &noiseClient{t: t, c: c, r: bufio.NewReader(c)}
	hello, err := readNoiseFrame(nc.r, 1000)
	if err != nil {
		t.Fatal(err)
	}
	msg2, err := readNoiseFrame(nc.r, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg2) == 1+32+noiseTagSize && msg2[0] == 0x00 {
		re, err := ecdh.X25519().NewPublicKey(msg2[1:33])
		if err != nil {
			t.Fatal(err)
		}
		s.mixHash(msg2[1:33])
		s.mixKey(msg2[1:33])
		shared, err := e.ECDH(re)
		if err != nil {
			t.Fatal(err)
		}
		s.mixKey(shared)
		if _, err := s.decryptAndHash(msg2[33:]); err != nil {
			t.Fatal(err)
		}
		nc.send, nc.recv = s.split()
	}
	return nc, hello, msg2
}

func (nc *noiseClient) write(typ uint16, payload []byte) {
	m := []byte{byte(typ >> 8), byte(typ), byte(len(payload) >> 8), byte(len(payload))}
	if _, err := nc.c.Write(appendNoiseFrame(nil, nc.send.seal(nil, nil, append(m, payload...)))); err != nil {
		nc.t.Fatal(err)
	}
}

func (nc *noiseClient) read() (uint16, []byte) {
	ct, err := readNoiseFrame(nc.r, maxNoiseFrameSize)
	if err != nil {
		nc.t.Fatal(err)
	}
	m, err := nc.recv.open(nil, nil, ct)
	if err != nil {
		nc.t.Fatal(err)
	}
	return uint16(m[0])<<8 | uint16(m[1]), m[4:]
}

func TestNoiseSession(t *testing.T) {
	c := startNoiseServer(t, testPSK)
	nc, hello, _ := noiseHandshakeAsClient(t, c, testPSK)
	if want := "\x01test\x00aabbcc001122\x00"; string(hello) != want {
		t.Fatalf("server hello %q, want %q", hello, want)
	}
	if nc.send == nil {
		t.Fatal("handshake not completed")
	}
	nc.write(msgHelloRequest, nil)
	if typ, _ := nc.read(); typ != msgHelloResponse {
		t.Fatalf("got message %d, want HelloResponse", typ)
	}
	nc.write(msgDeviceInfoRequest, nil)
	typ, p := nc.read()
	if typ != msgDeviceInfoResponse {
		t.Fatalf("got message %d, want DeviceInfoResponse", typ)
	}
	fs, err := fields(p)
	if err != nil {
		t.Fatal(err)
	}
	if fieldValue(fs, 19) != 1 {
		t.Fatal("api_encryption_supported not set")
	}
	nc.write(msgPingRequest, nil)
	if typ, _ := nc.read(); typ != msgPingResponse {
		t.Fatalf("got message %d, want PingResponse", typ)
	}
}

func TestNoiseWrongKey(t *testing.T) {
	c := startNoiseServer(t, testPSK)
	_, _, msg2 := noiseHandshakeAsClient(t, c, seq(1))
	if want := "\x01Handshake MAC failure"; string(msg2) != want {
		t.Fatalf("handshake answer %q, want %q", msg2, want)
	}
}

// TestNoiseSetupTimeouts: the short pre-Hello timeout covers the handshake and the first message after it. A
// client that has proved the key with that message gets setupTimeout for its Hello, and one that stalls before
// is dropped sooner.
func TestNoiseSetupTimeouts(t *testing.T) {
	timeouts := func(s *Server) { s.helloTimeout, s.setupTimeout = 100*time.Millisecond, 600*time.Millisecond }
	c := startNoiseServer(t, testPSK, withSetup(timeouts))
	nc, _, _ := noiseHandshakeAsClient(t, c, testPSK)
	nc.write(msgPingRequest, nil)
	if typ, _ := nc.read(); typ != msgPingResponse {
		t.Fatalf("got message %d, want PingResponse", typ)
	}
	time.Sleep(250 * time.Millisecond) // past helloTimeout, within setupTimeout
	nc.write(msgHelloRequest, nil)
	if typ, _ := nc.read(); typ != msgHelloResponse {
		t.Fatalf("got message %d, want HelloResponse", typ)
	}

	for _, stall := range []struct {
		name  string
		start func(net.Conn)
	}{
		{"in the handshake", func(c net.Conn) { c.Write([]byte{0x01, 0x00, 0x00}) }}, // the client hello, then nothing
		{"after the handshake", func(c net.Conn) { noiseHandshakeAsClient(t, c, testPSK) }},
	} {
		c = startNoiseServer(t, testPSK, withSetup(timeouts))
		start := time.Now()
		stall.start(c)
		if _, err := io.ReadAll(c); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d >= 300*time.Millisecond {
			t.Fatalf("client stalled %s dropped after %v, want about 100ms", stall.name, d)
		}
	}
}

// TestNoiseReplayEvictable: the client's handshake message holds nothing from the server, so anyone who recorded
// one can replay it and complete the handshake without the key. Connections that do so and send nothing more
// must not keep a client with the key out of a full server.
func TestNoiseReplayEvictable(t *testing.T) {
	cfg := Config{Name: "test", MAC: "AA:BB:CC:00:11:22", EncryptionKey: testPSK}
	s, addr := newTestServer(t, testAdapter{}, withConfig(cfg),
		withSetup(func(s *Server) { s.perHostMax = maxClients + 1 })) // the clients all come from one host
	dial := func() net.Conn {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(10 * time.Second))
		return c
	}
	var replays []net.Conn
	for range maxClients {
		// The initiator's ephemeral key is fixed, so every handshake sends the same bytes, as a replay does.
		c := dial()
		if nc, _, _ := noiseHandshakeAsClient(t, c, testPSK); nc.send == nil {
			t.Fatal("handshake not completed")
		}
		replays = append(replays, c)
	}
	waitFor(t, "all clients", func() bool { return clientCount(s) == maxClients })

	c := dial()
	if !closed(replays[0]) {
		t.Fatal("slots full of replayed handshakes: want the oldest dropped for the new client")
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	nc, _, _ := noiseHandshakeAsClient(t, c, testPSK)
	nc.write(msgHelloRequest, nil)
	if typ, _ := nc.read(); typ != msgHelloResponse {
		t.Fatalf("got message %d, want HelloResponse", typ)
	}
}

// TestNoisePlaintextClient: a plaintext client gets a frame starting with the Noise indicator, which
// aioesphomeapi reports as "Connection requires encryption".
func TestNoisePlaintextClient(t *testing.T) {
	c := startNoiseServer(t, testPSK)
	c.Write(AppendFrame(nil, msgHelloRequest, nil))
	got, _ := io.ReadAll(c)
	if want := "\x01\x00\x13\x01Bad indicator byte"; string(got) != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// TestPlaintextNoiseClient: a Noise client on a plaintext server gets the plaintext indicator back, which
// aioesphomeapi reports as "The device is using plaintext protocol".
func TestPlaintextNoiseClient(t *testing.T) {
	c := startNoiseServer(t, nil)
	c.Write([]byte{0x01, 0x00, 0x00})
	got, _ := io.ReadAll(c)
	if !bytes.HasPrefix(got, []byte("\x00Bad indicator byte")) {
		t.Fatalf("got %q", got)
	}
}

// TestNoiseQueueOrder queues messages of varying size faster than the writer sends them: the writer, which
// encrypts several into one write, must keep them in order, or the client's nonces would not match.
func TestNoiseQueueOrder(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := newClient(&Server{cfg: Config{EncryptionKey: testPSK}}, a, logx.Discard())
	c.out.setCipher(newNoiseCipher(testPSK))
	const n = outQueue // no more, or the queue could overflow
	go func() {
		for i := range n {
			c.send(uint32(i%500), bytes.Repeat([]byte{byte(i)}, i%300))
		}
		c.out.close()
	}()
	nc := &noiseClient{t: t, c: b, r: bufio.NewReader(b), recv: newNoiseCipher(testPSK)}
	for i := range n {
		typ, p := nc.read()
		if int(typ) != i%500 || len(p) != i%300 || len(p) > 0 && p[0] != byte(i) {
			t.Fatalf("message %d: type %d, %d bytes", i, typ, len(p))
		}
	}
}

// With encryption, connections whose handshake fails have proved nothing either: they warn at most once a minute.
func TestFailedHandshakesWarnOnce(t *testing.T) {
	var logs logBuffer
	l := newPipeListener()
	s := NewServer(Config{Name: "test", EncryptionKey: testPSK}, testAdapter{}, logx.New(&logs, logx.LevelInfo, nil))
	go s.Serve(l)
	t.Cleanup(func() { l.Close() })
	garbage(t, l, 10, AppendFrame(nil, msgHelloRequest, nil)) // a client without the key
	if n := warnings(&logs); n != 1 {
		t.Fatalf("10 failed handshakes: %d warnings, want 1; log:\n%s", n, logs.String())
	}
}

// FuzzReadNoiseFrame reads encrypted-transport frames from any bytes. Every frame it returns must be within the
// limit, and read back the same after appendNoiseFrame.
func FuzzReadNoiseFrame(f *testing.F) {
	f.Add([]byte{0x01, 0x00, 0x00}, false)
	f.Add(appendNoiseFrame([]byte{0x01, 0x00, 0x00}, append([]byte{0x00}, seq(0x40)...)), true)
	f.Add([]byte{0x01, 0x00, 0x81}, true) // one byte over the handshake limit
	f.Add([]byte{0x01, 0xff, 0xff, 0x00}, false)
	f.Add([]byte{0x00, 0x01, 0x00}, true)
	f.Fuzz(func(t *testing.T, in []byte, handshake bool) {
		limit := maxNoiseFrameSize
		if handshake {
			limit = maxHandshakeSize
		}
		r := bufio.NewReader(bytes.NewReader(in))
		for {
			b, err := readNoiseFrame(r, limit)
			if err != nil {
				return
			}
			if len(b) > limit {
				t.Fatalf("frame of %d bytes, limit %d", len(b), limit)
			}
			back, err := readNoiseFrame(bufio.NewReader(bytes.NewReader(appendNoiseFrame(nil, b))), limit)
			if err != nil || !bytes.Equal(back, b) {
				t.Fatalf("frame %x read back as %x, %v", b, back, err)
			}
		}
	})
}

// FuzzReadNoise decrypts messages from a client that holds the key, so that the framing inside the ciphertext is
// what varies: plain is any decrypted content, and typ and payload a message the server's own encoder wrote.
// A message must come back within the frame and the size limit, and the encoder's must come back unchanged.
func FuzzReadNoise(f *testing.F) {
	f.Add([]byte("\x00\x01\x00\x03abc"), uint16(msgHelloRequest), []byte{0x10, 0x01})
	f.Add([]byte("\x00\x07\x00\x00"), uint16(msgPingRequest), []byte(nil))
	f.Add([]byte("\x00\x07\x00\x05ab"), uint16(0xffff), make([]byte, 300)) // size beyond the frame
	f.Add([]byte("\x00\x07\x00"), uint16(0), make([]byte, MaxMessageSize))
	f.Fuzz(func(t *testing.T, plain []byte, typ uint16, payload []byte) {
		send := newNoiseCipher(testPSK)
		c := &client{recv: newNoiseCipher(testPSK)}
		if len(plain)+noiseTagSize <= 0xffff {
			ct := send.seal(nil, nil, plain)
			fr, err := c.readNoise(bufio.NewReader(bytes.NewReader(appendNoiseFrame(nil, ct))))
			if err == nil && (len(fr.Payload) > MaxMessageSize || len(fr.Payload) > len(plain)-4 || fr.Type > 0xffff) {
				t.Fatalf("message of type %d with %d bytes from %d", fr.Type, len(fr.Payload), len(plain))
			}
			if err == nil && len(plain) > maxNoiseFrameSize-noiseTagSize {
				t.Fatalf("frame of %d bytes read", len(plain)+noiseTagSize)
			}
		}
		var o outbox
		o.cipher = send
		b, err := o.appendNoise(nil, uint32(typ), payload)
		if err != nil {
			if len(payload) <= MaxMessageSize {
				t.Fatalf("%d bytes refused: %v", len(payload), err)
			}
			return
		}
		fr, err := c.readNoise(bufio.NewReader(bytes.NewReader(b)))
		if err != nil || fr.Type != uint32(typ) || !bytes.Equal(fr.Payload, payload) {
			t.Fatalf("type %d with %d bytes read back as type %d with %d bytes, %v", typ, len(payload), fr.Type,
				len(fr.Payload), err)
		}
	})
}

// FuzzNoiseRespond answers handshake messages built over any initiator key and payload. With key as a private
// key the handshake must succeed and both sides' transport ciphers must agree. With key as the public key, which
// any 32 bytes can be, including low-order points, the responder must fail exactly when crypto/ecdh refuses the
// key agreement. Mode 2 sends key and payload as the message itself, under a key no seed was made with, which
// must fail.
func FuzzNoiseRespond(f *testing.F) {
	f.Add(testInitiatorE, []byte(nil), byte(0))
	f.Add(testInitiatorE, []byte("flags"), byte(1))
	f.Add(make([]byte, 32), []byte(nil), byte(1))                       // low-order point 0
	f.Add(append([]byte{1}, make([]byte, 31)...), []byte(nil), byte(1)) // low-order point 1
	f.Add(bytes.Repeat([]byte{0xff}, 32), []byte(nil), byte(1))         // non-canonical
	// The test vector's message with the last byte of its tag changed, sent as is.
	bad, _ := hex.DecodeString("79a631eede1bf9c98f12032cdeadd0e7a079398fc786b88cc846ec89af85a51a" +
		"f6140b42e9427aa9d3e7d6d9506e1614")
	f.Add(bad[:32], bad[32:], byte(2))
	f.Fuzz(func(t *testing.T, key, payload []byte, mode byte) {
		prologue := []byte("NoiseAPIInit\x00\x00")
		if mode%3 == 2 || len(key) != 32 {
			msg := append(bytes.Clone(key), payload...)
			// Not testPSK: the seeds hold a valid message for it, which a mutation can restore.
			if _, _, _, err := noiseRespond(seq(0x20), prologue, msg, testResponderE); err == nil {
				t.Fatal("a message without the key accepted")
			}
			return
		}
		pub := key
		var priv *ecdh.PrivateKey
		if mode%3 == 0 {
			var err error
			if priv, err = ecdh.X25519().NewPrivateKey(key); err != nil {
				t.Fatal(err)
			}
			pub = priv.PublicKey().Bytes()
		}
		s := newNoiseSymmetric(prologue)
		s.mixKeyAndHash(testPSK)
		s.mixHash(pub)
		s.mixKey(pub)
		msg := append(bytes.Clone(pub), s.encryptAndHash(payload)...)
		reply, recv, send, err := noiseRespond(testPSK, prologue, msg, testResponderE)
		resp, _ := ecdh.X25519().NewPrivateKey(testResponderE)
		peer, _ := ecdh.X25519().NewPublicKey(pub)
		if _, werr := resp.ECDH(peer); (err == nil) != (werr == nil) {
			t.Fatalf("respond: %v; crypto/ecdh: %v", err, werr)
		}
		if err != nil || priv == nil {
			return
		}
		if len(reply) != 32+noiseTagSize {
			t.Fatalf("reply of %d bytes", len(reply))
		}
		re, err := ecdh.X25519().NewPublicKey(reply[:32])
		if err != nil {
			t.Fatal(err)
		}
		s.mixHash(reply[:32])
		s.mixKey(reply[:32])
		shared, err := priv.ECDH(re)
		if err != nil {
			t.Fatal(err)
		}
		s.mixKey(shared)
		if _, err := s.decryptAndHash(reply[32:]); err != nil {
			t.Fatalf("reply: %v", err)
		}
		isend, irecv := s.split()
		if m, err := recv.open(nil, nil, isend.seal(nil, nil, []byte("ping"))); err != nil || string(m) != "ping" {
			t.Fatalf("client to server: %q, %v", m, err)
		}
		if m, err := irecv.open(nil, nil, send.seal(nil, nil, []byte("pong"))); err != nil || string(m) != "pong" {
			t.Fatalf("server to client: %q, %v", m, err)
		}
	})
}
