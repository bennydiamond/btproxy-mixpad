//go:build !windows && !(linux && nobluez)

package main

// The OpenWrt package this build ships in.
const wantOpkgPackage = "btproxy"
