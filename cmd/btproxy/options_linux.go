package main

import (
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// Flag values only the Linux backends read (bluez_linux.go, kernel_linux.go).
var (
	bondDir           string
	useAgent          bool
	stallTimeout      time.Duration
	bluetoothdRestart string
	rawAdverts        string
	avoidChannels     *ble.ChannelMap // from -avoid-wifi, parsed in main
	scanInterval      time.Duration
	scanWindow        time.Duration
	connScanWindow    time.Duration
	pinScanMode       bool
)

// setLinuxOptions copies the flags only the Linux backends read into the variables above.
func setLinuxOptions(a *app) {
	bondDir = a.str("bond-dir")
	useAgent = a.boolean("agent")
	stallTimeout = a.duration("stall-timeout")
	bluetoothdRestart = a.str("bluetoothd-restart")
	rawAdverts = a.str("raw-adverts")
	scanInterval = a.duration("scan-interval")
	scanWindow = a.duration("scan-window")
	connScanWindow = a.duration("connection-scan-window")
	pinScanMode = a.boolean("pin-scan-mode")
}

// setAvoidChannels parses -avoid-wifi into avoidChannels.
func setAvoidChannels(s string) (err error) {
	avoidChannels, err = ble.ParseAvoidWiFi(s)
	return err
}
