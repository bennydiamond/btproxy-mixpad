package pool

import (
	"cmp"
	"slices"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
)

const (
	// switchMargin is how much louder another member must hear a device to take its advertisements over.
	switchMargin = 5
	// ownerSilent is how long the member that owns a device's advertisements may go without hearing it before
	// any other member takes over.
	ownerSilent = 10 * time.Second
	// heardWithin is how recent an RSSI must be to rank a member for a connect.
	heardWithin = 30 * time.Second
	// forgetAfter is how long a device stays in the table after the last advertisement any member heard.
	forgetAfter = 60 * time.Second
	// failedFor is how long a member whose connect failed goes last for every connect: a hung controller
	// often still scans, and its connects time out after the client gave up, before any failover.
	failedFor = time.Minute
)

// sighting is what the members last heard of one device.
type sighting struct {
	owner int // the member whose advertisements are passed on
	rssi  []int8
	at    []time.Time // zero for a member that has not heard it
	last  time.Time   // the latest of at
}

// route records an advertisement member i heard and tells whether to pass it on: it comes from the device's
// owner, or from a member that hears it louder by switchMargin, or the owner has been silent for ownerSilent.
// The last two make member i the owner. Called with p.mu held.
func (p *Adapter) route(i int, a ble.Advert, now time.Time) bool {
	if now.Sub(p.swept) >= forgetAfter {
		p.sweep(now)
	}
	s := p.seen[a.Addr]
	if s == nil {
		s = &sighting{owner: i, rssi: make([]int8, len(p.members)), at: make([]time.Time, len(p.members))}
		p.seen[a.Addr] = s
	}
	pass := i == s.owner || int(a.RSSI) >= int(s.rssi[s.owner])+switchMargin || now.Sub(s.at[s.owner]) > ownerSilent
	if pass {
		s.owner = i
	}
	s.rssi[i], s.at[i], s.last = a.RSSI, now, now
	return pass
}

// sweep forgets the devices no member has heard for forgetAfter, so random addresses do not pile up.
func (p *Adapter) sweep(now time.Time) {
	for addr, s := range p.seen {
		if now.Sub(s.last) >= forgetAfter {
			delete(p.seen, addr)
		}
	}
	p.swept = now
}

// candidates are the members to connect to addr through, in the order to try them, and whether the device is
// bonded, which pins it to the one member holding its keys. Otherwise they are the members with a free slot:
// those that heard the device within heardWithin first, loudest first, then the rest in member order, and the
// members whose connect failed in the last failedFor after all of those. bondedTo is the member that holds the
// bond, or -1. Called with p.mu held.
func (p *Adapter) candidates(addr uint64, bondedTo int, now time.Time) (order []int, bonded bool) {
	if bondedTo >= 0 {
		if p.active[bondedTo] >= p.slots {
			return nil, true
		}
		return []int{bondedTo}, true
	}
	s := p.seen[addr]
	heard := func(i int) (int8, bool) {
		if s == nil || s.at[i].IsZero() || now.Sub(s.at[i]) > heardWithin {
			return 0, false
		}
		return s.rssi[i], true
	}
	for i := range p.members {
		if p.active[i] < p.slots {
			order = append(order, i)
		}
	}
	failed := func(i int) bool { return !p.failed[i].IsZero() && now.Sub(p.failed[i]) < failedFor }
	slices.SortStableFunc(order, func(x, y int) int {
		if fx, fy := failed(x), failed(y); fx != fy {
			if fx {
				return 1
			}
			return -1
		}
		rx, hx := heard(x)
		ry, hy := heard(y)
		switch {
		case hx && hy:
			return cmp.Compare(ry, rx)
		case hx:
			return -1
		case hy:
			return 1
		}
		return 0
	})
	return order, false
}

// bondedTo is the member that holds a bond with the device, or -1. It asks the members outside p.mu: BlueZ
// answers over D-Bus.
func (p *Adapter) bondedTo(addr uint64) int {
	for i, m := range p.members {
		if b, ok := m.Adapter.(ble.Bonder); ok && b.Bonded(addr) {
			return i
		}
	}
	return -1
}
