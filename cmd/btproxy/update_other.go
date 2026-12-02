//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/yuzi-co/btproxy/internal/update"
)

// Where apt and opkg keep the package lists they downloaded, and where btproxy's repository and feed are set up,
// as the README adds them.
const (
	aptLists   = "/var/lib/apt/lists"
	aptSources = "/etc/apt/sources.list.d/btproxy.sources"
	opkgList   = "/var/opkg-lists/btproxy"
	opkgFeeds  = "/etc/opkg/customfeeds.conf"
)

// opkgPackage is the OpenWrt package this build ships in.
var opkgPackage = "btproxy"

// platformUpdateSource reads the latest release from the package lists apt or opkg downloaded, which needs no
// network access of its own: "latest" is what the last apt update or opkg update saw. Other installs (apk on
// OpenWrt 25.12, dnf, Docker, an archive) have no source.
func platformUpdateSource() (updateSrc, bool) {
	return linuxUpdateSource(aptLists, aptSources, opkgList, opkgFeeds)
}

// linuxUpdateSource picks the source by how btproxy's packages are set up, not by whether a list is there yet:
// OpenWrt keeps opkg's lists in RAM, so after a reboot there is none until opkg update. A missing list is then a
// failed check, and the entity's state stays unknown until the list comes.
func linuxUpdateSource(aptDir, aptSources, opkgList, opkgFeeds string) (updateSrc, bool) {
	if v, _ := update.FromAptLists(aptDir); v != "" || exists(aptSources) {
		return updateSrc{name: "apt lists", first: 0, every: time.Hour,
			fetch: func(context.Context) (update.Release, error) {
				v, err := update.FromAptLists(aptDir)
				if err == nil && v == "" {
					err = errors.New("no btproxy in the apt lists; run apt update")
				}
				return update.Release{Version: v}, err
			},
			// apt upgrade with a package name still upgrades every package.
			howto: "sudo apt update && sudo apt install --only-upgrade btproxy"}, true
	}
	if exists(opkgList) || feedSetUp(opkgFeeds) {
		return updateSrc{name: "opkg lists", first: 0, every: time.Hour,
			fetch: func(context.Context) (update.Release, error) {
				v, err := update.FromList(opkgList)
				return update.Release{Version: v}, err
			},
			howto: "opkg update && opkg upgrade " + opkgPackage}, true
	}
	return updateSrc{}, false
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// feedSetUp tells whether opkg's feed list has btproxy's feed, a line such as src/gz btproxy <url>.
func feedSetUp(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && strings.HasPrefix(f[0], "src") && f[1] == "btproxy" {
			return true
		}
	}
	return false
}
