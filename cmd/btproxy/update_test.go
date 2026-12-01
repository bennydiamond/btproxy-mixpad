package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/logx"
	"github.com/yuzi-co/btproxy/internal/update"
)

// fakeFetch returns the queued results in turn, then the last one again.
type fakeFetch struct {
	results []update.Release
	errs    []error
	calls   int
}

func (f *fakeFetch) fetch(context.Context) (update.Release, error) {
	i := min(f.calls, len(f.results)-1)
	f.calls++
	return f.results[i], f.errs[i]
}

func testUpdater(f *fakeFetch) (*updater, *int, *time.Time) {
	changes := 0
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	u := newUpdater("0.7.0", updateSrc{name: "test", fetch: f.fetch, every: time.Hour, howto: "opkg upgrade btproxy"},
		logx.Discard())
	u.onChange = func() { changes++ }
	u.now = func() time.Time { return now }
	return u, &changes, &now
}

func TestUpdaterKeepsTheLastRelease(t *testing.T) {
	f := &fakeFetch{
		results: []update.Release{{}, {Version: "0.8.0"}, {}},
		errs:    []error{errors.New("offline"), nil, errors.New("rate limited")},
	}
	u, changes, now := testUpdater(f)
	ctx := context.Background()
	if _, _, _, ok := u.Latest(); ok {
		t.Fatal("known before any check")
	}
	u.poll(ctx, false)
	if _, _, _, ok := u.Latest(); ok {
		t.Fatal("known after a failed check")
	}
	*now = now.Add(time.Hour)
	u.poll(ctx, false)
	v, url, notes, ok := u.Latest()
	if !ok || v != "0.8.0" || url != "https://github.com/yuzi-co/btproxy/releases/tag/v0.8.0" ||
		!strings.Contains(notes, "opkg upgrade btproxy") {
		t.Fatalf("latest %q %q %q %v", v, url, notes, ok)
	}
	*now = now.Add(time.Hour)
	u.poll(ctx, false)
	if v, _, _, ok := u.Latest(); !ok || v != "0.8.0" {
		t.Fatalf("lost after a failed check: %q %v", v, ok)
	}
	if *changes != 1 {
		t.Errorf("%d changes, want 1", *changes)
	}
}

// Home Assistant's refresh checks at once, but at most once a minute.
func TestUpdaterCheckRateLimited(t *testing.T) {
	f := &fakeFetch{results: []update.Release{{Version: "0.8.0", URL: "https://x/r", Notes: "notes"}}, errs: []error{nil}}
	u, changes, now := testUpdater(f)
	ctx := context.Background()
	u.poll(ctx, true)
	u.poll(ctx, true)
	if f.calls != 1 {
		t.Fatalf("%d fetches within a minute, want 1", f.calls)
	}
	*now = now.Add(time.Minute)
	u.poll(ctx, true)
	if f.calls != 2 || *changes != 1 {
		t.Fatalf("fetches %d, changes %d; want 2 and 1", f.calls, *changes)
	}
	// A source's own URL is kept. The notes are only the upgrade command: Home Assistant shows 255 characters
	// of them, which would cut a release's own notes off mid-text.
	if _, url, notes, _ := u.Latest(); url != "https://x/r" || notes != "Upgrade with: opkg upgrade btproxy" {
		t.Errorf("url %q, notes %q", url, notes)
	}
}

// Until the first check succeeds, it is retried hourly even where the interval is a day: a PC that starts
// offline would show nothing for a day otherwise.
func TestUpdaterRetriesSoonerWhileUnknown(t *testing.T) {
	f := &fakeFetch{results: []update.Release{{Version: "0.8.0"}}, errs: []error{nil}}
	u, _, _ := testUpdater(f)
	u.src.every = 24 * time.Hour
	if got := u.nextWait(); got != time.Hour {
		t.Errorf("wait while unknown %v, want 1h", got)
	}
	u.poll(context.Background(), false)
	if got := u.nextWait(); got != 24*time.Hour {
		t.Errorf("wait once known %v, want 24h", got)
	}
}

func TestUpdateWanted(t *testing.T) {
	for _, c := range []struct {
		version string
		enabled bool
		want    bool
	}{{"dev", true, false}, {"0.7.0", false, false}, {"0.7.0", true, true}} {
		if got := updateWanted(c.version, c.enabled); got != c.want {
			t.Errorf("updateWanted(%q, %v) = %v", c.version, c.enabled, got)
		}
	}
}

// Install logs the upgrade command at most once a minute, however often the button is pressed.
func TestInstallLogRateLimited(t *testing.T) {
	var buf bytes.Buffer
	u, _, now := testUpdater(&fakeFetch{})
	u.log = logx.New(&buf, logx.LevelInfo, nil)
	u.Install()
	u.Install()
	*now = now.Add(30 * time.Second)
	u.Install()
	*now = now.Add(31 * time.Second)
	u.Install()
	if n := strings.Count(buf.String(), "not supported"); n != 2 {
		t.Errorf("%d log lines, want 2:\n%s", n, buf.String())
	}
}
