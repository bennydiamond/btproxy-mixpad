//go:build linux

package bluez

import "testing"

// Bonded follows Device1's Bonded property: true for the bonded keyboard, false for a device BlueZ does not know.
func TestBondedFromProperties(t *testing.T) {
	addr := startBus(t)
	bz := startFakeBlueZ(t, addr, false)
	defer bz.bus.Close()
	bz.addHID(fakeKeyboard, false)
	a, err := Open("hci0", testOptions(Options{}))
	if err != nil {
		t.Fatal(err)
	}
	if !a.Bonded(0xF2_22_26_24_29_82) {
		t.Error("bonded keyboard not reported")
	}
	if a.Bonded(0xAA_BB_CC_DD_EE_FF) {
		t.Error("unknown device reported bonded")
	}
}
