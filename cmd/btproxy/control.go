package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
)

const maxSeenDevices = 1024

// hciScanController is implemented by adapters that support runtime raw HCI scan profile changes.
type hciScanController interface {
	SetHCIScan(interval, window, connWindow time.Duration, paused bool)
	HCIScanProfile() (interval, window, connWindow time.Duration, paused bool)
}

type seenEntry struct {
	addr         string
	addrType     uint32
	rssi         int8
	lastHeard    time.Time
	connectable  bool
	name         string
	manufacturer *uint16
	serviceUUIDs []string
}

type seenDevice struct {
	Address      string   `json:"address"`
	AddressType  uint32   `json:"address_type"`
	Name         string   `json:"name,omitempty"`
	RSSI         int8     `json:"rssi"`
	AgeMS        int64    `json:"age_ms"`
	Connectable  bool     `json:"connectable"`
	Manufacturer int32    `json:"manufacturer"`
	ServiceUUIDs []string `json:"service_uuids,omitempty"`
}

type controlReq struct {
	Cmd           string  `json:"cmd"`
	IntervalMS    int     `json:"interval_ms,omitempty"`
	WindowMS      int     `json:"window_ms,omitempty"`
	ConnWindowMS  *int    `json:"conn_window_ms,omitempty"`
	Paused        bool    `json:"paused,omitempty"`
	AdvDeny       *string `json:"adv_deny,omitempty"`
	AdvDenyRandom *bool   `json:"adv_deny_random,omitempty"`
}

type controlResp struct {
	OK           bool         `json:"ok"`
	Error        string       `json:"error,omitempty"`
	Version      string       `json:"version,omitempty"`
	IntervalMS   int          `json:"interval_ms,omitempty"`
	WindowMS     int          `json:"window_ms,omitempty"`
	ConnWindowMS int          `json:"conn_window_ms,omitempty"`
	Paused       bool         `json:"paused,omitempty"`
	Seen         []seenDevice `json:"seen,omitempty"`
}

func (a *app) startControl(path string) error {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		_ = os.Remove(path)
		return err
	}
	var seenStop func()
	if adp := a.firstAdapter(); adp != nil {
		if stop, err := adp.Scan(a.recordSeen); err == nil {
			seenStop = stop
		}
	}
	a.controlMu.Lock()
	a.controlPath = path
	a.controlLn = ln
	a.seenStop = seenStop
	a.controlMu.Unlock()
	go a.serveControl(ln)
	return nil
}

func (a *app) closeControl() {
	a.controlMu.Lock()
	ln, path, stop := a.controlLn, a.controlPath, a.seenStop
	a.controlLn, a.controlPath, a.seenStop = nil, "", nil
	a.controlMu.Unlock()
	if stop != nil {
		stop()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if path != "" {
		_ = os.Remove(path)
	}
}

func (a *app) serveControl(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				a.log.Warn("control socket accept", "err", err)
			}
			return
		}
		go a.handleControlConn(c)
	}
}

func (a *app) handleControlConn(c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 4096), 64*1024)
	for sc.Scan() {
		var req controlReq
		var resp controlResp
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			resp = controlResp{OK: false, Error: "invalid json"}
		} else {
			resp = a.dispatchControl(req)
		}
		b, _ := json.Marshal(resp)
		_, _ = c.Write(append(b, '\n'))
	}
}

func (a *app) recordSeen(ad ble.Advert) {
	name, mfg, uuids := parseControlAdvertAD(ad.Data)
	now := time.Now()
	a.seenMu.Lock()
	defer a.seenMu.Unlock()
	if a.seen == nil {
		a.seen = make(map[uint64]*seenEntry, maxSeenDevices)
	}
	e, exists := a.seen[ad.Addr]
	if !exists {
		if len(a.seen) >= maxSeenDevices {
			var oldestKey uint64
			var oldestAt time.Time
			first := true
			for k, v := range a.seen {
				if first || v.lastHeard.Before(oldestAt) {
					oldestKey, oldestAt, first = k, v.lastHeard, false
				}
			}
			if !first {
				delete(a.seen, oldestKey)
			}
		}
		e = &seenEntry{addr: ble.FormatMAC(ad.Addr)}
		a.seen[ad.Addr] = e
	}
	e.addrType = ad.AddrType
	e.rssi = ad.RSSI
	e.lastHeard = now
	if ad.Connectable {
		e.connectable = true
	}
	if name != "" {
		e.name = name
	}
	if mfg != nil {
		v := *mfg
		e.manufacturer = &v
	}
	for _, u := range uuids {
		if !slices.Contains(e.serviceUUIDs, u) {
			e.serviceUUIDs = append(e.serviceUUIDs, u)
		}
	}
}

