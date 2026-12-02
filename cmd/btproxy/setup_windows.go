package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/yuzi-co/btproxy/internal/update"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// btproxy installs itself for the current user, with no administrator rights: a copy in the user's Programs
// folder, a Start menu shortcut, an entry in Installed apps and Start with Windows. It offers to on the first
// start from Explorer, and to update the installed copy when a newer btproxy.exe is started. The Windows service
// is separate (service_windows.go): its copy, which runs as SYSTEM, must be where only administrators write.

// setup is where an install goes; the tests use folders and registry names of their own.
type setup struct {
	dir          string // the program's folder
	shortcut     string // the Start menu shortcut
	uninstallKey string // the Installed apps entry, under HKCU
	runValue     string // the Start with Windows value
}

func userSetup() setup {
	programs := knownFolder(windows.FOLDERID_UserProgramFiles, filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs"))
	menu := knownFolder(windows.FOLDERID_Programs, filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`))
	return setup{dir: filepath.Join(programs, "btproxy"), shortcut: filepath.Join(menu, "btproxy.lnk"),
		uninstallKey: `Software\Microsoft\Windows\CurrentVersion\Uninstall\btproxy`, runValue: autostartValue}
}

func (s setup) exe() string  { return filepath.Join(s.dir, "btproxy.exe") }
func (s setup) icon() string { return filepath.Join(s.dir, "btproxy.ico") }

// version is the installed version, "" when btproxy is not installed.
func (s setup) version() string {
	if _, err := os.Stat(s.exe()); err != nil {
		return ""
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, s.uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue("DisplayVersion")
	return v
}

// install copies the executable from and registers the copy, or replaces the installed one. An update leaves
// Start with Windows as the user has it. A first install that fails is taken back.
func (s setup) install(from, version string) (err error) {
	first := s.version() == ""
	if first {
		defer func() {
			if err != nil {
				s.remove()
			}
		}()
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	if err := replaceFile(s.exe(), b, 15*time.Second); err != nil {
		return err
	}
	if err := os.WriteFile(s.icon(), iconData, 0o644); err != nil {
		return err
	}
	if err := createShortcut(s.shortcut, s.exe(), s.icon()); err != nil {
		return fmt.Errorf("Start menu shortcut: %w", err)
	}
	if err := s.register(version, len(b)); err != nil {
		return fmt.Errorf("Installed apps entry: %w", err)
	}
	if first {
		return setAutostart(s.runValue, true, `"`+s.exe()+`"`)
	}
	return nil
}

func (s setup) register(version string, size int) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, s.uninstallKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for name, v := range map[string]string{
		"DisplayName": "btproxy", "DisplayVersion": version, "Publisher": "yuzi-co",
		"DisplayIcon": s.icon(), "InstallLocation": s.dir, "URLInfoAbout": "https://github.com/yuzi-co/btproxy",
		"UninstallString": `"` + s.exe() + `" -setup uninstall`,
	} {
		if err := k.SetStringValue(name, v); err != nil {
			return err
		}
	}
	for name, v := range map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": uint32(size / 1024)} {
		if err := k.SetDWordValue(name, v); err != nil {
			return err
		}
	}
	return nil
}

// remove takes back what install did; what is already gone is no error. Start with Windows goes only if it
// starts the installed copy. The folder goes only if nothing else is in it.
func (s setup) remove() error {
	var errs []error
	gone := func(err error) {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if strings.EqualFold(autostartTarget(s.runValue), s.exe()) {
		gone(setAutostart(s.runValue, false, ""))
	}
	gone(os.Remove(s.shortcut))
	gone(os.Remove(s.exe()))
	gone(os.Remove(s.icon()))
	os.Remove(s.dir)
	if len(errs) == 0 { // else the entry stays, to try again
		gone(registry.DeleteKey(registry.CURRENT_USER, s.uninstallKey))
	}
	return errors.Join(errs...)
}

// autostartTarget is the program the Start with Windows value runs, "" without one.
func autostartTarget(value string) string {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue(value)
	return strings.Trim(v, `"`)
}

// replaceFile writes b to path by way of a temporary file, so that the old one stays whole if it fails. It
// tries for a while: a btproxy that was just stopped may still hold its executable.
func replaceFile(path string, b []byte, timeout time.Duration) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	for deadline := time.Now().Add(timeout); ; time.Sleep(500 * time.Millisecond) {
		err := os.Rename(tmp, path)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			os.Remove(tmp)
			return err
		}
	}
}

// startAction is what a start does before the proxy runs.
type startAction int

const (
	startRun       startAction = iota // the proxy, from where it is
	startAsk                          // ask whether to install
	startUpdate                       // ask whether to update the installed copy
	startInstalled                    // start the installed copy instead
)

type startFacts struct {
	interactive bool   // started from Explorer: a tray, no flags, not a restart or a logon
	firstRun    bool   // no settings file, and not started with Windows
	inPlace     bool   // this is the installed copy
	installed   string // the installed version, "" for none
	own         string // this version
}

