package main

import (
	"flag"
	"path/filepath"
	"slices"
	"testing"
)

func TestServiceArgs(t *testing.T) {
	cfg := serviceConfig()
	other := filepath.Join(t.TempDir(), "b.json")
	for _, c := range []struct{ in, want []string }{
		{[]string{"-service", "install", "-config", other}, []string{"-config", cfg}},
		{[]string{"-config", other, "-name", "pc", "-service=install", "-debug", "-tray", "-log-file", other},
			[]string{"-config", cfg, "-name=pc", "-debug=true"}},
		{[]string{"-service", "install", "-service-user", "S-1-5-18", "-debug"}, []string{"-config", cfg, "-debug=true"}},
	} {
		a, err := newApp(flag.NewFlagSet("btproxy", flag.ContinueOnError), c.in)
		if err != nil {
			t.Fatal(err)
		}
		if got := serviceArgs(a); !slices.Equal(got, c.want) {
			t.Errorf("serviceArgs(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestJoinArgs(t *testing.T) {
	got := joinArgs([]string{"-service", "install", `-config=C:\Users\a b\c.json`, `-name=x"y`})
	want := `-service install "-config=C:\Users\a b\c.json" "-name=x\"y"`
	if got != want {
		t.Errorf("joinArgs = %s, want %s", got, want)
	}
}

func TestServicePath(t *testing.T) {
	for in, want := range map[string]string{
		`"C:\Program Files\btproxy\btproxy.exe" -config "C:\ProgramData\btproxy\config.json"`: `C:\Program Files\btproxy\btproxy.exe`,
		`C:\btproxy\btproxy.exe -debug`: `C:\btproxy\btproxy.exe`,
		`C:\btproxy\btproxy.exe`:        `C:\btproxy\btproxy.exe`,
	} {
		if got := servicePath(in); got != want {
			t.Errorf("servicePath(%q) = %q, want %q", in, got, want)
		}
	}
}

// The service has no tray or token login, and keeps its files in %ProgramData%.
func TestNotInService(t *testing.T) {
	if inService {
		t.Skip("running as a service")
	}
	if defaultUI != "127.0.0.1:0" || !tokenLogin {
		t.Errorf("defaultUI %q, tokenLogin %v outside the service", defaultUI, tokenLogin)
	}
}
