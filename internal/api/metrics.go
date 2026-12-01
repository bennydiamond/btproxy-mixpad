package api

import "github.com/yuzi-co/btproxy/internal/ble"

// Metrics is a snapshot of the counters behind the diagnostic sensors, for a Prometheus endpoint.
type Metrics struct {
	Clients, Connections, FreeSlots int
	ConnectAttempts, ConnectsMade   uint64
	Adverts, AdvertsDropped         uint64
	ScannerRunning                  bool
	Restarts, Recoveries            uint64 // bluetoothd restarts and adapter recoveries
	HasRestarts, HasRecoveries      bool   // whether the adapter counts them
}

// Metrics returns the server's counters now.
func (s *Server) Metrics() Metrics {
	m := Metrics{
		ConnectAttempts: s.stats.connTried.Load(),
		ConnectsMade:    s.stats.connMade.Load(),
		Adverts:         s.stats.adverts.Load(),
		AdvertsDropped:  s.stats.advDropped.Load(),
	}
	m.Connections, m.FreeSlots = s.slots()
	if ms, ok := s.adapter.(ble.ModeScanner); ok {
		m.ScannerRunning = ms.ScanStatus().State == ble.ScanRunning
	}
	s.mu.Lock()
	m.Clients = len(s.clients)
	if _, ok := s.adapter.(ble.ModeScanner); !ok {
		m.ScannerRunning = s.stopScan != nil
	}
	s.mu.Unlock()
	if rc, ok := s.adapter.(ble.RestartCounter); ok {
		m.Restarts, m.HasRestarts = rc.Restarts(), true
	}
	if rc, ok := s.adapter.(ble.RecoveryCounter); ok {
		m.Recoveries, m.HasRecoveries = rc.Recoveries(), true
	}
	return m
}

// MemoryBytes is the process's resident memory, where the OS tells it (Linux).
func MemoryBytes() (uint64, bool) { return rssBytes() }
