package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"time"
)

// hciScanController is implemented by adapters that support runtime raw HCI scan profile changes.
type hciScanController interface {
	SetHCIScan(interval, window, connWindow time.Duration, paused bool)
	HCIScanProfile() (interval, window, connWindow time.Duration, paused bool)
}

type controlReq struct {
	Cmd          string `json:"cmd"`
	IntervalMS   int    `json:"interval_ms,omitempty"`
	WindowMS     int    `json:"window_ms,omitempty"`
	ConnWindowMS *int   `json:"conn_window_ms,omitempty"`
	Paused       bool   `json:"paused,omitempty"`
}

type controlResp struct {
	OK           bool   `json:"ok"`
	Error        string `json:"error,omitempty"`
	Version      string `json:"version,omitempty"`
	IntervalMS   int    `json:"interval_ms,omitempty"`
	WindowMS     int    `json:"window_ms,omitempty"`
	ConnWindowMS int    `json:"conn_window_ms,omitempty"`
	Paused       bool   `json:"paused,omitempty"`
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
	default:
		return controlResp{OK: false, Error: "unknown command"}
	}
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
