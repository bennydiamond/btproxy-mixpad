//go:build !windows

package main

import (
	"context"
	"os"
	"time"

	"github.com/yuzi-co/btproxy/internal/update"
)

// Where apt and opkg keep the package lists they downloaded.
const (
	aptLists = "/var/lib/apt/lists"
	opkgList = "/var/opkg-lists/btproxy" // the feed's name in customfeeds.conf, as the README adds it
)

// platformUpdateSource reads the latest release from the package lists apt or opkg already downloaded, which
// needs no network access of its own: "latest" is what the last apt update or opkg update saw. Other installs
// (apk on OpenWrt 25.12, dnf, Docker, an archive) have no source.
func platformUpdateSource() (updateSrc, bool) {
	if v, _ := update.FromAptLists(aptLists); v != "" {
		return updateSrc{name: "apt lists", first: 0, every: time.Hour,
			fetch: func(context.Context) (update.Release, error) {
				v, err := update.FromAptLists(aptLists)
				return update.Release{Version: v}, err
			},
			howto: "sudo apt update && sudo apt upgrade btproxy"}, true
	}
	if _, err := os.Stat(opkgList); err == nil {
		return updateSrc{name: "opkg lists", first: 0, every: time.Hour,
			fetch: func(context.Context) (update.Release, error) {
				v, err := update.FromList(opkgList)
				return update.Release{Version: v}, err
			},
			howto: "opkg update && opkg upgrade btproxy"}, true
	}
	return updateSrc{}, false
}
