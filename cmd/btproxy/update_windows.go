package main

import (
	"context"
	"net/http"
	"time"

	"github.com/yuzi-co/btproxy/internal/update"
)

// platformUpdateSource asks GitHub for the latest release, a few minutes after start and then daily.
func platformUpdateSource() (updateSrc, bool) {
	c := &http.Client{Timeout: fetchTimeout}
	return updateSrc{
		name: "GitHub",
		fetch: func(ctx context.Context) (update.Release, error) {
			return update.FromGitHub(ctx, c, update.GitHubLatest, "btproxy/"+version)
		},
		first: 2 * time.Minute, every: 24 * time.Hour,
		howto: "download btproxy.exe from the release and start it, if btproxy is installed; else quit btproxy in the tray, replace btproxy.exe with it and start it again; for the service, then choose Update service in the tray",
	}, true
}
