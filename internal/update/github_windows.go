package update

// GitHub's API needs HTTPS, so the check lives in Windows builds only, which carry net/http already. On Linux
// it would add 2.4 MB to the router build.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// GitHubLatest is the API address of btproxy's latest release.
const GitHubLatest = "https://api.github.com/repos/yuzi-co/btproxy/releases/latest"

const (
	maxResponse = 1 << 20
	maxNotes    = 2000
)

// FromGitHub asks the releases API at url for the latest release. The request carries userAgent and nothing
// else that identifies the proxy.
func FromGitHub(ctx context.Context, c *http.Client, url, userAgent string) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)
	rsp, err := c.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("GitHub answered %s", rsp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(rsp.Body, maxResponse+1))
	if err != nil {
		return Release{}, err
	}
	if len(b) > maxResponse {
		return Release{}, errors.New("GitHub's answer is too long")
	}
	var r struct {
		Tag  string `json:"tag_name"`
		URL  string `json:"html_url"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return Release{}, fmt.Errorf("GitHub's answer: %w", err)
	}
	if r.Tag == "" {
		return Release{}, errors.New("GitHub's answer has no release tag")
	}
	if len(r.Body) > maxNotes {
		r.Body = strings.ToValidUTF8(r.Body[:maxNotes], "") // not cut inside a character
	}
	return Release{Version: Normalize(r.Tag), URL: r.URL, Notes: r.Body}, nil
}
