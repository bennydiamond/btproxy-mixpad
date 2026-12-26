//go:build !nonoise

package api

import (
	"encoding/base64"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// keyRecorder stands in for the proxy's key store.
type keyRecorder struct {
	mu   sync.Mutex
	keys [][]byte
	err  error
}

func (k *keyRecorder) set(key []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return k.err
	}
	k.keys = append(k.keys, key)
	return nil
}

func (k *keyRecorder) got() [][]byte {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([][]byte(nil), k.keys...)
}

// startKeyServer starts a server with key and, unless rec is nil, a key store, and returns a raw connection.
func startKeyServer(t *testing.T, key []byte, rec *keyRecorder) net.Conn {
	t.Helper()
	cfg := Config{Name: "test", MAC: "AA:BB:CC:00:11:22", EncryptionKey: key}
	if rec != nil {
		cfg.SetKey = rec.set
	}
	c := dialServer(t, testAdapter{}, withConfig(cfg)).c
	c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

func setKeyPayload(s string) []byte {
	var e enc
	e.str(1, s)
	return e.b
}

// helloNoise sends Hello over nc and reads the answer, which every other message waits for.
func helloNoise(t *testing.T, nc *noiseClient) {
	t.Helper()
	if nc.send == nil {
		t.Fatal("handshake not completed")
	}
	nc.write(msgHelloRequest, nil)
	if typ, _ := nc.read(); typ != msgHelloResponse {
		t.Fatalf("got message %d, want HelloResponse", typ)
	}
}

// setKeyNoise sends NoiseEncryptionSetKeyRequest over nc and returns the success field.
func setKeyNoise(t *testing.T, nc *noiseClient, s string) bool {
	t.Helper()
	nc.write(msgNoiseEncryptionSetKeyRequest, setKeyPayload(s))
	typ, p := nc.read()
	if typ != msgNoiseEncryptionSetKeyResponse {
		t.Fatalf("got message %d, want NoiseEncryptionSetKeyResponse", typ)
	}
	fs, err := fields(p)
	if err != nil {
		t.Fatal(err)
	}
	return fieldValue(fs, 1) == 1
}

func deviceInfoNoise(t *testing.T, nc *noiseClient) []field {
	t.Helper()
	nc.write(msgDeviceInfoRequest, nil)
	typ, p := nc.read()
	if typ != msgDeviceInfoResponse {
		t.Fatalf("got message %d, want DeviceInfoResponse", typ)
	}
	fs, err := fields(p)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

var newKey = base64.StdEncoding.EncodeToString(seq(0x40))

// Home Assistant's path for a device without a key: device info over plaintext says the device is
// provisionable, then a session with the all-zeros key carries the new key.
func TestProvisionOverZeroKey(t *testing.T) {
	rec := &keyRecorder{}
	tc := dialServer(t, testAdapter{}, withConfig(Config{Name: "test", SetKey: rec.set}))
	tc.send(msgHelloRequest, nil)
	tc.expect(msgHelloResponse)
	tc.send(msgDeviceInfoRequest, nil)
	fs := tc.expect(msgDeviceInfoResponse)
	if fieldValue(fs, 19) != 1 || fieldValue(fs, 26) != 1 {
		t.Fatalf("api_encryption_supported %d, provisionable %d; want both", fieldValue(fs, 19), fieldValue(fs, 26))
	}

	c := startKeyServer(t, nil, rec)
	nc, hello, _ := noiseHandshakeAsClient(t, c, zeroKey[:])
	if nc.send == nil {
		t.Fatalf("handshake with the all-zeros key not completed; server hello %q", hello)
	}
	helloNoise(t, nc)
	if !setKeyNoise(t, nc, newKey) {
		t.Fatal("key refused")
	}
	if got := rec.got(); len(got) != 1 || string(got[0]) != string(seq(0x40)) {
		t.Fatalf("keys saved %x", got)
	}
	// One change at a time: the restart that applies it is pending.
	if setKeyNoise(t, nc, base64.StdEncoding.EncodeToString(seq(0x60))) {
		t.Error("second key taken before the restart")
	}
}

// A key in plaintext is refused, though ESPHome still takes it until 2027.2.
func TestProvisionRefusedInPlaintext(t *testing.T) {
	rec := &keyRecorder{}
	tc := dialServer(t, testAdapter{}, withConfig(Config{Name: "test", SetKey: rec.set}))
	tc.send(msgHelloRequest, nil)
	tc.expect(msgHelloResponse)
	tc.send(msgNoiseEncryptionSetKeyRequest, setKeyPayload(newKey))
	if fs := tc.expect(msgNoiseEncryptionSetKeyResponse); fieldValue(fs, 1) != 0 {
		t.Error("key taken in plaintext")
	}
	if len(rec.got()) != 0 {
		t.Error("key saved")
	}
}

// Without a key store the proxy claims no encryption support, so Home Assistant does not try, and a client with
// the all-zeros key is told encryption is not configured.
func TestNotProvisionable(t *testing.T) {
	tc := dialServer(t, testAdapter{}, withConfig(Config{Name: "test"}))
	tc.send(msgHelloRequest, nil)
	tc.expect(msgHelloResponse)
	tc.send(msgDeviceInfoRequest, nil)
	fs := tc.expect(msgDeviceInfoResponse)
	if fieldValue(fs, 19) != 0 || fieldValue(fs, 26) != 0 {
		t.Fatalf("api_encryption_supported %d, provisionable %d; want neither", fieldValue(fs, 19), fieldValue(fs, 26))
	}
	c := startKeyServer(t, nil, nil)
	c.Write([]byte{0x01, 0x00, 0x00})
	got, _ := io.ReadAll(c)
	if string(got) != "\x00Bad indicator byte" {
		t.Fatalf("got %q", got)
	}
}

// With a key, a client that has it can replace or clear it; the all-zeros key gets nowhere.
func TestReplaceAndClearKey(t *testing.T) {
	rec := &keyRecorder{}
	c := startKeyServer(t, testPSK, rec)
	nc, _, _ := noiseHandshakeAsClient(t, c, testPSK)
	helloNoise(t, nc)
	if fs := deviceInfoNoise(t, nc); fieldValue(fs, 19) != 1 || fieldValue(fs, 26) != 0 {
		t.Fatalf("api_encryption_supported %d, provisionable %d", fieldValue(fs, 19), fieldValue(fs, 26))
	}
	if !setKeyNoise(t, nc, base64.StdEncoding.EncodeToString(testPSK)) {
		t.Error("the same key refused")
	}
	if len(rec.got()) != 0 {
		t.Error("the same key saved again")
	}
	if !setKeyNoise(t, nc, "") {
		t.Fatal("clearing refused")
	}
	if got := rec.got(); len(got) != 1 || got[0] != nil {
		t.Fatalf("keys saved %x, want one nil", got)
	}

	c = startKeyServer(t, testPSK, rec)
	_, _, msg2 := noiseHandshakeAsClient(t, c, zeroKey[:])
	if string(msg2) != "\x01Handshake MAC failure" {
		t.Fatalf("all-zeros key on a keyed proxy: %q", msg2)
	}
}

func TestBadKeysRefused(t *testing.T) {
	rec := &keyRecorder{}
	c := startKeyServer(t, testPSK, rec)
	nc, _, _ := noiseHandshakeAsClient(t, c, testPSK)
	helloNoise(t, nc)
	for _, k := range []string{"not base64!", base64.StdEncoding.EncodeToString(seq(0)[:16]),
		base64.StdEncoding.EncodeToString(zeroKey[:])} {
		if setKeyNoise(t, nc, k) {
			t.Errorf("%q taken", k)
		}
	}
	rec.err = errors.New("disk full")
	if setKeyNoise(t, nc, newKey) {
		t.Error("taken though not saved")
	}
	rec.err = nil
	if !setKeyNoise(t, nc, newKey) {
		t.Error("refused after a failed save")
	}
}

// A key server without SetKey refuses changes.
func TestKeyFixed(t *testing.T) {
	c := startKeyServer(t, testPSK, nil)
	nc, _, _ := noiseHandshakeAsClient(t, c, testPSK)
	helloNoise(t, nc)
	if setKeyNoise(t, nc, newKey) {
		t.Error("fixed key replaced")
	}
}

// A Bluetooth message sent to the clients while Home Assistant opens its session with the all-zeros key must
// not reach it in plaintext ahead of the server hello, which would break the handshake.
func TestProvisionHandshakeNotBroadcastTo(t *testing.T) {
	rec := &keyRecorder{}
	tc := dialServer(t, testAdapter{}, withConfig(Config{Name: "test", SetKey: rec.set}))
	waitFor(t, "the client", func() bool { return clientCount(tc.s) == 1 })
	tc.s.broadcast(msgBTGATTNotifyDataResponse, encAddrHandleData(testAddr, 1, []byte{1}))
	tc.c.SetDeadline(time.Now().Add(5 * time.Second))
	nc, _, _ := noiseHandshakeAsClient(t, tc.c, zeroKey[:])
	helloNoise(t, nc)
}
