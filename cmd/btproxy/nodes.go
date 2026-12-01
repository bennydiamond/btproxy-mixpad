package main

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/ble/fake"
	"github.com/yuzi-co/btproxy/internal/ble/pool"
	"github.com/yuzi-co/btproxy/internal/logx"
)

// node is one API endpoint. Home Assistant treats each ESPHome device as one Bluetooth scanner, so every
// adapter is served as a device of its own: its own listener, name, unique id and mDNS record. Adapters joined
// with "+" are pooled into one device (see internal/ble/pool).
type node struct {
	adapter, name, friendly, listen string // adapter: one name, or pooled ones joined with "+"
}

// members are the adapters the node serves, more than one for a pool.
func (n node) members() []string { return strings.Split(n.adapter, "+") }

// poolAllowed refuses pools on winrt, which uses Windows' one default adapter.
func poolAllowed(backend string, nodes []node) error {
	for _, n := range nodes {
		if len(n.members()) > 1 && backend == "winrt" {
			return fmt.Errorf("adapter %s: pooling adapters needs Linux", n.adapter)
		}
	}
	return nil
}

// planNodes splits -adapter (a comma-separated list, each entry an adapter or adapters joined with "+") into
// nodes. The first entry keeps the name and listen address of the flags, so adding an adapter leaves the Home
// Assistant entry of the first alone. Each further entry gets "-<adapter>" appended to the name (and " <adapter>" to the friendly name) and the
// port after the one before, unless listen is a list with an address for every adapter.
func planNodes(adapters, listen, name, friendly string) ([]node, error) {
	var names []string
	seen := map[string]bool{}
	for _, entry := range strings.Split(adapters, ",") {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		members := strings.Split(entry, "+")
		for i := range members {
			a := strings.TrimSpace(members[i])
			if a == "" {
				return nil, fmt.Errorf("adapter list %q has an empty name", entry)
			} else if seen[a] {
				return nil, fmt.Errorf("adapter %s given twice", a)
			}
			seen[a] = true
			members[i] = a
		}
		names = append(names, strings.Join(members, "+"))
	}
	if len(names) == 0 {
		return nil, errors.New("no adapter")
	}
	addrs, err := listenAddrs(listen, len(names))
	if err != nil {
		return nil, err
	}
	nodes := make([]node, len(names))
	for i, a := range names {
		n := node{adapter: a, name: name, friendly: friendly, listen: addrs[i]}
		if i > 0 {
			n.name += "-" + strings.ToLower(strings.ReplaceAll(a, "+", "-"))
			if n.friendly != "" {
				n.friendly += " " + a
			}
		}
		if n.friendly == "" {
			n.friendly = n.name
		}
		nodes[i] = n
	}
	return nodes, nil
}

// listenAddrs gives n listen addresses: the entries of a comma-separated list, which must have n, or a single
// address and the n-1 ports after it. Port 0 stays 0, a free port each.
func listenAddrs(listen string, n int) ([]string, error) {
	if strings.Contains(listen, ",") {
		list := strings.Split(listen, ",")
		if len(list) != n {
			return nil, fmt.Errorf("-listen has %d addresses for %d adapters", len(list), n)
		}
		for i := range list {
			list[i] = strings.TrimSpace(list[i])
		}
		return list, nil
	}
	if n == 1 {
		return []string{listen}, nil
	}
	host, p, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(p)
	if err != nil || port < 0 || port+n-1 > 65535 {
		return nil, fmt.Errorf("-listen %s: no %d ports from %s", listen, n, p)
	}
	addrs := make([]string, n)
	for i := range addrs {
		q := port
		if port != 0 {
			q += i
		}
		addrs[i] = net.JoinHostPort(host, strconv.Itoa(q))
	}
	return addrs, nil
}

// fakeAddr gives the fake adapter hciN the address fake.AdapterAddr+N, so several have distinct ones.
func fakeAddr(name string) uint64 {
	n, _ := strconv.ParseUint(strings.TrimPrefix(name, "hci"), 10, 8)
	return fake.AdapterAddr + n
}

// openNode opens the node's adapter, or its members and pools them, and gives the connection slots it offers:
// slots for each adapter. A member that fails to open is logged and left out of the pool; only every member
// failing is an error.
func openNode(n node, open func(string, *logx.Logger) (ble.Adapter, error), slots int, log *logx.Logger) (ble.Adapter, int, error) {
	names := n.members()
	if len(names) == 1 {
		a, err := open(names[0], log)
		return a, slots, err
	}
	var members []pool.Member
	var errs []error
	for _, name := range names {
		a, err := open(name, log)
		if err != nil {
			log.Error("open adapter, pooling the others", "adapter", name, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		members = append(members, pool.Member{Name: name, Adapter: a})
	}
	if len(members) == 0 {
		return nil, 0, errors.Join(errs...)
	}
	return pool.New(members, slots, log), slots * len(members), nil
}
