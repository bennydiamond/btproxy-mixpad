package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
)

const maxSubscribeDuration = 60 * time.Second

// hciScanController is implemented by adapters that support runtime raw HCI scan profile changes.
type hciScanController interface {
	SetHCIScan(interval, window, connWindow time.Duration, paused bool)
	HCIScanProfile() (interval, window, connWindow time.Duration, paused bool)
}

// bondLister is implemented by adapters that persist paired device bonds.
type bondLister interface {
	Bonds() []uint64
}

type controlReq struct {
	Cmd          string  `json:"cmd"`
	IntervalMS   int     `json:"interval_ms,omitempty"`
	WindowMS     int     `json:"window_ms,omitempty"`
	ConnWindowMS *int    `json:"conn_window_ms,omitempty"`
	Paused       bool    `json:"paused,omitempty"`
	Address      string  `json:"address,omitempty"`
	AddressType  *uint32 `json:"address_type,omitempty"`
}

type controlResp struct {
	OK           bool     `json:"ok"`
	Error        string   `json:"error,omitempty"`
	Version      string   `json:"version,omitempty"`
	IntervalMS   int      `json:"interval_ms,omitempty"`
	WindowMS     int      `json:"window_ms,omitempty"`
	ConnWindowMS int      `json:"conn_window_ms,omitempty"`
	Paused       bool     `json:"paused,omitempty"`
	Bonds        []string `json:"bonds,omitempty"`
}

type controlEvent struct {
	Event        string   `json:"event"`
	Address      string   `json:"address"`
	AddressType  uint32   `json:"address_type"`
	RSSI         int8     `json:"rssi"`
	Connectable  bool     `json:"connectable"`
	Name         string   `json:"name,omitempty"`
	Manufacturer *uint16  `json:"manufacturer,omitempty"`
	ServiceUUIDs []string `json:"service_uuids,omitempty"`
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
	a.controlMu.Lock()
	a.controlPath = path
	a.controlLn = ln
	a.controlMu.Unlock()
	go a.serveControl(ln)
	return nil
}

func (a *app) closeControl() {
	a.controlMu.Lock()
	ln, path := a.controlLn, a.controlPath
	a.controlLn, a.controlPath = nil, ""
	a.controlMu.Unlock()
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
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			b, _ := json.Marshal(controlResp{OK: false, Error: "invalid json"})
			_, _ = c.Write(append(b, '\n'))
			continue
		}
		if req.Cmd == "subscribe" {
			a.handleSubscribe(c, sc)
			return
		}
		resp := a.dispatchControl(req)
		b, _ := json.Marshal(resp)
		_, _ = c.Write(append(b, '\n'))
	}
}

func (a *app) handleSubscribe(c net.Conn, sc *bufio.Scanner) {
	adp := a.firstAdapter()
	if adp == nil {
		b, _ := json.Marshal(controlResp{OK: false, Error: "no adapter"})
		_, _ = c.Write(append(b, '\n'))
		return
	}
	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = c.Write(append(b, '\n'))
		return err
	}

	done := make(chan struct{})
	var closeOnce sync.Once
	finish := func() {
		closeOnce.Do(func() {
			close(done)
			_ = c.Close()
		})
	}

	if err := writeJSON(controlResp{OK: true}); err != nil {
		return
	}

	stop, err := adp.Scan(func(ad ble.Advert) {
		ev := parseControlAdvert(ad)
		if err := writeJSON(ev); err != nil {
			finish()
		}
	})
	if err != nil {
		_ = writeJSON(controlResp{OK: false, Error: err.Error()})
		return
	}
	defer stop()

	go func() {
		for sc.Scan() {
		}
		finish()
	}()

	t := time.NewTimer(maxSubscribeDuration)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		finish()
	}
}

func parseControlAdvert(ad ble.Advert) controlEvent {
	ev := controlEvent{
		Event:       "adv",
		Address:     ble.FormatMAC(ad.Addr),
		AddressType: ad.AddrType,
		RSSI:        ad.RSSI,
		Connectable: ad.Connectable,
	}
	var shortName string
	for typ, val := range ble.ADs(ad.Data) {
		switch typ {
		case 0x09: // Complete Local Name
			ev.Name = string(val)
		case 0x08: // Shortened Local Name
			shortName = string(val)
		case 0xFF: // Manufacturer Specific Data
			if len(val) >= 2 && ev.Manufacturer == nil {
				mfg := uint16(val[0]) | uint16(val[1])<<8
				ev.Manufacturer = &mfg
			}
		case 0x02, 0x03: // 16-bit Service UUIDs
			appendUUIDs(&ev.ServiceUUIDs, val, 2)
		case 0x04, 0x05: // 32-bit Service UUIDs
			appendUUIDs(&ev.ServiceUUIDs, val, 4)
		case 0x06, 0x07: // 128-bit Service UUIDs
			appendUUIDs(&ev.ServiceUUIDs, val, 16)
		}
	}
	if ev.Name == "" {
		ev.Name = shortName
	}
	return ev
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
	case "bonds":
		adp := a.firstAdapter()
		if adp == nil {
			return controlResp{OK: false, Error: "no adapter"}
		}
		var bonds []string
		if bl, ok := adp.(bondLister); ok {
			for _, addr := range bl.Bonds() {
				bonds = append(bonds, ble.FormatMAC(addr))
			}
		}
		return controlResp{OK: true, Bonds: bonds}
	case "pair":
		adp := a.firstAdapter()
		if adp == nil {
			return controlResp{OK: false, Error: "no adapter"}
		}
		addr, err := ble.ParseMAC(req.Address)
		if err != nil {
			return controlResp{OK: false, Error: err.Error()}
		}
		addrType := uint32(ble.AddrPublic)
		if req.AddressType != nil {
			addrType = *req.AddressType
		}
		conn, err := adp.Connect(addr, addrType, ble.Events{})
		if err != nil {
			return controlResp{OK: false, Error: err.Error()}
		}
		err = conn.Pair()
		_ = conn.Disconnect()
		if err != nil {
			return controlResp{OK: false, Error: err.Error()}
		}
		return controlResp{OK: true}
	case "unpair":
		adp := a.firstAdapter()
		if adp == nil {
			return controlResp{OK: false, Error: "no adapter"}
		}
		addr, err := ble.ParseMAC(req.Address)
		if err != nil {
			return controlResp{OK: false, Error: err.Error()}
		}
		if err := adp.Unpair(addr); err != nil {
			return controlResp{OK: false, Error: err.Error()}
		}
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
