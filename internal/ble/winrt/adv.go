package winrt

// noRSSI is what Windows reports when it has no signal strength for an advertisement, the HCI "not available"
// value (127) as Windows passes it on. It is below any real reading: a radio hears nothing that quiet.
const noRSSI = -127

// advertRSSI turns the signal strength WinRT reports into an advertisement's RSSI, with 0 for no usable
// reading. Home Assistant (habluetooth) takes 0 as "no RSSI": it still uses the advertisement's data but keeps
// the source's last smoothed RSSI. Any other value is a measurement, and -127 drags that average down for
// several advertisements, so the source choice for the device flaps.
func advertRSSI(rssi int16, err error) int8 {
	if err != nil || rssi <= noRSSI || rssi > 20 {
		return 0
	}
	return int8(rssi)
}
