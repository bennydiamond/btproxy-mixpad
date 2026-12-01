package main

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/api"
)

// Each family has its header once, then a line per node; counters a node's adapter does not keep are left
// out, and a family no node has is left out whole. Label values are escaped.
func TestWriteMetrics(t *testing.T) {
	got := string(writeMetrics(metricsInfo{version: "0.8.0", backend: `a"b\c`, uptime: 90*time.Second + 500*time.Millisecond,
		mem: 12345678, hasMem: true}, []metricsNode{
		{name: "proxy", m: api.Metrics{Clients: 1, Connections: 2, FreeSlots: 1, ConnectAttempts: 10, ConnectsMade: 9,
			Adverts: 1000, AdvertsDropped: 3, ScannerRunning: true, Restarts: 2, HasRestarts: true}},
		{name: "proxy-hci1", m: api.Metrics{FreeSlots: 3}},
	}))
	want := `# HELP btproxy_info Version and backend of the running btproxy.
# TYPE btproxy_info gauge
btproxy_info{version="0.8.0",backend="a\"b\\c"} 1
# HELP btproxy_uptime_seconds Time since btproxy started.
# TYPE btproxy_uptime_seconds gauge
btproxy_uptime_seconds 90
# HELP btproxy_memory_bytes Resident memory of the process.
# TYPE btproxy_memory_bytes gauge
btproxy_memory_bytes 12345678
# HELP btproxy_clients Home Assistant API clients connected.
# TYPE btproxy_clients gauge
btproxy_clients{node="proxy"} 1
btproxy_clients{node="proxy-hci1"} 0
# HELP btproxy_connections Bluetooth connections established.
# TYPE btproxy_connections gauge
btproxy_connections{node="proxy"} 2
btproxy_connections{node="proxy-hci1"} 0
# HELP btproxy_connection_slots_free Connection slots free.
# TYPE btproxy_connection_slots_free gauge
btproxy_connection_slots_free{node="proxy"} 1
btproxy_connection_slots_free{node="proxy-hci1"} 3
# HELP btproxy_connect_attempts_total Connects handed to the adapter.
# TYPE btproxy_connect_attempts_total counter
btproxy_connect_attempts_total{node="proxy"} 10
btproxy_connect_attempts_total{node="proxy-hci1"} 0
# HELP btproxy_connects_made_total Connects that connected.
# TYPE btproxy_connects_made_total counter
btproxy_connects_made_total{node="proxy"} 9
btproxy_connects_made_total{node="proxy-hci1"} 0
# HELP btproxy_adverts_total Advertisements received from the adapter.
# TYPE btproxy_adverts_total counter
btproxy_adverts_total{node="proxy"} 1000
btproxy_adverts_total{node="proxy-hci1"} 0
# HELP btproxy_adverts_dropped_total Advertisements not queued for a client that fell behind.
# TYPE btproxy_adverts_dropped_total counter
btproxy_adverts_dropped_total{node="proxy"} 3
btproxy_adverts_dropped_total{node="proxy-hci1"} 0
# HELP btproxy_scanner_running Whether the scanner runs (1) or not (0).
# TYPE btproxy_scanner_running gauge
btproxy_scanner_running{node="proxy"} 1
btproxy_scanner_running{node="proxy-hci1"} 0
# HELP btproxy_bluetoothd_restarts_total Times the watchdog restarted bluetoothd.
# TYPE btproxy_bluetoothd_restarts_total counter
btproxy_bluetoothd_restarts_total{node="proxy"} 2
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(string(writeMetrics(metricsInfo{}, nil)), "memory") {
		t.Error("memory without a reading")
	}
}

// The proxy serves its metrics on -metrics, with a line for its node.
func TestMetricsEndpoint(t *testing.T) {
	port := freePort(t)
	startProxy(t, nil, "-backend", "fake", "-mdns=false", "-name", "proxy", "-mac", "02:00:00:00:00:01",
		"-listen", "127.0.0.1:"+freePort(t), "-metrics", "127.0.0.1:"+port)
	var body string
	waitFor(t, "metrics", func() bool {
		c, err := net.Dial("tcp", "127.0.0.1:"+port)
		if err != nil {
			return false
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		io.WriteString(c, "GET /metrics HTTP/1.1\r\nHost: x\r\n\r\n")
		b, _ := io.ReadAll(c)
		body = string(b)
		return true
	})
	for _, want := range []string{"btproxy_info{", `btproxy_connection_slots_free{node="proxy"} 3`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in:\n%s", want, body)
		}
	}
}

func TestCheckMetrics(t *testing.T) {
	for v, ok := range map[string]bool{"": true, ":9101": true, "127.0.0.1:9101": true, "9101": false, ":1,:2": false} {
		if err := checkMetrics(v); (err == nil) != ok {
			t.Errorf("%q: %v", v, err)
		}
	}
}

// A metrics address that cannot be bound is logged, and the proxy serves on: metrics are optional.
func TestMetricsListenFailureNotFatal(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	listen := "127.0.0.1:" + freePort(t)
	p := startProxy(t, nil, "-backend", "fake", "-mdns=false", "-name", "proxy", "-mac", "02:00:00:00:00:01",
		"-listen", listen, "-metrics", busy.Addr().String())
	p.waitLog(t, "metrics")
	if _, err := queryDeviceInfo(listen); err != nil {
		t.Errorf("API not served: %v", err)
	}
}
