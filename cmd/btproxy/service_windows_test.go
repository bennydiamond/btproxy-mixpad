package main

import (
	"flag"
	"path/filepath"
	"slices"
	"testing"
)

func TestServiceArgs(t *testing.T) {
	const cfg = `C:\ProgramData\btproxy\config.json`
	other := filepath.Join(t.TempDir(), "b.json")
	for _, c := range []struct{ in, want []string }{
		{[]string{"-service", "install", "-config", other}, []string{"-config=" + other}},
		{[]string{"-config", other, "-name", "pc", "-service=install", "-debug"},
			[]string{"-name=pc", "-config=" + other, "-debug=true"}},
	} {
		a, err := newApp(flag.NewFlagSet("btproxy", flag.ContinueOnError), c.in)
		if err != nil {
			t.Fatal(err)
		}
		if got := serviceArgs(a, cfg); !slices.Equal(got, c.want) {
			t.Errorf("serviceArgs(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// Without -config, the service gets one in %ProgramData%.
	a, err := newApp(flag.NewFlagSet("btproxy", flag.ContinueOnError), []string{"-service", "install", "-debug"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := serviceArgs(a, cfg), []string{"-config", cfg, "-debug=true"}; !slices.Equal(got, want) {
		t.Errorf("serviceArgs = %q, want %q", got, want)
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
