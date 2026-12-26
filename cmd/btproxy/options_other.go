//go:build !linux

package main

import "github.com/yuzi-co/btproxy/internal/ble"

// Only the Linux backends read these flags: elsewhere -avoid-wifi is still checked.

func setLinuxOptions(*app) {}

func setAvoidChannels(s string) error {
	_, err := ble.ParseAvoidWiFi(s)
	return err
}
