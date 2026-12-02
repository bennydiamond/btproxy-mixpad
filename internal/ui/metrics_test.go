package ui

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/logx"
)

func rawGet(t *testing.T, addr, method, path string) string {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, method+" "+path+" HTTP/1.1\r\nHost: x\r\nContent-Length: 0\r\n\r\n")
	b, _ := io.ReadAll(c)
	return string(b)
}

// Only GET /metrics answers, with Prometheus' text format; nothing asks for a password.
func TestServeMetrics(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go ServeMetrics(l, func() []byte { return []byte("btproxy_up 1\n") }, logx.Discard())
	addr := l.Addr().String()

	got := rawGet(t, addr, "GET", "/metrics")
	if !strings.HasPrefix(got, "HTTP/1.1 200") || !strings.Contains(got, "text/plain; version=0.0.4; charset=utf-8") ||
		!strings.HasSuffix(got, "btproxy_up 1\n") {
		t.Errorf("GET /metrics:\n%s", got)
	}
	if got := rawGet(t, addr, "POST", "/metrics"); !strings.HasPrefix(got, "HTTP/1.1 405") {
		t.Errorf("POST /metrics:\n%s", got)
	}
	if got := rawGet(t, addr, "GET", "/"); !strings.HasPrefix(got, "HTTP/1.1 404") {
		t.Errorf("GET /:\n%s", got)
	}
}
