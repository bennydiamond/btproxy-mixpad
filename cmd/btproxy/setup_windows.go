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

// registered tells whether btproxy is in Installed apps, even with its program gone.
func (s setup) registered() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, s.uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

// install copies the executable from and registers the copy, or replaces the installed one. One that is in place
// already is only registered. An update leaves Start with Windows as the user has it. A first install that fails
// is taken back.
func (s setup) install(from, version string) (err error) {
	first := s.version() == ""
	inPlace := sameFile(from, s.exe())
	if first {
		defer func() {
			if err == nil {
				return
			}
			s.removeWith(func() error {
				if inPlace {
					return nil // the user's own file
				}
				return os.Remove(s.exe())
			})
		}()
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	if !inPlace {
		if err := replaceFile(s.exe(), b, 15*time.Second); err != nil {
			return err
		}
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
	return s.removeWith(func() error { return os.Remove(s.exe()) })
}

// removeWith is remove with another way to delete the program. The program goes last, and only once the rest has:
// the Installed apps entry needs it to try again.
func (s setup) removeWith(deleteExe func() error) error {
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
	gone(os.Remove(s.icon()))
	if len(errs) == 0 {
		gone(deleteExe())
	}
	if len(errs) == 0 {
		os.Remove(s.dir)
		gone(registry.DeleteKey(registry.CURRENT_USER, s.uninstallKey))
	}
	return errors.Join(errs...)
}

// sameFile tells whether two paths name the same file, by whatever links.
func sameFile(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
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
		var wasRunning bool
		if err == nil {
			wasRunning, err = s.upgrade(exe)
		}
		if err == nil && wasRunning {
			err = startExe(s.exe())
		}
		setupDone("btproxy "+version+" is installed in "+s.dir+".", err)
	case "uninstall":
		uninstall(s, a.configPath)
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
	facts := startFacts{own: version, installed: s.version(), inPlace: sameFile(exe, s.exe()),
		// The executable Windows starts at logon is run without flags too, with nobody there to answer.
		interactive: a.boolean("tray") && len(os.Args) == 1 && os.Getenv(envWaitPID) == "" &&
			!strings.EqualFold(autostartTarget(s.runValue), exe)}
	if _, err := os.Stat(a.configPath); errors.Is(err, os.ErrNotExist) {
		facts.firstRun = !autostartEnabled(s.runValue)
	}
	switch decideStart(facts) {
	case startAsk:
		switch ask("Install btproxy?\n\nThis copies btproxy to your Programs folder and starts it when you sign in. You don't " +
			"need administrator rights.\n\nIf you choose No, btproxy runs without installing. You can install it later " +
			"from the tray icon.") {
		case idYes:
		case idNo:
			if err := saveConfig(a.configPath, map[string]string{}); err != nil { // so that it is not asked again
				a.log.Warn("settings file", "path", a.configPath, "err", err)
			}
			return
		default: // nobody is there
			return
		}
	case startUpdate:
		if ask("Update btproxy from "+facts.installed+" to "+version+"?\n\nbtproxy will restart and Home Assistant will reconnect.") != idYes {
			if len(running(s.exe())) > 0 {
				os.Exit(0)
			}
			startInstalledCopy(a, s)
		}
	case startInstalled:
		startInstalledCopy(a, s)
	default:
		return
	}
	if _, err = s.upgrade(exe); err == nil {
		err = startExe(s.exe())
	}
	if err != nil {
		a.log.Error("install", "err", err)
		messageBox("Could not install btproxy.\n\n"+err.Error(), true)
		os.Exit(1)
	}
	os.Exit(0)
}

// startInstalledCopy starts the installed btproxy in place of this one. It does not return.
func startInstalledCopy(a *app, s setup) {
	if err := startExe(s.exe()); err != nil {
		a.log.Error("start the installed btproxy", "err", err)
		messageBox("Could not start "+s.exe()+".\n\n"+err.Error(), true)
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

// upgrade installs the executable from, closing the installed btproxy first if it runs, and tells whether it did.
// If installing then fails, the old copy is started again.
func (s setup) upgrade(from string) (wasRunning bool, err error) {
	n, err := closeRunning(s.exe())
	if err == nil {
		err = s.install(from, version)
	}
	if err != nil && n > 0 {
		startExe(s.exe())
	}
	return n > 0, err
}

// installFromTray is the tray menu's Install...: the installed copy takes over from this btproxy.
func installFromTray(a *app) {
	if !askYesNo("Install btproxy?\n\nThis copies btproxy to your Programs folder and starts it when you sign in. " +
		"btproxy will restart.") {
		return
	}
	s := userSetup()
	exe, err := os.Executable()
	if err == nil {
		_, err = s.upgrade(exe)
	}
	if err == nil {
		err = startExe(s.exe())
	}
	if err != nil {
		a.log.Error("install", "err", err)
		messageBox("Could not install btproxy.\n\n"+err.Error(), true)
		return
	}
	a.stop("the installed copy takes over", false)
}

// canInstall tells whether the tray offers Install...: not for one that is installed, nor for one started with
// flags, which the installed copy would not have.
func canInstall() bool { return len(os.Args) == 1 && userSetup().version() == "" }

// uninstall is what Installed apps runs, from the installed copy. It does not return. The service's settings go
// to config, this user's settings file.
func uninstall(s setup, config string) {
	if !s.registered() {
		setupDone("", errors.New("btproxy is not installed"))
	}
	question := "Uninstall btproxy?\n\nYour settings and logs will stay on this PC."
	service := serviceInstalled()
	if service {
		question = "Uninstall btproxy and its Windows service?\n\nWindows will ask for administrator rights. Your settings and " +
			"logs will stay on this PC."
	}
	if !askYesNo(question) {
		os.Exit(0)
	}
	if service {
		sid, err := currentUserSID()
		if err != nil {
			setupDone("", fmt.Errorf("could not remove the Windows service: %w", err))
		}
		if err := runElevated(elevatedServiceArgs("uninstall", sid, config)); errors.Is(err, errCancelled) {
			os.Exit(0)
		} else if err != nil {
			setupDone("", fmt.Errorf("could not remove the Windows service: %w", err))
		}
	}
	_, err := closeRunning(s.exe())
	if err == nil {
		err = s.removeRunning()
	}
	setupDone("btproxy is uninstalled. Your settings and logs are still in "+dataDir()+".", err)
}

// removeRunning is remove for the copy that runs this: a running executable cannot be deleted, but it can be
// moved, so it goes next to its folder, on the same drive, and a shell deletes it there once this process has
// exited.
func (s setup) removeRunning() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if !sameFile(self, s.exe()) {
		return s.remove()
	}
	moved := filepath.Join(filepath.Dir(s.dir), "btproxy-uninstalled-"+strconv.Itoa(os.Getpid())+".exe")
	if err := s.removeWith(func() error { return os.Rename(s.exe(), moved) }); err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil // only the moved file is left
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
	p, err := os.StartProcess(exe, []string{exe}, &os.ProcAttr{
		Env: append(os.Environ(), envWaitPID+"="+strconv.Itoa(os.Getpid())), Dir: filepath.Dir(exe),
		// As in restartSelf: without them the copy would log to NUL in place of its log file.
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
	})
	if err != nil {
		return err
	}
	return p.Release()
}

const (
	mbYesNo = 0x4
	idYes   = 6
	idNo    = 7
)

// askTimeout is how long a question at start waits: a btproxy that a shortcut or a task starts at logon must not
// wait for someone to come.
const askTimeout = time.Minute

var pMessageBoxTimeout = user32.NewProc("MessageBoxTimeoutW")

// ask asks a Yes/No question, and gives up after askTimeout. MessageBoxTimeout is not documented, but has been there
// since Windows XP.
func ask(question string) int {
	r, _, _ := pMessageBoxTimeout.Call(0, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(noNUL(question)))),
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("btproxy"))),
		mbYesNo|windows.MB_ICONQUESTION|windows.MB_SETFOREGROUND, 0, uintptr(askTimeout/time.Millisecond))
	return int(r)
}

