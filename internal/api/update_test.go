package api

import (
	"sync"
	"testing"
)

// fakeUpdates is an UpdateSource whose latest release the test sets.
type fakeUpdates struct {
	mu                 sync.Mutex
	latest, url, notes string
	ok                 bool
	checks, installs   int
}

func (f *fakeUpdates) Current() string { return "0.7.0" }

func (f *fakeUpdates) Latest() (version, url, notes string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.latest, f.url, f.notes, f.ok
}

func (f *fakeUpdates) Check() {
	f.mu.Lock()
	f.checks++
	f.mu.Unlock()
}

func (f *fakeUpdates) Install() {
	f.mu.Lock()
	f.installs++
	f.mu.Unlock()
}

func (f *fakeUpdates) counts() (checks, installs int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checks, f.installs
}

func fieldText(fs []field, num int) string {
	for _, f := range fs {
		if int(f.num) == num {
			return string(f.data)
		}
	}
	return ""
}

func TestUpdateEntityListed(t *testing.T) {
	tc := startServer(t, testAdapter{}, withConfig(Config{Name: "test", Update: &fakeUpdates{}}))
	e, ok := tc.listAll()["firmware"]
	if !ok || e.typ != msgListEntitiesUpdateResponse {
		t.Fatalf("no update entity: %+v", e)
	}
	if fieldText(e.fs, 8) != "firmware" || fieldValue(e.fs, 7) != entityConfig || fieldText(e.fs, 3) != "Firmware" {
		t.Errorf("listed as %+v", e.fs)
	}
	if _, ok := startServer(t, testAdapter{}).listAll()["firmware"]; ok {
		t.Error("update entity without a source")
	}
}

// expectUpdate reads update states until one has the wanted missing_state.
func (tc *testClient) expectUpdate(missing bool) []field {
	tc.t.Helper()
	for {
		fs := tc.expect(msgUpdateStateResponse)
		if uint32(fieldValue(fs, 1)) == entityKey("firmware") && (fieldValue(fs, 2) != 0) == missing {
			return fs
		}
	}
}

func TestUpdateEntityState(t *testing.T) {
	src := &fakeUpdates{}
	tc := startServer(t, testAdapter{}, withConfig(Config{Name: "test", Update: src}))
	tc.send(msgSubscribeStatesRequest, nil)
	tc.expectUpdate(true)

	src.mu.Lock()
	src.latest, src.url, src.notes, src.ok = "0.8.0", "https://x/r", "opkg upgrade btproxy", true
	src.mu.Unlock()
	tc.s.PushStates()
	fs := tc.expectUpdate(false)
	for num, want := range map[int]string{6: "0.7.0", 7: "0.8.0", 8: "btproxy", 9: "opkg upgrade btproxy",
		10: "https://x/r"} {
		if got := fieldText(fs, num); got != want {
			t.Errorf("field %d %q, want %q", num, got, want)
		}
	}
}

func TestUpdateCommands(t *testing.T) {
	src := &fakeUpdates{}
	tc := startServer(t, testAdapter{}, withConfig(Config{Name: "test", Update: src}))
	command := func(key uint32, cmd uint64) {
		var e enc
		e.fixed32(1, key)
		e.uint(2, cmd)
		tc.send(msgUpdateCommandRequest, e.b)
	}
	command(entityKey("firmware"), 2)
	command(entityKey("firmware"), 1)
	command(entityKey("scanning"), 2)
	// A ping after the commands: once it is answered, the commands before it have been handled.
	tc.send(msgPingRequest, nil)
	tc.expect(msgPingResponse)
	if checks, installs := src.counts(); checks != 1 || installs != 1 {
		t.Errorf("checks %d, installs %d; want 1 and 1", checks, installs)
	}
}
