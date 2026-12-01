package main

import (
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestServiceArgs(t *testing.T) {
	cfg := serviceConfig()
	other := filepath.Join(t.TempDir(), "b.json")
	for _, c := range []struct{ in, want []string }{
		{[]string{"-service", "install", "-config", other}, []string{"-config", cfg}},
		{[]string{"-config", other, "-name", "pc", "-service=install", "-debug", "-tray", "-log-file="},
			[]string{"-config", cfg, "-name=pc", "-debug=true"}},
		{[]string{"-service", "install", "-service-user", "S-1-5-18", "-debug"}, []string{"-config", cfg, "-debug=true"}},
	} {
		a, err := newApp(flag.NewFlagSet("btproxy", flag.ContinueOnError), c.in)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := serviceArgs(a); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("serviceArgs(%q) = %q, %v, want %q", c.in, got, err, c.want)
		}
	}
}

// Secrets would be readable on the service's command line, and files outside %ProgramData%\btproxy could be
// links that point SYSTEM at any file.
func TestServiceArgsRefused(t *testing.T) {
	data := serviceDataDir()
	user := t.TempDir()
	for _, c := range []struct {
		in []string
		ok bool
	}{
		{[]string{"-encryption-key", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="}, false},
		{[]string{"-ui-password", "x"}, false},
		{[]string{"-status-file", filepath.Join(user, "status.json")}, false},
		{[]string{"-encryption-key-file", filepath.Join(user, "key")}, false},
		{[]string{"-ui-password-file", filepath.Join(user, "pw")}, false},
		{[]string{"-status-file", filepath.Join(data, "..", "x", "status.json")}, false},
		{[]string{"-status-file", data + `-evil\status.json`}, false},
		{[]string{"-status-file", "status.json"}, false},
		{[]string{"-status-file", filepath.Join(data, "status.json")}, true},
		{[]string{"-encryption-key-file", strings.ToUpper(filepath.Join(data, "key"))}, true},
		{[]string{"-status-file="}, true},
	} {
		a, err := newApp(flag.NewFlagSet("btproxy", flag.ContinueOnError), append([]string{"-service", "install"}, c.in...))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := serviceArgs(a); (err == nil) != c.ok {
			t.Errorf("serviceArgs(%q): err %v, want ok %v", c.in, err, c.ok)
		}
	}
}

func TestJoinArgs(t *testing.T) {
	got := joinArgs([]string{"-service", "install", `-config=C:\Users\a b\c.json`, `-name=x"y`, ""})
	want := `-service install "-config=C:\Users\a b\c.json" -name=x\"y ""`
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

// The tray offers to update the service when its copy holds other bytes than the tray's executable.
func TestSameContent(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a, same, other, longer := write("a", "btproxy 1"), write("b", "btproxy 1"), write("c", "btproxy 2"), write("d", "btproxy 10")
	for _, c := range []struct {
		x, y string
		want bool
	}{{a, same, true}, {a, other, false}, {a, longer, false}} {
		if got, err := sameContent(c.x, c.y); err != nil || got != c.want {
			t.Errorf("sameContent(%s, %s) = %v, %v, want %v", filepath.Base(c.x), filepath.Base(c.y), got, err, c.want)
		}
	}
	if _, err := sameContent(a, filepath.Join(dir, "missing")); err == nil {
		t.Error("sameContent with a missing file: want an error")
	}
}

func TestServiceCommandUnknown(t *testing.T) {
	a, err := newApp(flag.NewFlagSet("btproxy", flag.ContinueOnError), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serviceCommand("upgrade", a); err == nil || !strings.Contains(err.Error(), "install, update or uninstall") {
		t.Errorf("serviceCommand(upgrade) = %v, want the commands listed", err)
	}
}
