package kernel

import (
	"encoding/binary"
	"math"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
)

const (
	defaultHCIScanInterval = 320 * time.Millisecond
	defaultHCIScanWindow   = 30 * time.Millisecond

	hciOpLESetScanParams = 0x200b
	hciOpLESetScanEnable = 0x200c
	hciScanTick          = 625 * time.Microsecond
	hciMinTicks          = 0x0004
	hciMaxTicks          = 0x4000
)

type hciScanState struct {
	known         bool
	enabled       bool
	active        bool
	intervalTicks uint16
	windowTicks   uint16
}

func scanTicks(d time.Duration) uint16 {
	if d <= 0 {
		return hciMinTicks
	}
	ticks := math.Round(float64(d) / float64(hciScanTick))
	if ticks < hciMinTicks {
		return hciMinTicks
	}
	if ticks > hciMaxTicks {
		return hciMaxTicks
	}
	return uint16(ticks)
}

// applyHCIScan configures and enables or disables raw HCI LE scanning instead of kernel discovery.
func (a *Adapter) applyHCIScan(want, connecting, paused, hostPaused bool) error {
	a.scan.SetActiveOnly(false)
	enable := want && !connecting && !paused && !hostPaused
	active := a.scan.Effective() == ble.ScanActive

	a.mu.Lock()
	interval := a.hciInterval
	window := a.hciWindow
	if len(a.conns) > 0 && a.hciConnWindow > 0 && a.hciConnWindow < window {
		window = a.hciConnWindow
	}
	a.mu.Unlock()

	ivTicks := scanTicks(interval)
	winTicks := scanTicks(window)
	if winTicks > ivTicks {
		winTicks = ivTicks
	}
	next := hciScanState{
		known:         true,
		enabled:       enable,
		active:        active,
		intervalTicks: ivTicks,
		windowTicks:   winTicks,
	}
	if !a.hciDirty.Swap(false) && a.hciLast == next {
		return nil
	}
	if !enable && !a.hciLast.enabled && a.hciLast.known {
		// Already disabled (e.g. connecting): do not send a redundant disable that would kill the kernel's connect scan.
		return nil
	}
	a.activeScan.Store(enable && active)
	a.hciApplying.Store(true)
	err := a.sys.applyHCIScan(a.index, enable, active, interval, window)
	a.hciApplying.Store(false)
	if err != nil {
		a.hciLast = hciScanState{}
		return err
	}
	a.hciLast = next
	return nil
}

// onHCICommand watches outgoing LE scan commands on the HCI monitor and kicks the supervisor if the
// kernel overwrote our scan parameters or disabled scanning behind our back.
func (a *Adapter) onHCICommand(op uint16, params []byte) {
	if a.hciApplying.Load() || a.pause.Connecting() {
		return
	}
	switch op {
	case hciOpLESetScanParams:
		if len(params) < 5 {
			return
		}
		active := params[0] == 0x01
		iv := binary.LittleEndian.Uint16(params[1:3])
		win := binary.LittleEndian.Uint16(params[3:5])
		a.mu.Lock()
		wantIv := scanTicks(a.hciInterval)
		wantWin := scanTicks(a.hciWindow)
		if len(a.conns) > 0 && a.hciConnWindow > 0 && a.hciConnWindow < a.hciWindow {
			wantWin = scanTicks(a.hciConnWindow)
		}
		a.mu.Unlock()
		if wantWin > wantIv {
			wantWin = wantIv
		}
		if active != (a.scan.Effective() == ble.ScanActive) || iv != wantIv || win != wantWin {
			a.mu.Lock()
			want := len(a.scanFns) > 0 && !a.hostPaused
			a.mu.Unlock()
			if want {
				a.hciDirty.Store(true)
				a.kickSupervisor()
			}
		}
	case hciOpLESetScanEnable:
		if len(params) < 1 {
			return
		}
		en := params[0] == 0x01
		if !en {
			a.mu.Lock()
			want := len(a.scanFns) > 0 && !a.hostPaused
			a.mu.Unlock()
			if want && !a.pause.Connecting() {
				a.hciDirty.Store(true)
				a.kickSupervisor()
			}
		}
	}
}
