package main

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

type serviceDataEntry struct {
	UUID string `json:"uuid"`
	Data string `json:"data,omitempty"`
}

type iBeaconInfo struct {
	UUID    string `json:"uuid"`
	Major   uint16 `json:"major"`
	Minor   uint16 `json:"minor"`
	TxPower int8   `json:"tx_power"`
}

type seenEntry struct {
	addr         string
	addrType     uint32
	rssi         int8
	lastHeard    time.Time
	connectable  bool
	name         string
	manufacturer *uint16
	mfgData      string
	flags        *uint8
	txPower      *int8
	appearance   *uint16
	ibeacon      *iBeaconInfo
	eddystoneUID string
	altbeacon    string
	serviceUUIDs []string
	serviceData  []serviceDataEntry
}

type seenDevice struct {
	Address      string             `json:"address"`
	AddressType  uint32             `json:"address_type"`
	Name         string             `json:"name,omitempty"`
	RSSI         int8               `json:"rssi"`
	AgeMS        int64              `json:"age_ms"`
	Connectable  bool               `json:"connectable"`
	Manufacturer int32              `json:"manufacturer"`
	MfgData      string             `json:"manufacturer_data,omitempty"`
	Flags        *uint8             `json:"flags,omitempty"`
	TxPower      *int8              `json:"tx_power,omitempty"`
	Appearance   *uint16            `json:"appearance,omitempty"`
	IBeacon      *iBeaconInfo       `json:"ibeacon,omitempty"`
	EddystoneUID string             `json:"eddystone_uid,omitempty"`
	AltBeacon    string             `json:"altbeacon,omitempty"`
	ServiceUUIDs []string           `json:"service_uuids,omitempty"`
	ServiceData  []serviceDataEntry `json:"service_data,omitempty"`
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
	parsed := parseControlAdvertAD(ad.Data)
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
	if parsed.name != "" {
		e.name = parsed.name
	}
	if parsed.mfg != nil {
		v := *parsed.mfg
		e.manufacturer = &v
		if parsed.mfgData != "" {
			e.mfgData = parsed.mfgData
		}
	}
	if parsed.flags != nil {
		v := *parsed.flags
		e.flags = &v
	}
	if parsed.txPower != nil {
		v := *parsed.txPower
		e.txPower = &v
	}
	if parsed.appearance != nil {
		v := *parsed.appearance
		e.appearance = &v
	}
	if parsed.ibeacon != nil {
		ib := *parsed.ibeacon
		e.ibeacon = &ib
	}
	if parsed.eddystoneUID != "" {
		e.eddystoneUID = parsed.eddystoneUID
	}
	if parsed.altbeacon != "" {
		e.altbeacon = parsed.altbeacon
	}
	for _, u := range parsed.uuids {
		if !slices.Contains(e.serviceUUIDs, u) {
			e.serviceUUIDs = append(e.serviceUUIDs, u)
		}
	}
	for _, sd := range parsed.serviceData {
		replaced := false
		for i := range e.serviceData {
			if e.serviceData[i].UUID == sd.UUID {
				e.serviceData[i].Data = sd.Data
				replaced = true
				break
			}
		}
		if !replaced {
			e.serviceData = append(e.serviceData, sd)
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
		var flags *uint8
		if e.flags != nil {
			v := *e.flags
			flags = &v
		}
		var txPower *int8
		if e.txPower != nil {
			v := *e.txPower
			txPower = &v
		}
		var appearance *uint16
		if e.appearance != nil {
			v := *e.appearance
			appearance = &v
		}
		var ibeacon *iBeaconInfo
		if e.ibeacon != nil {
			ib := *e.ibeacon
			ibeacon = &ib
		}
		out = append(out, seenDevice{
			Address:      e.addr,
			AddressType:  e.addrType,
			Name:         e.name,
			RSSI:         e.rssi,
			AgeMS:        age,
			Connectable:  e.connectable,
			Manufacturer: mfg,
			MfgData:      e.mfgData,
			Flags:        flags,
			TxPower:      txPower,
			Appearance:   appearance,
			IBeacon:      ibeacon,
			EddystoneUID: e.eddystoneUID,
			AltBeacon:    e.altbeacon,
			ServiceUUIDs: slices.Clone(e.serviceUUIDs),
			ServiceData:  slices.Clone(e.serviceData),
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

type parsedAD struct {
	name         string
	mfg          *uint16
	mfgData      string
	flags        *uint8
	txPower      *int8
	appearance   *uint16
	ibeacon      *iBeaconInfo
	eddystoneUID string
	altbeacon    string
	uuids        []string
	serviceData  []serviceDataEntry
}

func parseControlAdvertAD(data []byte) parsedAD {
	var p parsedAD
	var shortName string
	for typ, val := range ble.ADs(data) {
		switch typ {
		case 0x01: // Flags
			if len(val) >= 1 {
				v := val[0]
				p.flags = &v
			}
		case 0x09:
			p.name = strings.TrimRight(string(val), "\x00")
		case 0x08:
			shortName = strings.TrimRight(string(val), "\x00")
		case 0x0A: // TX Power Level
			if len(val) >= 1 {
				v := int8(val[0])
				p.txPower = &v
			}
		case 0x19: // Appearance
			if len(val) >= 2 {
				v := uint16(val[0]) | uint16(val[1])<<8
				p.appearance = &v
			}
		case 0xFF:
			if len(val) >= 2 && p.mfg == nil {
				v := uint16(val[0]) | uint16(val[1])<<8
				p.mfg = &v
				p.mfgData = hex.EncodeToString(val[2:])
				if v == 0x004c && len(val) >= 25 && val[2] == 0x02 && val[3] == 0x15 {
					b := val[4:20]
					p.ibeacon = &iBeaconInfo{
						UUID:    fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]),
						Major:   binary.BigEndian.Uint16(val[20:22]),
						Minor:   binary.BigEndian.Uint16(val[22:24]),
						TxPower: int8(val[24]),
					}
				} else if len(val) >= 26 && val[2] == 0xbe && val[3] == 0xac {
					p.altbeacon = hex.EncodeToString(val[4:24])
				}
			}
		case 0x02, 0x03:
			appendUUIDs(&p.uuids, val, 2)
		case 0x04, 0x05:
			appendUUIDs(&p.uuids, val, 4)
		case 0x06, 0x07:
			appendUUIDs(&p.uuids, val, 16)
		case 0x16:
			if len(val) >= 2 {
				p.serviceData = append(p.serviceData, serviceDataEntry{
					UUID: ble.UUIDFromLE(val[:2]).String(),
					Data: hex.EncodeToString(val[2:]),
				})
				if binary.LittleEndian.Uint16(val[:2]) == 0xfeaa && len(val) >= 20 && val[2] == 0x00 {
					p.eddystoneUID = hex.EncodeToString(val[4:20])
				}
			}
		case 0x20:
			if len(val) >= 4 {
				p.serviceData = append(p.serviceData, serviceDataEntry{
					UUID: ble.UUIDFromLE(val[:4]).String(),
					Data: hex.EncodeToString(val[4:]),
				})
			}
		case 0x21:
			if len(val) >= 16 {
				p.serviceData = append(p.serviceData, serviceDataEntry{
					UUID: ble.UUIDFromLE(val[:16]).String(),
					Data: hex.EncodeToString(val[16:]),
				})
			}
		}
	}
	if p.name == "" {
		p.name = shortName
	}
	return p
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
