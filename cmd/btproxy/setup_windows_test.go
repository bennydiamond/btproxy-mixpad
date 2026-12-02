package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestDecideStart(t *testing.T) {
	plain := startFacts{interactive: true, own: "0.11.0"}
	with := func(change func(*startFacts)) startFacts {
		f := plain
		change(&f)
		return f
	}
	for name, tc := range map[string]struct {
		facts startFacts
		want  startAction
	}{
		"first run":                     {with(func(f *startFacts) { f.firstRun = true }), startAsk},
		"first run, flags or service":   {with(func(f *startFacts) { f.firstRun, f.interactive = true, false }), startRun},
		"first run, dev build":          {with(func(f *startFacts) { f.firstRun, f.own = true, "dev" }), startRun},
		"set up before, not installed":  {plain, startRun},
		"the installed copy":            {with(func(f *startFacts) { f.installed, f.inPlace = "0.10.0", true }), startRun},
		"newer than the installed copy": {with(func(f *startFacts) { f.installed = "0.10.0" }), startUpdate},
		"same as the installed copy":    {with(func(f *startFacts) { f.installed = "0.11.0" }), startInstalled},
		"older than the installed copy": {with(func(f *startFacts) { f.installed = "0.12.0" }), startInstalled},
		"release over an installed dev": {with(func(f *startFacts) { f.installed = "dev" }), startUpdate},
		"dev build, one installed":      {with(func(f *startFacts) { f.installed, f.own = "0.10.0", "dev" }), startRun},
		"newer, flags":                  {with(func(f *startFacts) { f.installed, f.interactive = "0.10.0", false }), startRun},
	} {
		if got := decideStart(tc.facts); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// testSetup installs into temporary folders and registry names of its own.
func testSetup(t *testing.T) setup {
	t.Helper()
	dir := t.TempDir()
	id := "btproxy-test-" + strconv.Itoa(os.Getpid())
	s := setup{dir: filepath.Join(dir, "Programs", "btproxy"), shortcut: filepath.Join(dir, "btproxy.lnk"),
		uninstallKey: `Software\` + id, runValue: id}
	t.Cleanup(func() {
		registry.DeleteKey(registry.CURRENT_USER, s.uninstallKey)
		setAutostart(id, false, "")
	})
	return s
}

func TestSetupInstallUpdateRemove(t *testing.T) {
	s := testSetup(t)
	if v := s.version(); v != "" {
		t.Fatalf("installed before the test: %q", v)
	}
	from := filepath.Join(t.TempDir(), "btproxy.exe")
	for _, content := range []string{"first", "second"} { // the second replaces the first
		if err := os.WriteFile(from, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := s.install(from, "1.2.3"); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(s.exe()); string(b) != content {
			t.Errorf("installed %q, want %q", b, content)
		}
	}
	if v := s.version(); v != "1.2.3" {
		t.Errorf("version %q", v)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, s.uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	un, _, _ := k.GetStringValue("UninstallString")
	k.Close()
	if want := `"` + s.exe() + `" -setup uninstall`; un != want {
		t.Errorf("UninstallString %s, want %s", un, want)
	}
	if !autostartEnabled(s.runValue) {
		t.Error("not started with Windows")
	}
	lnk, err := os.ReadFile(s.shortcut)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(lnk, []byte{0x4c, 0, 0, 0}) || !bytes.Contains(lnk, utf16LE(filepath.Base(s.exe()))) {
		t.Errorf("not a shortcut to %s", s.exe())
	}
	left, _ := filepath.Glob(filepath.Join(s.dir, "*"))
	if len(left) != 2 {
		t.Errorf("in the folder: %v, want the program and its icon", left)
	}

	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
	if s.version() != "" || autostartEnabled(s.runValue) {
		t.Error("still registered")
	}
	for _, p := range []string{s.shortcut, s.dir} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
	if err := s.remove(); err != nil {
		t.Errorf("removing twice: %v", err)
	}
}

// An install turned off in Start with Windows stays off through an update.
func TestSetupUpdateKeepsAutostartOff(t *testing.T) {
	s := testSetup(t)
	from := filepath.Join(t.TempDir(), "btproxy.exe")
	os.WriteFile(from, []byte("x"), 0o755)
	if err := s.install(from, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	setAutostart(s.runValue, false, "")
	if err := s.install(from, "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if autostartEnabled(s.runValue) || s.version() != "1.1.0" {
		t.Errorf("autostart %v, version %q", autostartEnabled(s.runValue), s.version())
	}
}

// A first install that fails leaves nothing behind.
func TestSetupInstallFails(t *testing.T) {
	s := testSetup(t)
	s.shortcut = filepath.Join(t.TempDir(), "missing", "folder", "btproxy.lnk")
	from := filepath.Join(t.TempDir(), "btproxy.exe")
	os.WriteFile(from, []byte("x"), 0o755)
	if err := s.install(from, "1.0.0"); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(s.dir); err == nil || s.version() != "" || autostartEnabled(s.runValue) {
		t.Error("left something behind")
	}
}

// An uninstall entry whose program is gone does not count as installed.
func TestSetupProgramGone(t *testing.T) {
	s := testSetup(t)
	from := filepath.Join(t.TempDir(), "btproxy.exe")
	os.WriteFile(from, []byte("x"), 0o755)
	if err := s.install(from, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	os.Remove(s.exe())
	if v := s.version(); v != "" {
		t.Errorf("version %q", v)
	}
}

// Another program's Start with Windows entry is not removed.
func TestSetupRemoveKeepsOtherAutostart(t *testing.T) {
	s := testSetup(t)
	if err := setAutostart(s.runValue, true, `"C:\elsewhere\btproxy.exe"`); err != nil {
		t.Fatal(err)
	}
	if err := s.remove(); err != nil {
		t.Fatal(err)
	}
	if !autostartEnabled(s.runValue) {
		t.Error("removed another copy's autostart")
	}
}

func utf16LE(s string) []byte {
	var b []byte
	for _, u := range utf16.Encode([]rune(s)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return b
}

func TestUserSetup(t *testing.T) {
	s := userSetup()
	if !strings.HasSuffix(s.exe(), `\Programs\btproxy\btproxy.exe`) || !strings.HasSuffix(s.shortcut, `\Programs\btproxy.lnk`) {
		t.Errorf("%+v", s)
	}
}

// A child started with this set is the installed copy, uninstalling itself (TestSetupRemoveRunning).
func init() {
	v := os.Getenv("BTPROXY_TEST_REMOVE")
	if v == "" {
		return
	}
	p := strings.Split(v, "|")
	if err := (setup{dir: p[0], shortcut: p[1], uninstallKey: p[2], runValue: p[3]}).removeRunning(); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}

// The installed copy removes itself while it runs, and what it moved to the temporary folder goes too.
func TestSetupRemoveRunning(t *testing.T) {
	s := testSetup(t)
	if err := s.install(os.Args[0], "1.0.0"); err != nil {
		t.Fatal(err)
	}
	temp := filepath.Join(t.TempDir(), "with space & more")
	if err := os.Mkdir(temp, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(s.exe())
	cmd.Env = append(os.Environ(), "TEMP="+temp, "TMP="+temp,
		"BTPROXY_TEST_REMOVE="+strings.Join([]string{s.dir, s.shortcut, s.uninstallKey, s.runValue}, "|"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := os.Stat(s.dir); err == nil || s.version() != "" {
		t.Error("still installed")
	}
	waitFor(t, "the moved executable to go", func() bool {
		left, _ := os.ReadDir(temp)
		return len(left) == 0
	})
}

// A running installed copy is closed, so that its executable can be replaced; another copy is left alone.
func TestCloseRunning(t *testing.T) {
	s := testSetup(t)
	if err := s.install(os.Args[0], "1.0.0"); err != nil {
		t.Fatal(err)
	}
	start := func(exe, port string) *exec.Cmd {
		cmd := exec.Command(exe, append(testChildArgs, "-tray=true", "-backend", "fake", "-mdns=false", "-listen", port,
			"-log-file", filepath.Join(t.TempDir(), "log"))...)
		cmd.Env = append(os.Environ(), "BTPROXY_RUN_MAIN=1")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		return cmd
	}
	if serviceInstalled() {
		t.Skip("the btproxy service is installed: its tray would be the one that starts")
	}
	other, installed := start(os.Args[0], "127.0.0.1:16061"), start(s.exe(), "127.0.0.1:16062")
	waitFor(t, "both tray windows", func() bool {
		return hasTray(uint32(other.Process.Pid)) && hasTray(uint32(installed.Process.Pid))
	})
	if err := closeRunning(s.exe()); err != nil {
		t.Fatal(err)
	}
	if processPath(uint32(installed.Process.Pid)) != "" {
		t.Error("the installed copy still runs")
	}
	if processPath(uint32(other.Process.Pid)) == "" {
		t.Error("the other copy was closed")
	}
	if err := s.install(os.Args[0], "1.1.0"); err != nil {
		t.Error("replacing it:", err)
	}
}

func hasTray(pid uint32) bool {
	class := windows.StringToUTF16Ptr("btproxyTray")
	for wnd := uintptr(0); ; {
		if wnd, _, _ = pFindWindowEx.Call(0, wnd, uintptr(unsafe.Pointer(class)), 0); wnd == 0 {
			return false
		}
		var p uint32
		pGetWindowThreadProcessID.Call(wnd, uintptr(unsafe.Pointer(&p)))
		if p == pid {
			return true
		}
	}
}
