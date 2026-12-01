package main

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/yuzi-co/btproxy/internal/api"
	"github.com/yuzi-co/btproxy/internal/ui"
)

// metricsInfo is what the metrics say about the process.
type metricsInfo struct {
	version, backend string
	uptime           time.Duration
	mem              uint64
	hasMem           bool
}

// metricsNode is one served device's counters.
type metricsNode struct {
	name string
	m    api.Metrics
}

// writeMetrics renders the metrics in Prometheus' text format (version 0.0.4). Each family is written once with
// a line per node; a family that no node has (the restart counters, the memory) is left out.
func writeMetrics(info metricsInfo, nodes []metricsNode) []byte {
	var b strings.Builder
	header := func(name, typ, help string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
	}
	header("btproxy_info", "gauge", "Version and backend of the running btproxy.")
	fmt.Fprintf(&b, "btproxy_info{version=%s,backend=%s} 1\n", labelValue(info.version), labelValue(info.backend))
	header("btproxy_uptime_seconds", "gauge", "Time since btproxy started.")
	fmt.Fprintf(&b, "btproxy_uptime_seconds %d\n", int64(info.uptime/time.Second))
	if info.hasMem {
		header("btproxy_memory_bytes", "gauge", "Resident memory of the process.")
		fmt.Fprintf(&b, "btproxy_memory_bytes %d\n", info.mem)
	}
	family := func(name, typ, help string, value func(api.Metrics) (uint64, bool)) {
		headed := false
		for _, n := range nodes {
			v, ok := value(n.m)
			if !ok {
				continue
			}
			if !headed {
				header(name, typ, help)
				headed = true
			}
			fmt.Fprintf(&b, "%s{node=%s} %d\n", name, labelValue(n.name), v)
		}
	}
	always := func(v func(api.Metrics) uint64) func(api.Metrics) (uint64, bool) {
		return func(m api.Metrics) (uint64, bool) { return v(m), true }
	}
	family("btproxy_clients", "gauge", "Home Assistant API clients connected.",
		always(func(m api.Metrics) uint64 { return uint64(m.Clients) }))
	family("btproxy_connections", "gauge", "Bluetooth connections established.",
		always(func(m api.Metrics) uint64 { return uint64(m.Connections) }))
	family("btproxy_connection_slots_free", "gauge", "Connection slots free.",
		always(func(m api.Metrics) uint64 { return uint64(max(m.FreeSlots, 0)) }))
	family("btproxy_connect_attempts_total", "counter", "Connects handed to the adapter.",
		always(func(m api.Metrics) uint64 { return m.ConnectAttempts }))
	family("btproxy_connects_made_total", "counter", "Connects that connected.",
		always(func(m api.Metrics) uint64 { return m.ConnectsMade }))
	family("btproxy_adverts_total", "counter", "Advertisements received from the adapter.",
		always(func(m api.Metrics) uint64 { return m.Adverts }))
	family("btproxy_adverts_dropped_total", "counter", "Advertisements not queued for a client that fell behind.",
		always(func(m api.Metrics) uint64 { return m.AdvertsDropped }))
	family("btproxy_scanner_running", "gauge", "Whether the scanner runs (1) or not (0).",
		always(func(m api.Metrics) uint64 {
			if m.ScannerRunning {
				return 1
			}
			return 0
		}))
	family("btproxy_bluetoothd_restarts_total", "counter", "Times the watchdog restarted bluetoothd.",
		func(m api.Metrics) (uint64, bool) { return m.Restarts, m.HasRestarts })
	family("btproxy_adapter_recoveries_total", "counter", "Times the adapter was power-cycled or reset.",
		func(m api.Metrics) (uint64, bool) { return m.Recoveries, m.HasRecoveries })
	return []byte(b.String())
}

// labelValue quotes a label value as the text format wants: backslash, double quote and newline escaped.
func labelValue(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// startMetrics serves the metrics of every node on addr. A listen failure stops the proxy, as for -ui.
func (a *app) startMetrics(addr, backend string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	start := time.Now()
	a.log.Info("metrics", "listen", l.Addr().String())
	go ui.ServeMetrics(l, func() []byte {
		info := metricsInfo{version: version, backend: backend, uptime: time.Since(start)}
		info.mem, info.hasMem = api.MemoryBytes()
		a.mu.Lock()
		served := append([]appNode(nil), a.nodes...)
		a.mu.Unlock()
		nodes := make([]metricsNode, 0, len(served))
		for _, n := range served { // outside a.mu: Metrics takes the server's locks
			nodes = append(nodes, metricsNode{name: n.name, m: n.srv.Metrics()})
		}
		return writeMetrics(info, nodes)
	}, a.log)
	return nil
}

// checkMetrics accepts an empty address (off) or a host and port.
func checkMetrics(v string) error {
	if v == "" {
		return nil
	}
	if strings.Contains(v, ",") {
		return errors.New("one address only")
	}
	return checkListen(v)
}
