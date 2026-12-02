//go:build !windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The source follows from how btproxy was installed, not from whether a list is there: OpenWrt keeps opkg's
// lists in RAM, so after a reboot there is none until opkg update.
func TestLinuxUpdateSource(t *testing.T) {
	dir := t.TempDir()
	p := func(name string) string { return filepath.Join(dir, name) }
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(p(name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	aptDir := p("lists")
	os.Mkdir(aptDir, 0o755)

	if _, ok := linuxUpdateSource(aptDir, p("btproxy.sources"), p("opkg-btproxy"), p("customfeeds.conf")); ok {
		t.Fatal("a source without apt or opkg set up for btproxy")
	}

	write("customfeeds.conf", "src/gz btproxy https://yuzi-co.github.io/btproxy/opkg/mipsle\n")
	src, ok := linuxUpdateSource(aptDir, p("btproxy.sources"), p("opkg-btproxy"), p("customfeeds.conf"))
	if !ok || src.name != "opkg lists" {
		t.Fatalf("opkg feed without a list yet: %+v, %v", src, ok)
	}
	if _, err := src.fetch(context.Background()); err == nil {
		t.Error("no error while the list is missing")
	}
	if !strings.HasSuffix(src.howto, "opkg upgrade "+wantOpkgPackage) {
		t.Errorf("upgrade command %q, want one for %s", src.howto, wantOpkgPackage)
	}
	write("opkg-btproxy", "Package: btproxy\nVersion: 0.8.0-1\n")
	if r, err := src.fetch(context.Background()); err != nil || r.Version != "0.8.0" {
		t.Errorf("after opkg update: %+v, %v", r, err)
	}

	write("btproxy.sources", "URIs: https://yuzi-co.github.io/btproxy/deb\n")
	src, ok = linuxUpdateSource(aptDir, p("btproxy.sources"), p("opkg-btproxy"), p("customfeeds.conf"))
	if !ok || src.name != "apt lists" {
		t.Fatalf("apt repository set up: %+v, %v", src, ok)
	}
	// apt upgrade with a package name still upgrades everything.
	if !strings.Contains(src.howto, "apt install --only-upgrade btproxy") {
		t.Errorf("upgrade command %q", src.howto)
	}
}