// askYesNo asks someone who is there: it waits for the answer.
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
	errInstalledRunning       = errors.New("btproxy is still running. Close it and try again.")
)

// closeTimeout is how long closeRunning waits for a copy to show its tray window, and then to exit.
var closeTimeout = 20 * time.Second

// closeRunning asks every btproxy that runs from exe, other than this one, to quit, waits for them and returns how
// many there were. One without a tray window, which cannot be asked, is an error.
func closeRunning(exe string) (int, error) {
	n := 0
	for _, pid := range running(exe) {
		wnd := trayWindow(pid)
		// One that is just starting has no window yet.
		for deadline := time.Now().Add(closeTimeout); wnd == 0 && processPath(pid) != ""; wnd = trayWindow(pid) {
			if time.Now().After(deadline) {
				return n, errInstalledRunning
			}
			time.Sleep(200 * time.Millisecond)
		}
		if wnd != 0 {
			pPostMessage.Call(wnd, wmQuitForSetup, 0, 0)
		}
		waitExit(pid, closeTimeout)
		if processPath(pid) != "" {
			return n, errInstalledRunning
		}
		n++
	}
	return n, nil
}

// running lists the processes, other than this one, that run from exe.
func running(exe string) (pids []uint32) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{}
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == uint32(os.Getpid()) || !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), filepath.Base(exe)) {
			continue
		}
		if p := processPath(e.ProcessID); p != "" && sameFile(p, exe) {
			pids = append(pids, e.ProcessID)
		}
	}
	return pids
}

// trayWindow is the process's tray window, 0 if it has none.
func trayWindow(pid uint32) uintptr {
	class := windows.StringToUTF16Ptr("btproxyTray")
	for wnd := uintptr(0); ; {
		if wnd, _, _ = pFindWindowEx.Call(0, wnd, uintptr(unsafe.Pointer(class)), 0); wnd == 0 {
			return 0
		}
		var p uint32
		pGetWindowThreadProcessID.Call(wnd, uintptr(unsafe.Pointer(&p)))
		if p == pid {
			return wnd
		}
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
	const setIconLocation = 17
	for _, c := range []struct {
		method int
		text   string
	}{{20, target}, {9, filepath.Dir(target)}, {setIconLocation, icon}, {7, "Bluetooth proxy for Home Assistant"}} {
		// IShellLinkW: SetPath, SetWorkingDirectory, SetIconLocation, SetDescription. Only SetIconLocation takes
		// a second argument, the icon's index.
		text := windows.StringToUTF16Ptr(c.text)
		args := []uintptr{uintptr(unsafe.Pointer(text))}
		if c.method == setIconLocation {
			args = append(args, 0)
		}
		err := link.call(c.method, args...)
		runtime.KeepAlive(text)
		if err != nil {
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

// call calls the method at index in the interface's table, one that returns an HRESULT. The pragma keeps what the
// arguments point to alive and in place, as it does for a system call.
//
//go:uintptrescapes
func (o *comObject) call(index int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.vtbl[index], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(r) < 0 {
		return syscall.Errno(uint32(r))
	}
	return nil
}

func (o *comObject) release() { syscall.SyscallN(o.vtbl[2], uintptr(unsafe.Pointer(o))) }
