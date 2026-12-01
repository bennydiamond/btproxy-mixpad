package main

import (
	"context"
	"sync"
	"time"

	"github.com/yuzi-co/btproxy/internal/logx"
	"github.com/yuzi-co/btproxy/internal/update"
)

const (
	checkMinInterval = time.Minute      // Home Assistant's refresh checks at most this often
	fetchTimeout     = 30 * time.Second // for one check
	releaseTagURL    = "https://github.com/yuzi-co/btproxy/releases/tag/v"
	retryUnknown     = time.Hour // between timed checks until one succeeds
)

// updateSrc is where the latest release comes from on this platform.
type updateSrc struct {
	name         string
	fetch        func(context.Context) (update.Release, error)
	first, every time.Duration // the first check after start, then the interval
	howto        string        // how to upgrade, the first line of the release notes
}

// updater implements api.UpdateSource: it checks src on a timer and when Home Assistant asks.
type updater struct {
	current  string
	src      updateSrc
	log      *logx.Logger
	onChange func()           // the latest release changed; set before run
	now      func() time.Time // for the tests
	checkNow chan struct{}

	mu          sync.Mutex
	latest      update.Release
	ok          bool
	lastCheck   time.Time // of a check Home Assistant asked for
	lastInstall time.Time // when Install last logged
}

func newUpdater(current string, src updateSrc, log *logx.Logger) *updater {
	return &updater{current: current, src: src, log: log, onChange: func() {}, now: time.Now,
		checkNow: make(chan struct{}, 1)}
}

// updateWanted tells whether to show the update entity: not for an unstamped build, which has no version to
// compare, nor with -update-check off.
func updateWanted(version string, enabled bool) bool { return enabled && version != "dev" }

func (u *updater) Current() string { return u.current }

func (u *updater) Latest() (version, url, notes string, ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.latest.Version, u.latest.URL, u.latest.Notes, u.ok
}

// Check asks run for a check without waiting for it.
func (u *updater) Check() {
	select {
	case u.checkNow <- struct{}{}:
	default:
	}
}

// Install logs how to upgrade, at most once a minute however often the button is pressed.
func (u *updater) Install() {
	u.mu.Lock()
	now := u.now()
	recent := !u.lastInstall.IsZero() && now.Sub(u.lastInstall) < checkMinInterval
	if !recent {
		u.lastInstall = now
	}
	u.mu.Unlock()
	if recent {
		return
	}
	u.log.Info("installing from Home Assistant is not supported; upgrade with: " + u.src.howto)
}

// run checks after src.first, then every src.every and when asked, until stop closes.
func (u *updater) run(stop <-chan struct{}) {
	t := time.NewTimer(u.src.first)
	defer t.Stop()
	for {
		manual := false
		select {
		case <-stop:
			return
		case <-t.C:
		case <-u.checkNow:
			manual = true
		}
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		u.poll(ctx, manual)
		cancel()
		if !manual {
			t.Reset(u.nextWait())
		}
	}
}

// poll checks once, unless a check Home Assistant asked for came less than checkMinInterval ago. A failure keeps
// what was known.
func (u *updater) poll(ctx context.Context, manual bool) {
	if manual {
		u.mu.Lock()
		now := u.now()
		recent := now.Sub(u.lastCheck) < checkMinInterval
		if !recent {
			u.lastCheck = now
		}
		u.mu.Unlock()
		if recent {
			return
		}
	}
	r, err := u.src.fetch(ctx)
	if err != nil || r.Version == "" {
		u.log.Debug("update check failed", "source", u.src.name, "err", err)
		return
	}
	if r.URL == "" {
		r.URL = releaseTagURL + r.Version
	}
	// Only the upgrade command: Home Assistant shows 255 characters of the notes, which would cut a release's own
	// notes off mid-text. The link leads to them.
	r.Notes = "Upgrade with: " + u.src.howto
	u.mu.Lock()
	changed := !u.ok || u.latest != r
	u.latest, u.ok = r, true
	u.mu.Unlock()
	if changed {
		u.log.Info("latest release", "version", r.Version, "source", u.src.name)
		u.onChange()
	}
}

// nextWait is the time to the next timed check: the source's interval, but at most retryUnknown until a check
// has succeeded.
func (u *updater) nextWait() time.Duration {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.ok {
		return min(u.src.every, retryUnknown)
	}
	return u.src.every
}
