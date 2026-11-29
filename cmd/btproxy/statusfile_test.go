package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The status file holds the settings page's lines and the figures as numbers, and goes for good on stop.
func TestStatusFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	a, err := newApp(flag.NewFlagSet("btproxy", flag.ContinueOnError), []string{"-status-file", path})
	if err != nil {
		t.Fatal(err)
	}
	a.statusPath = path
	if err := a.saveStatus(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f statusFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	if d := time.Since(time.Unix(f.Updated, 0)); d < -time.Second || d > 5*time.Second {
		t.Errorf("updated %d, %v ago", f.Updated, d)
	}
	keys := map[string]string{}
	for _, kv := range f.Status {
		keys[kv.Key] = kv.Value
	}
	if keys["Version"] != version || keys["Connections"] != "0" || keys["Scanner"] != "running" {
		t.Errorf("status lines %v", f.Status)
	}
	if f.Clients != 0 || f.ScanFailed {
		t.Errorf("figures %+v", f)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("temporary files left: %v", entries)
	}

	a.removeStatus()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("status file after stop: %v", err)
	}
	if err := a.saveStatus(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("status file written again after stop")
	}
}
