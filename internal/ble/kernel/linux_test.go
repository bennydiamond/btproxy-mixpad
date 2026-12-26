//go:build linux

package kernel

import (
	"bytes"
	"errors"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// A link that drops in its first seconds reports ENOTCONN after as long as it was up, and is worth retrying however
// long that took. HCI reason 0x3e has no errno of its own and reports ENOSYS within half a second.
func TestClassifyConnect(t *testing.T) {
	if err := classifyConnect(unix.ENOTCONN); !errors.Is(err, errLinkLost) {
		t.Errorf("ENOTCONN: %v", err)
	}
	var perm permanentError
	if err := classifyConnect(unix.EPERM); !errors.As(err, &perm) {
		t.Errorf("EPERM: %v", err)
	}
	if err := classifyConnect(unix.ETIMEDOUT); errors.Is(err, errLinkLost) || errors.Is(err, errRadio) || errors.As(err, &perm) {
		t.Errorf("ETIMEDOUT: %v", err)
	}
}

// The kernel names a script's process after the script, so running /etc/init.d/bluetoothd looks like bluetoothd.
// Package managers do that to stop it just as they remove it, which must not read as BlueZ being in use.
func TestIsBluetoothd(t *testing.T) {
	for _, tc := range []struct {
		name, comm, cmdline string
		want                bool
	}{
		{"daemon", "bluetoothd\n", "/usr/bin/bluetoothd\x00-n\x00", true},
		{"daemon with options", "bluetoothd\n", "/usr/libexec/bluetooth/bluetoothd\x00-E\x00", true},
		{"unreadable command line", "bluetoothd\n", "", true},
		{"OpenWrt init script", "bluetoothd\n", "/bin/sh\x00/etc/rc.common\x00/etc/init.d/bluetoothd\x00stop\x00", false},
		{"another init script path", "bluetoothd\n", "/bin/sh\x00/etc/rc.d/init.d/bluetoothd\x00stop\x00", false},
		{"another program", "btproxy\n", "/usr/bin/btproxy\x00", false},
	} {
		if got := isBluetoothd([]byte(tc.comm), []byte(tc.cmdline)); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// mgmtPeer is a management socket whose kernel end is the test. wrap, if given, stands between the socket and its
// file, and is in place before the socket starts reading.
func mgmtPeer(t *testing.T, wrap ...func(*os.File) io.ReadWriteCloser) (*mgmtSocket, *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	m := newMgmtSocket(os.NewFile(uintptr(fds[0]), "mgmt"), 0, func(uint16, []byte) {})
	peer := os.NewFile(uintptr(fds[1]), "peer")
	for _, w := range wrap {
		m.f = w(m.f.(*os.File))
	}
	go m.read()
	t.Cleanup(func() { peer.Close(); m.Close() })
	return m, peer
}

// complete sends Command Complete for a command, with the address its reply starts with.
func complete(t *testing.T, peer *os.File, op uint16, status byte, param []byte) {
	t.Helper()
	data := append([]byte{byte(op), byte(op >> 8), status}, param...)
	pkt := append([]byte{evCmdComplete, 0, 0, 0, byte(len(data)), 0}, data...)
	if _, err := peer.Write(pkt); err != nil {
		t.Fatal(err)
	}
}

// expectCommand waits for the next command to reach the kernel end.
func expectCommand(t *testing.T, peer *os.File) {
	t.Helper()
	if _, err := peer.Read(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
}

// Pairings take seconds and end in any order, so a reply must reach the command for its device.
func TestMgmtRepliesMatchTheDevice(t *testing.T) {
	m, peer := mgmtPeer(t)
	devA, devB := addrInfo(0xa, bdAddrLEPublic), addrInfo(0xb, bdAddrLEPublic)
	type result struct {
		data []byte
		err  error
	}
	pair := func(addr []byte) chan result {
		ch := make(chan result, 1)
		go func() {
			d, err := m.Command(opPairDevice, append(append([]byte(nil), addr...), ioCapNoInputNoOutput), 5*time.Second)
			ch <- result{d, err}
		}()
		expectCommand(t, peer)
		return ch
	}
	a := pair(devA)
	b := pair(devB)
	complete(t, peer, opPairDevice, 5, devB) // B fails first
	if r := <-b; !isStatus(r.err, 5) {
		t.Errorf("B got %v", r.err)
	}
	select {
	case r := <-a:
		t.Fatalf("A got B's reply: %v", r.err)
	case <-time.After(50 * time.Millisecond):
	}
	complete(t, peer, opPairDevice, 0, devA)
	if r := <-a; r.err != nil || !bytes.Equal(r.data, devA) {
		t.Errorf("A got % x, %v", r.data, r.err)
	}
}

// A reply that comes after its command gave up must not answer the next command for another device.
func TestMgmtLateReplyIsDropped(t *testing.T) {
	m, peer := mgmtPeer(t)
	devA, devB := addrInfo(0xa, bdAddrLEPublic), addrInfo(0xb, bdAddrLEPublic)
	go m.Command(opDisconnect, devA, time.Millisecond)
	expectCommand(t, peer)
	time.Sleep(30 * time.Millisecond)
	ch := make(chan error, 1)
	go func() {
		_, err := m.Command(opDisconnect, devB, 5*time.Second)
		ch <- err
	}()
	expectCommand(t, peer)
	complete(t, peer, opDisconnect, 2, devA)
	select {
	case err := <-ch:
		t.Fatalf("B got A's reply: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	complete(t, peer, opDisconnect, 0, devB)
	if err := <-ch; err != nil {
		t.Error(err)
	}
}

// A refusal may come as Command Status, with no address to match: the oldest command takes it, as there is no other way.
func TestMgmtStatusWithoutAddress(t *testing.T) {
	m, peer := mgmtPeer(t)
	ch := make(chan error, 1)
	go func() {
		_, err := m.Command(opPairDevice, append(addrInfo(0xa, bdAddrLEPublic), 3), 5*time.Second)
		ch <- err
	}()
	expectCommand(t, peer)
	complete(t, peer, opPairDevice, 0x0d, nil)
	if err := <-ch; !isStatus(err, 0x0d) {
		t.Errorf("got %v", err)
	}
}

// zeroWrite is a management socket of Linux before 4.6 for a command it does not know: the write sends nothing and
// returns 0, which Go reports as unexpected EOF. written is closed at the first write.
type zeroWrite struct {
	*os.File
	written chan struct{}
	once    *sync.Once
}

func (z zeroWrite) Write([]byte) (int, error) {
	z.once.Do(func() { close(z.written) })
	return 0, io.ErrUnexpectedEOF
}

// The kernel still answers such a command with Command Status (Unknown Command), so that the caller can fall back.
func TestMgmtUnknownCommandOnOldKernel(t *testing.T) {
	z := zeroWrite{written: make(chan struct{}), once: new(sync.Once)}
	m, peer := mgmtPeer(t, func(f *os.File) io.ReadWriteCloser { z.File = f; return z })
	ch := make(chan error, 1)
	go func() {
		_, err := m.Command(opAddAdvMonitor, nil, 5*time.Second)
		ch <- err
	}()
	<-z.written // the command waits for its reply from here on
	status(t, peer, opAddAdvMonitor, mgmtStatusUnknownCommand)
	if err := <-ch; !isStatus(err, mgmtStatusUnknownCommand) {
		t.Errorf("got %v", err)
	}
}

// status sends Command Status for a command.
func status(t *testing.T, peer *os.File, op uint16, st byte) {
	t.Helper()
	pkt := []byte{evCmdStatus, 0, 0, 0, 3, 0, byte(op), byte(op >> 8), st}
	if _, err := peer.Write(pkt); err != nil {
		t.Fatal(err)
	}
}

func TestBdaddr(t *testing.T) {
	if got := bdaddr(0xf424a206a947); got != [6]byte{0xf4, 0x24, 0xa2, 0x06, 0xa9, 0x47} {
		t.Errorf("% x", got)
	}
}

func TestClassifyRadioFailure(t *testing.T) {
	if err := classifyConnect(unix.ENOSYS); !errors.Is(err, errRadio) {
		t.Errorf("ENOSYS: %v", err)
	}
}

// Close must not wait for pairing to end. An ATT request that times out closes the socket while Secure may be
// waiting on a peer that went silent in SMP, and Close on a socket in the runtime's poller waits for every
// reference to the file to be dropped.
func TestCloseEndsSecureWait(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fds[1]) })
	// A full send buffer is not writable, as a socket that waits for encryption is not.
	unix.SetsockoptInt(fds[0], unix.SOL_SOCKET, unix.SO_SNDBUF, 4096)
	for buf := make([]byte, 4096); ; {
		if _, err := unix.Write(fds[0], buf); err != nil {
			break
		}
	}
	f := os.NewFile(uintptr(fds[0]), "att")
	raw, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan error, 1)
	go func() { ch <- awaitWritable(raw, 10*time.Second) }()
	time.Sleep(3 * pollStep * time.Millisecond) // well into the wait
	start := time.Now()
	f.Close()
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Close took %v", d)
	}
	select {
	case err := <-ch:
		if !errors.Is(err, ble.ErrNotConnected) {
			t.Errorf("got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the wait did not end with Close")
	}
}
