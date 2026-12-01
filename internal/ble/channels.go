package ble

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/yuzi-co/btproxy/internal/logx"
)

// DataChannels is the number of BLE data channels, 0 to 36. Advertising channels 37 to 39 are not in a channel map.
const DataChannels = 37

// ChannelMap is the parameter of the HCI LE Set Host Channel Classification command: bit n of the 37 says whether
// data channel n may be used (1, "unknown") or is bad (0). The controller leaves bad channels out of the channel
// map of the connections it makes.
type ChannelMap [5]byte

// AllChannels marks every data channel usable, the controller's state after a reset.
func AllChannels() ChannelMap {
	var m ChannelMap
	for n := range DataChannels {
		m[n/8] |= 1 << (n % 8)
	}
	return m
}

// Good tells whether data channel n may be used.
func (m ChannelMap) Good(n int) bool { return m[n/8]&(1<<(n%8)) != 0 }

// Avoided lists the bad data channels.
func (m ChannelMap) Avoided() []int {
	var out []int
	for n := range DataChannels {
		if !m.Good(n) {
			out = append(out, n)
		}
	}
	return out
}

// String lists the bad channels as ranges, such as "11-20,25".
func (m ChannelMap) String() string {
	var parts []string
	av := m.Avoided()
	for i := 0; i < len(av); {
		j := i
		for j+1 < len(av) && av[j+1] == av[j]+1 {
			j++
		}
		if i == j {
			parts = append(parts, strconv.Itoa(av[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", av[i], av[j]))
		}
		i = j + 1
	}
	return strings.Join(parts, ",")
}

// dataChannelMHz is the centre frequency of data channel n (Core Vol 6, Part B, 1.4.1).
func dataChannelMHz(n int) int {
	if n <= 10 {
		return 2404 + 2*n
	}
	return 2406 + 2*n
}

// wifiChannelMHz is the centre frequency of 2.4 GHz Wi-Fi channel ch.
func wifiChannelMHz(ch int) (int, bool) {
	switch {
	case ch >= 1 && ch <= 13:
		return 2407 + 5*ch, true
	case ch == 14:
		return 2484, true
	}
	return 0, false
}

// minGoodChannels is the fewest channels the Host may leave usable (Core Vol 4, Part E, 7.8.19).
const minGoodChannels = 2

// ParseAvoidWiFi reads the -avoid-wifi value: comma-separated 2.4 GHz Wi-Fi channels to keep BLE connections off.
// Each is a channel number (1 to 14, taken as 20 MHz wide) or a centre frequency and width in MHz, such as
// 2447/40, as `iw dev` prints them (center1, width). It returns nil for an empty value. The data channels that
// overlap any of them are marked bad, where a BLE channel's 2 MHz overlaps the Wi-Fi channel's width.
func ParseAvoidWiFi(s string) (*ChannelMap, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	m := AllChannels()
	for _, e := range strings.Split(s, ",") {
		e = strings.TrimSpace(e)
		center, width, err := parseWiFi(e)
		if err != nil {
			return nil, err
		}
		for n := range DataChannels {
			d := dataChannelMHz(n) - center
			if d < 0 {
				d = -d
			}
			if d < width/2+1 {
				m[n/8] &^= 1 << (n % 8)
			}
		}
	}
	if DataChannels-len(m.Avoided()) < minGoodChannels {
		return nil, fmt.Errorf("%q leaves fewer than %d BLE data channels", s, minGoodChannels)
	}
	return &m, nil
}

func parseWiFi(e string) (center, width int, err error) {
	c, w, hasWidth := strings.Cut(e, "/")
	if !hasWidth {
		ch, err := strconv.Atoi(c)
		if err != nil {
			return 0, 0, fmt.Errorf("%q is not a Wi-Fi channel or centre/width such as 2447/40", e)
		}
		f, ok := wifiChannelMHz(ch)
		if !ok {
			return 0, 0, fmt.Errorf("2.4 GHz Wi-Fi channel %d does not exist", ch)
		}
		return f, 20, nil
	}
	center, err1 := strconv.Atoi(c)
	width, err2 := strconv.Atoi(w)
	if err := errors.Join(err1, err2); err != nil {
		return 0, 0, fmt.Errorf("%q is not a centre/width in MHz such as 2447/40", e)
	}
	if center < 2400 || center > 2500 {
		return 0, 0, fmt.Errorf("%d MHz is not in the 2.4 GHz band", center)
	}
	if width != 20 && width != 40 {
		return 0, 0, fmt.Errorf("width %d MHz: 2.4 GHz Wi-Fi uses 20 or 40", width)
	}
	return center, width, nil
}

// ChannelClassifier sends the channel classification each time a controller powers on, which resets it.
type ChannelClassifier struct {
	// Avoid is the map to send. Nil marks every channel usable, the controller's default, quietly: a controller
	// that stayed powered may still hold an earlier run's map.
	Avoid *ChannelMap
	// Send sends LE Set Host Channel Classification.
	Send func(ChannelMap) error
	// Log receives what happened.
	Log *logx.Logger

	mu     sync.Mutex
	failed *bool // whether the last send failed; nil before the first
}

// Apply sends the map, logging at Info or Warn when the outcome differs from the last time. Without Send it does
// nothing.
func (c *ChannelClassifier) Apply() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Send == nil {
		return
	}
	m := AllChannels()
	if c.Avoid != nil {
		m = *c.Avoid
	}
	err := c.Send(m)
	failed := err != nil
	changed := c.failed == nil || *c.failed != failed
	c.failed = &failed
	switch {
	case c.Avoid == nil:
		if failed {
			c.Log.Debug("channel classification not reset", "err", err)
		}
	case failed && changed:
		c.Log.Warn("BLE data channels not avoided", "err", err)
	case changed:
		c.Log.Info("avoiding BLE data channels", "channels", m.String())
	default: // the same outcome after a power cycle
		c.Log.Debug("channel classification", "channels", m.String(), "err", err)
	}
}
