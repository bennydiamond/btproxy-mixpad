//go:build linux

package bluez

import (
	"testing"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

func TestSetConnParamsNoHCINumber(t *testing.T) {
	a := &Adapter{path: "/org/bluez/usb0", log: logx.Discard()}
	if err := a.SetConnParams(1, ble.ConnParams{}); err == nil {
		t.Error("no error for an adapter without an HCI number")
	}
}

func TestSetChannelsHCIIndex(t *testing.T) {
	var got []uint16
	old := sendChannels
	sendChannels = func(dev uint16, _ ble.ChannelMap) error { got = append(got, dev); return nil }
	t.Cleanup(func() { sendChannels = old })
	a := &Adapter{path: "/org/bluez/hci2", log: logx.Discard()}
	if err := a.setChannels(ble.AllChannels()); err != nil || len(got) != 1 || got[0] != 2 {
		t.Errorf("err %v, devices %v", err, got)
	}
	a.path = "/org/bluez/usb0"
	if err := a.setChannels(ble.AllChannels()); err == nil {
		t.Error("no error for an adapter without an HCI number")
	}
}
