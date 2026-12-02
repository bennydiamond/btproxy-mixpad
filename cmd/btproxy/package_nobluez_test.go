//go:build linux && nobluez

package main

// A build without BlueZ ships in its own OpenWrt package.
const wantOpkgPackage = "btproxy-nobluez"