// decideStart never asks where nobody may be there to answer: with flags, or for a btproxy that was set up
// before, such as one Windows starts at logon. A development build neither installs nor updates by itself.
func decideStart(f startFacts) startAction {
	switch {
	case !f.interactive || f.inPlace || f.own == "dev":
		return startRun
	case f.installed == "" && f.firstRun:
		return startAsk
	case f.installed == "":
		return startRun
	case f.installed == "dev" || update.Compare(f.own, f.installed) > 0:
		return startUpdate
	}
	return startInstalled
}

// setupMain handles -setup, and the install and update questions of a start from Explorer. It returns when this
// process should go on to run the proxy.
func setupMain(a *app) {
	s := userSetup()
	switch cmd := a.str("setup"); cmd {
	case "":
	case "install":
		exe, err := os.Executable()
		if err == nil {
			err = s.upgrade(exe)
		}
		setupDone("Installed btproxy "+version+" in "+s.dir+".", err)
	case "uninstall":
		uninstall(s)
	default:
		setupDone("", fmt.Errorf("unknown command %q: install or uninstall", cmd))
	}
	if inService {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	facts := startFacts{own: version, installed: s.version(), inPlace: strings.EqualFold(exe, s.exe()),
		// The executable Windows starts at logon is run without flags too, with nobody there to answer.
		interactive: a.boolean("tray") && len(os.Args) == 1 && os.Getenv(envWaitPID) == "" &&
			!strings.EqualFold(autostartTarget(s.runValue), exe)}
	if _, err := os.Stat(a.configPath); errors.Is(err, os.ErrNotExist) {
		facts.firstRun = !autostartEnabled(s.runValue)
	}
	switch decideStart(facts) {
	case startAsk:
		if !askYesNo("Install btproxy?\n\nCopies it to your Programs folder, adds it to the Start menu and Installed " +
			"apps, and starts it with Windows. No administrator rights are needed.\n\nNo runs it from here; Install... " +
			"in its tray menu does it later.") {
			if err := saveConfig(a.configPath, map[string]string{}); err != nil { // so that it is not asked again
				a.log.Warn("settings file", "path", a.configPath, "err", err)
			}
			return
		}
	case startUpdate:
		if !askYesNo("Update btproxy from " + facts.installed + " to " + version + "?\n\nThe installed btproxy is closed, " +
			"replaced and started again.") {
			os.Exit(0)
		}
	case startInstalled:
		if err := startExe(s.exe()); err != nil {
			a.log.Error("start the installed btproxy", "err", err)
			messageBox("Start "+s.exe()+": "+err.Error(), true)
			os.Exit(1)
		}
		os.Exit(0)
	default:
		return
	}
	if err = s.upgrade(exe); err == nil {
		err = startExe(s.exe())
	}
	if err != nil {
		a.log.Error("install", "err", err)
		messageBox("Install btproxy: "+err.Error(), true)
		os.Exit(1)
	}
	os.Exit(0)
}

// setupDone reports the outcome of -setup and exits.
func setupDone(msg string, err error) {
	if err != nil {
		msg = "btproxy -setup: " + err.Error()
	}
	if stdHandleOK(windows.STD_OUTPUT_HANDLE) {
		fmt.Println(msg)
	} else {
		messageBox(msg, err != nil)
	}
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// upgrade installs the executable from, closing the installed btproxy first if it runs.
func (s setup) upgrade(from string) error {
	if strings.EqualFold(from, s.exe()) {
		return errors.New("this is the installed copy")
	}
	if err := closeRunning(s.exe()); err != nil {
		return err
	}
	return s.install(from, version)
}

// installFromTray is the tray menu's Install...: the installed copy takes over from this btproxy.
func installFromTray(a *app) {
	if !askYesNo("Install btproxy?\n\nCopies it to your Programs folder, adds it to the Start menu and Installed apps, " +
		"and starts it with Windows. The installed copy then takes over.") {
		return
	}
	s := userSetup()
	exe, err := os.Executable()
	if err == nil {
		err = s.upgrade(exe)
	}
	if err == nil {
		err = startExe(s.exe())
	}
	if err != nil {
		a.log.Error("install", "err", err)
		messageBox("Install btproxy: "+err.Error(), true)
		return
	}
	a.stop("the installed copy takes over", false)
}

// canInstall tells whether the tray offers Install...: not for one that is installed, nor for one started with
// flags, which the installed copy would not have.
func canInstall() bool { return len(os.Args) == 1 && userSetup().version() == "" }

// uninstall is what Installed apps runs, from the installed copy. It does not return.
func uninstall(s setup) {
	if s.version() == "" {
		setupDone("", errors.New("btproxy is not installed"))
	}
	question := "Uninstall btproxy?\n\nSettings and logs stay."
	service := serviceInstalled()
	if service {
		question = "Uninstall btproxy and its Windows service?\n\nWindows asks for administrator rights to remove the " +
			"service. Settings and logs stay."
	}
	if !askYesNo(question) {
		os.Exit(0)
	}
	if service {
		if err := runElevated([]string{"-service", "uninstall"}); errors.Is(err, errCancelled) {
			os.Exit(0)
		} else if err != nil {
			os.Exit(1) // its own message box said why
		}
	}
	err := closeRunning(s.exe())
	if err == nil {
		err = s.removeRunning()
	}
	setupDone("Uninstalled btproxy. Its settings and log stay in "+dataDir()+".", err)
}

// removeRunning is remove for the copy that runs this: a running executable cannot be deleted, but it can be
// moved, so it goes to the temporary folder and a shell deletes it there once this process has exited.
func (s setup) removeRunning() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if !strings.EqualFold(self, s.exe()) {
		return s.remove()
	}
	moved := filepath.Join(os.TempDir(), "btproxy-uninstalled-"+strconv.Itoa(os.Getpid())+".exe")
	if err := os.Rename(self, moved); err != nil {
		return err
	}
	if err := s.remove(); err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil // only the file in the temporary folder is left
	}
	// The path comes by way of the environment, where cmd does not take anything in it as syntax.
	cmd := exec.Command(filepath.Join(system, "cmd.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CmdLine: `cmd.exe /d /c "for /l %i in (1,1,30) do ` +
		`@if exist "%BTPROXY_DELETE%" (ping -n 2 127.0.0.1 >nul & del /f /q "%BTPROXY_DELETE%" 2>nul)"`}
	cmd.Env = append(os.Environ(), "BTPROXY_DELETE="+moved)
	cmd.Dir = system
	cmd.Start()
	return nil
}

// startExe starts a btproxy that waits for this one to exit before it takes the port.
func startExe(exe string) error {
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), envWaitPID+"="+strconv.Itoa(os.Getpid()))
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

const (
	mbYesNo = 0x4
	idYes   = 6
)

func askYesNo(question string) bool {
	r, _ := windows.MessageBox(0, windows.StringToUTF16Ptr(noNUL(question)), windows.StringToUTF16Ptr("btproxy"),
		mbYesNo|windows.MB_ICONQUESTION|windows.MB_SETFOREGROUND)
	return r == idYes
}

var (
	pFindWindowEx             = user32.NewProc("FindWindowExW")
	pGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	ole32                     = windows.NewLazySystemDLL("ole32.dll")
	pCoCreateInstance         = ole32.NewProc("CoCreateInstance")
	clsidShellLink            = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLinkW             = windows.GUID{Data1: 0x000214f9, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile            = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	errInstalledRunning       = errors.New("the installed btproxy is still running: quit it and try again")
)

// closeRunning asks every btproxy with a tray icon that runs from exe, other than this one, to quit, and waits
// for them.
func closeRunning(exe string) error {
	class := windows.StringToUTF16Ptr("btproxyTray")
	var wnd uintptr
	for {
		wnd, _, _ = pFindWindowEx.Call(0, wnd, uintptr(unsafe.Pointer(class)), 0)
		if wnd == 0 {
			return nil
		}
		var pid uint32
		pGetWindowThreadProcessID.Call(wnd, uintptr(unsafe.Pointer(&pid)))
		if pid == uint32(os.Getpid()) || !strings.EqualFold(processPath(pid), exe) {
			continue
		}
		pPostMessage.Call(wnd, wmQuitForSetup, 0, 0)
		waitExit(pid, 20*time.Second)
		if processPath(pid) != "" {
			return errInstalledRunning
		}
		wnd = 0 // it is gone, and with it the place in the list
	}
}

// processPath is a running process's executable, "" if it has exited or may not be queried.
func processPath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	const stillActive = 259
	var code uint32
	if windows.GetExitCodeProcess(h, &code) == nil && code != stillActive {
		return ""
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// createShortcut writes a shortcut to target with the shell's IShellLink.
func createShortcut(path, target, icon string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil || err == syscall.Errno(1) {
		defer windows.CoUninitialize() // S_OK, or S_FALSE: initialized before
	}
	var link *comObject
	const clsctxInprocServer = 1
	if r, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidShellLinkW)), uintptr(unsafe.Pointer(&link))); int32(r) < 0 {
		return syscall.Errno(r)
	}
	defer link.release()
	for _, c := range []struct {
		method int
		text   string
	}{{20, target}, {9, filepath.Dir(target)}, {17, icon}, {7, "Bluetooth proxy for Home Assistant"}} {
		// IShellLinkW: SetPath, SetWorkingDirectory, SetIconLocation (with the icon's index), SetDescription.
		if err := link.call(c.method, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(c.text))), 0); err != nil {
			return err
		}
	}
	var file *comObject
	if err := link.call(0, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&file))); err != nil {
		return err
	}
	defer file.release()
	return file.call(6, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(path))), 1) // IPersistFile.Save
}

// comObject is a COM interface pointer.
type comObject struct{ vtbl *[32]uintptr }

// call calls the method at index in the interface's table, one that returns an HRESULT.
func (o *comObject) call(index int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.vtbl[index], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(r) < 0 {
		return syscall.Errno(uint32(r))
	}
	return nil
}

func (o *comObject) release() { syscall.SyscallN(o.vtbl[2], uintptr(unsafe.Pointer(o))) }
