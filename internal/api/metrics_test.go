package api

import (
	"testing"

	"github.com/yuzi-co/btproxy/internal/logx"
)

// Metrics reads the counters the sensors use; restarts only for an adapter that counts them.
func TestMetricsSnapshot(t *testing.T) {
	s := NewServer(Config{Name: "test", MaxConnections: 3}, restartAdapter{}, logx.Discard())
	s.stats.connTried.Add(2)
	s.recordConnect(true)
	s.stats.adverts.Add(5)
	s.stats.advDropped.Add(1)
	m := s.Metrics()
	want := Metrics{FreeSlots: 3, ConnectAttempts: 2, ConnectsMade: 1, Adverts: 5, AdvertsDropped: 1,
		Restarts: 7, HasRestarts: true}
	if m != want {
		t.Errorf("got %+v, want %+v", m, want)
	}
	if NewServer(Config{Name: "test"}, &testAdapter{}, logx.Discard()).Metrics().HasRestarts {
		t.Error("restarts for an adapter that does not count them")
	}
}
