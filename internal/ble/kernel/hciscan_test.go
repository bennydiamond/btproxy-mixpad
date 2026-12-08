package kernel

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

func waitUntil(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestHCIScanLifecycleAndProfile(t *testing.T) {
	k := newFakeKernel()
	opt := Options{
		BondDir:        t.TempDir(),
		Log:            logx.Discard(),
		tick:           20 * time.Millisecond,
		stackCheck:     time.Hour,
		HCIScan:        true,
		ScanInterval:   320 * time.Millisecond,
		ScanWindow:     64 * time.Millisecond,
		ConnScanWindow: 30 * time.Millisecond,
	}

	a, err := open("hci0", opt, k)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	a.SetScanMode(ble.ScanPassive)
	stop, err := a.Scan(func(ble.Advert) {})
	if err != nil {
		t.Fatal(err)
	}

	waitUntil(t, func() bool {
		c, n := k.lastHCIScan()
		return n > 0 && c.enable && !c.active && c.interval == 320*time.Millisecond && c.window == 64*time.Millisecond
	})
	if mons, disc := k.state(); mons != 0 || disc {
		t.Fatalf("expected no mgmt discovery in HCIScan mode, got monitors=%d disc=%v", mons, disc)
	}

	// Runtime profile change (e.g., radio pressure reduce to 2% at 1280ms).
	a.SetHCIScan(1280*time.Millisecond, 30*time.Millisecond, 30*time.Millisecond, false)
	waitUntil(t, func() bool {
		c, _ := k.lastHCIScan()
		return c.enable && c.interval == 1280*time.Millisecond && c.window == 30*time.Millisecond
	})

	// Host pause stops HCI scan without closing Scan().
	a.SetHCIScan(0, 0, -1, true)
	waitUntil(t, func() bool {
		c, _ := k.lastHCIScan()
		return !c.enable
	})
	if st := a.ScanStatus(); st.State != ble.ScanIdle {
		t.Fatalf("expected ScanIdle while hostPaused, got %v", st.State)
	}

	// Resume restores previous profile.
	a.SetHCIScan(320*time.Millisecond, 64*time.Millisecond, 30*time.Millisecond, false)
	waitUntil(t, func() bool {
		c, _ := k.lastHCIScan()
		return c.enable && c.interval == 320*time.Millisecond && c.window == 64*time.Millisecond
	})

	stop()
	waitUntil(t, func() bool {
		c, _ := k.lastHCIScan()
		return !c.enable
	})
}

func TestHCIScanConnWindowAndKernelOverwrite(t *testing.T) {
	k := newFakeKernel()
	opt := Options{
		BondDir:        t.TempDir(),
		Log:            logx.Discard(),
		tick:           20 * time.Millisecond,
		stackCheck:     time.Hour,
		HCIScan:        true,
		ScanInterval:   320 * time.Millisecond,
		ScanWindow:     100 * time.Millisecond,
		ConnScanWindow: 30 * time.Millisecond,
	}

	a, err := open("hci0", opt, k)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	stop, err := a.Scan(func(ble.Advert) {})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	waitUntil(t, func() bool {
		c, n := k.lastHCIScan()
		return n > 0 && c.enable && c.window == 100*time.Millisecond
	})

	// Simulate an open connection: window drops to ConnScanWindow (30ms).
	a.mu.Lock()
	a.conns[testPeer] = &conn{a: a, addr: testPeer}
	a.mu.Unlock()
	a.kickSupervisor()
	waitUntil(t, func() bool {
		c, _ := k.lastHCIScan()
		return c.enable && c.window == 30*time.Millisecond
	})

	// Disconnect restores 100ms.
	a.mu.Lock()
	delete(a.conns, testPeer)
	a.mu.Unlock()
	a.kickSupervisor()
	waitUntil(t, func() bool {
		c, _ := k.lastHCIScan()
		return c.enable && c.window == 100*time.Millisecond
	})

	// Simulate kernel overwriting scan parameters via monitor callback.
	_, before := k.lastHCIScan()
	k.mu.Lock()
	mon := k.mon
	k.mu.Unlock()
	fn := mon.onCmd.Load()
	if fn == nil {
		t.Fatal("expected OnCommand callback to be registered")
	}
	params := make([]byte, 7)
	params[0] = 0x00 // passive
	binary.LittleEndian.PutUint16(params[1:3], 0x0012)
	binary.LittleEndian.PutUint16(params[3:5], 0x0012)
	(*fn)(hciOpLESetScanParams, params)

	waitUntil(t, func() bool {
		_, after := k.lastHCIScan()
		return after > before
	})
}
