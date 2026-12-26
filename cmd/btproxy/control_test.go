package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble/fake"
)

type fakeScanCtrl struct {
	*fake.Adapter
	interval   time.Duration
	window     time.Duration
	connWindow time.Duration
	paused     bool
}

func (f *fakeScanCtrl) SetHCIScan(interval, window, connWindow time.Duration, paused bool) {
	if interval > 0 {
		f.interval = interval
	}
	if window > 0 {
		f.window = window
	}
	if connWindow >= 0 {
		f.connWindow = connWindow
	}
	f.paused = paused
}

func (f *fakeScanCtrl) HCIScanProfile() (time.Duration, time.Duration, time.Duration, bool) {
	return f.interval, f.window, f.connWindow, f.paused
}

func TestControlSocket(t *testing.T) {
	a, err := newApp(flag.NewFlagSet("btproxy", flag.ContinueOnError), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctrl := &fakeScanCtrl{
		Adapter:    &fake.Adapter{Addr: 0x112233445566},
		interval:   320 * time.Millisecond,
		window:     29 * time.Millisecond,
		connWindow: 30 * time.Millisecond,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	a.addNode(0, "test", ctrl, ln, nil)

	sock := filepath.Join(t.TempDir(), "btproxy.sock")
	if err := a.startControl(sock); err != nil {
		t.Fatal(err)
	}
	defer a.closeControl()

	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	send := func(req string) controlResp {
		t.Helper()
		if _, err := c.Write([]byte(req + "\n")); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(c).ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var resp controlResp
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	if r := send(`{"cmd":"ping"}`); !r.OK {
		t.Fatalf("ping failed: %+v", r)
	}
	if r := send(`{"cmd":"status"}`); !r.OK || r.IntervalMS != 320 || r.WindowMS != 29 || r.Paused {
		t.Fatalf("status unexpected: %+v", r)
	}
	if r := send(`{"cmd":"set_scan","interval_ms":1280,"window_ms":30,"paused":true}`); !r.OK {
		t.Fatalf("set_scan failed: %+v", r)
	}
	if ctrl.interval != 1280*time.Millisecond || ctrl.window != 30*time.Millisecond || !ctrl.paused {
		t.Fatalf("controller not updated: %+v", ctrl)
	}
	if r := send(`{"cmd":"bogus"}`); r.OK || r.Error == "" {
		t.Fatalf("expected error on unknown cmd, got %+v", r)
	}
	if r := send(`{"cmd":"set_adv_deny","adv_deny":"AA:BB:CC:DD:EE:01","adv_deny_random":false}`); !r.OK {
		t.Fatalf("set_adv_deny failed: %+v", r)
	}
	if r := send(`{"cmd":"set_adv_deny","adv_deny":"not-a-filter"}`); r.OK || r.Error == "" {
		t.Fatalf("expected error on invalid set_adv_deny, got %+v", r)
	}

	// Passive seen cache populated from fake.Adapter without any explicit scan command.
	deadline := time.Now().Add(3 * time.Second)
	for {
		r := send(`{"cmd":"seen"}`)
		if r.OK && len(r.Seen) > 0 {
			d := r.Seen[0]
			if d.Address != "AA:BB:CC:DD:EE:01" || d.Name != "fake" || !d.Connectable || d.Manufacturer != 0xffff || d.MfgData != "0102" || d.Flags == nil || *d.Flags != 0x06 {
				t.Fatalf("unexpected seen device: %+v", d)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for passive seen device")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
