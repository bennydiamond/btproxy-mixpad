package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFromGitHub(t *testing.T) {
	var agent string
	status, body := http.StatusOK, `{"tag_name":"v0.8.0","html_url":"https://x/r","body":"notes"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent = r.Header.Get("User-Agent")
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	ctx := context.Background()

	got, err := FromGitHub(ctx, srv.Client(), srv.URL, "btproxy/0.7.0")
	if err != nil || got != (Release{"0.8.0", "https://x/r", "notes"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if agent != "btproxy/0.7.0" {
		t.Errorf("user agent %q", agent)
	}
	for _, c := range []struct {
		status int
		body   string
	}{
		{http.StatusForbidden, `{"message":"rate limited"}`},
		{http.StatusOK, "not json"},
		{http.StatusOK, `{"tag_name":""}`},
	} {
		status, body = c.status, c.body
		if r, err := FromGitHub(ctx, srv.Client(), srv.URL, "btproxy/0.7.0"); err == nil {
			t.Errorf("%d %q: got %+v, no error", c.status, c.body, r)
		}
	}
}
