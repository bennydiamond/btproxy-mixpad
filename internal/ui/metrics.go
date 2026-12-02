package ui

import (
	"net"

	"github.com/yuzi-co/btproxy/internal/logx"
)

// ServeMetrics answers GET /metrics on l with body() in Prometheus' text format, until l is closed. It asks for
// no password, as Prometheus scrapers expect, so body must hold nothing secret.
func ServeMetrics(l net.Listener, body func() []byte, log *logx.Logger) error {
	return serve(l, func(r *Request) *Response {
		switch {
		case r.Path != "/metrics":
			return text(404, "not found")
		case r.Method != "GET":
			return text(405, "method not allowed")
		}
		return &Response{Status: 200, Type: "text/plain; version=0.0.4; charset=utf-8", Body: body()}
	}, log, defaultLimits)
}