func (a *app) listSeen(now time.Time) []seenDevice {
	a.seenMu.Lock()
	out := make([]seenDevice, 0, len(a.seen))
	for _, e := range a.seen {
		age := now.Sub(e.lastHeard).Milliseconds()
		if age < 0 {
			age = 0
		}
		mfg := int32(-1)
		if e.manufacturer != nil {
			mfg = int32(*e.manufacturer)
		}
		out = append(out, seenDevice{
			Address:      e.addr,
			AddressType:  e.addrType,
			Name:         e.name,
			RSSI:         e.rssi,
			AgeMS:        age,
			Connectable:  e.connectable,
			Manufacturer: mfg,
			ServiceUUIDs: slices.Clone(e.serviceUUIDs),
		})
	}
	a.seenMu.Unlock()
	slices.SortFunc(out, func(x, y seenDevice) int {
		if c := cmp.Compare(y.RSSI, x.RSSI); c != 0 {
			return c
		}
		return cmp.Compare(x.Address, y.Address)
	})
	return out
}

func parseControlAdvertAD(data []byte) (name string, mfg *uint16, uuids []string) {
	var shortName string
	for typ, val := range ble.ADs(data) {
		switch typ {
		case 0x09:
			name = strings.TrimRight(string(val), "\x00")
		case 0x08:
			shortName = strings.TrimRight(string(val), "\x00")
		case 0xFF:
			if len(val) >= 2 && mfg == nil {
				v := uint16(val[0]) | uint16(val[1])<<8
				mfg = &v
			}
		case 0x02, 0x03:
			appendUUIDs(&uuids, val, 2)
		case 0x04, 0x05:
			appendUUIDs(&uuids, val, 4)
		case 0x06, 0x07:
			appendUUIDs(&uuids, val, 16)
		}
	}
	if name == "" {
		name = shortName
	}
	return name, mfg, uuids
}

func appendUUIDs(dst *[]string, val []byte, step int) {
	for i := 0; i+step <= len(val); i += step {
		s := ble.UUIDFromLE(val[i : i+step]).String()
		if !slices.Contains(*dst, s) {
			*dst = append(*dst, s)
		}
	}
}

func (a *app) dispatchControl(req controlReq) controlResp {
	switch req.Cmd {
	case "ping":
		return controlResp{OK: true, Version: version}
	case "status":
		resp := controlResp{OK: true, Version: version}
		for _, ctrl := range a.scanControllers() {
			iv, win, connWin, paused := ctrl.HCIScanProfile()
			resp.IntervalMS = int(iv / time.Millisecond)
			resp.WindowMS = int(win / time.Millisecond)
			resp.ConnWindowMS = int(connWin / time.Millisecond)
			resp.Paused = paused
			break
		}
		return resp
	case "set_scan":
		ctrls := a.scanControllers()
		if len(ctrls) == 0 {
			return controlResp{OK: false, Error: "hci scan not active"}
		}
		connWin := -1 * time.Millisecond
		if req.ConnWindowMS != nil {
			connWin = time.Duration(*req.ConnWindowMS) * time.Millisecond
		}
		for _, ctrl := range ctrls {
			ctrl.SetHCIScan(
				time.Duration(req.IntervalMS)*time.Millisecond,
				time.Duration(req.WindowMS)*time.Millisecond,
				connWin,
				req.Paused,
			)
		}
		return controlResp{OK: true}
	case "seen":
		return controlResp{OK: true, Seen: a.listSeen(time.Now())}
	case "set_adv_deny":
		deny := a.str("adv-deny")
		if req.AdvDeny != nil {
			deny = *req.AdvDeny
		}
		denyRandom := a.boolean("adv-deny-random")
		if req.AdvDenyRandom != nil {
			denyRandom = *req.AdvDenyRandom
		}
		f, err := ble.ParseAdvFilter(a.str("adv-allow"), deny, denyRandom)
		if err != nil {
			return controlResp{OK: false, Error: err.Error()}
		}
		a.mu.Lock()
		for _, n := range a.nodes {
			if n.srv != nil {
				n.srv.SetAdvFilter(f)
			}
		}
		a.mu.Unlock()
		return controlResp{OK: true}
	default:
		return controlResp{OK: false, Error: "unknown command"}
	}
}

func (a *app) firstAdapter() ble.Adapter {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, n := range a.nodes {
		if n.adapter != nil {
			return n.adapter
		}
	}
	return nil
}

func (a *app) scanControllers() []hciScanController {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []hciScanController
	for _, n := range a.nodes {
		if ctrl, ok := n.adapter.(hciScanController); ok {
			out = append(out, ctrl)
		}
	}
	return out
}
