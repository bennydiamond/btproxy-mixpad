package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// btproxy runs as a Windows service when the service control manager starts it: `btproxy -service install`
// registers it. The service runs as LocalSystem in session 0, with no tray, its settings and log in
// %ProgramData%\btproxy, and the settings page off unless -ui and -ui-password are given.

const serviceName = "btproxy"

// Power events (WM_POWERBROADCAST), which x/sys/windows does not name.
const (
	pbtSuspend         = 0x4
	pbtResumeAutomatic = 0x12
)

// inService tells whether the service control manager started this process. It is set before the other
// package variables, whose defaults depend on it.
var inService = func() bool {
	ok, err := svc.IsWindowsService()
	return err == nil && ok
}()

// serviceStop carries a.stop's restart flag to the service handler, which reports the service stopped.
var serviceStop = make(chan bool, 1)

// serviceMain handles -service, or runs the proxy as a service when the service control manager started it.
// It returns false when neither applies and main should run the proxy itself.
func serviceMain(a *app) bool {
	switch cmd := a.str("service"); {
	case cmd != "":
		msg, err := serviceCommand(cmd, a)
		if err != nil {
			msg = "btproxy -service " + cmd + ": " + err.Error()
		}
		// The release build has no console: started from a prompt, its output goes nowhere.
		if stdHandleOK(windows.STD_OUTPUT_HANDLE) {
			fmt.Println(msg)
		} else {
			messageBox(msg, err != nil)
		}
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case !inService:
		return false
	}
	go a.run()
	err := svc.Run(serviceName, &service{a: a})
	if err != nil {
		a.log.Error("service", "err", err)
		os.Exit(1)
	}
	return true
}

// service is the handler the service control manager talks to.
type service struct{ a *app }

// Execute reports the service running and turns Stop and Shutdown into a.stop. a.stop ends with serviceExit,
// which sends here whether to restart: the service then stops with exit code 1, which the recovery actions
// that install sets take as a failure, so the service control manager starts it again.
func (s *service) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPowerEvent
	status <- svc.Status{State: svc.Running, Accepts: accepts}
	for {
		select {
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 10000}
				reason := "service stop"
				if c.Cmd == svc.Shutdown {
					reason = "system shutdown"
				}
				go s.a.stop(reason, false)
			case svc.PowerEvent:
				switch c.EventType {
				case pbtSuspend:
					s.a.log.Info("system suspending")
				case pbtResumeAutomatic:
					s.a.log.Info("system resumed")
				}
			}
		case restart := <-serviceStop:
			if restart {
				return true, 1
			}
			return false, 0
		}
	}
}

// serviceExit hands the end of a.stop to the service handler and waits for the process to exit, when running
// as a service; otherwise it returns at once.
func serviceExit(restart bool) {
	if !inService {
		return
	}
	serviceStop <- restart
	select {} // svc.Run returns once the stop is reported, and serviceMain's caller exits
}

// serviceCommand installs or uninstalls the service. install passes the other command-line flags on to the
// service, with -config pointing into %ProgramData%\btproxy unless one is given.
func serviceCommand(cmd string, a *app) (string, error) {
	switch cmd {
	case "install":
		return installService(serviceArgs(a, filepath.Join(serviceDataDir(), "config.json")))
	case "uninstall":
		return uninstallService()
	}
	return "", fmt.Errorf("unknown command %q: install or uninstall", cmd)
}

// serviceArgs is the service's command line: the flags given on this command line except -service, in the
// settings table's order, with -config added when absent. Values from a settings file stay in that file.
func serviceArgs(a *app, config string) []string {
	var out []string
	if !a.cmdline["config"] {
		out = append(out, "-config", config)
	}
	for _, st := range a.table {
		if st.here() && a.cmdline[st.name] && st.name != "service" {
			out = append(out, "-"+st.name+"="+a.flagValue(st.name))
		}
	}
	return out
}

// installService registers the service: started automatically, delayed, after the Bluetooth service, as
// LocalSystem, restarted when it fails or asks for a restart. A firewall rule lets the API and mDNS in.
func installService(args []string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	m, err := mgr.Connect()
	if err != nil {
		return "", elevated(err)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(serviceName); err == nil {
		s.Close()
		return "", errors.New("the service exists already: -service uninstall first")
	}
	if err := os.MkdirAll(serviceDataDir(), 0o755); err != nil {
		return "", err
	}
	if err := protectDir(serviceDataDir()); err != nil {
		return "", fmt.Errorf("protect %s: %w", serviceDataDir(), err)
	}
	s, err := m.CreateService(serviceName, exe, mgr.Config{
		DisplayName:      "btproxy Bluetooth proxy",
		Description:      "ESPHome-compatible Bluetooth proxy for Home Assistant.",
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: true,
		Dependencies:     []string{"bthserv"},
	}, args...)
	if err != nil {
		return "", elevated(err)
	}
	defer s.Close()
	// A restart from the settings page or Home Assistant counts as a failure too, so the delays stay short; the
	// count goes back to the first after an hour without one.
	recovery := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 2 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second}, // and for every failure after
	}
	if err := s.SetRecoveryActions(recovery, uint32(time.Hour.Seconds())); err != nil {
		return "", err
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return "", err
	}
	msg := "Installed and started the btproxy service. Settings: " + filepath.Join(serviceDataDir(), "config.json")
	if err := firewallRule(exe, true); err != nil {
		msg += "\nNo firewall rule (" + err.Error() + "): allow TCP 6053 and UDP 5353 in by hand."
	}
	if err := s.Start(); err != nil {
		return "", fmt.Errorf("installed, but did not start: %w", err)
	}
	return msg, nil
}

// uninstallService stops and removes the service and the firewall rule. The settings and log stay.
func uninstallService() (string, error) {
	m, err := mgr.Connect()
	if err != nil {
		return "", elevated(err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return "", elevated(err)
	}
	defer s.Close()
	if st, err := s.Control(svc.Stop); err == nil {
		for deadline := time.Now().Add(20 * time.Second); st.State != svc.Stopped && time.Now().Before(deadline); {
			time.Sleep(300 * time.Millisecond)
			if st, err = s.Query(); err != nil {
				break
			}
		}
	}
	cfg, cfgErr := s.Config()
	if err := s.Delete(); err != nil {
		return "", err
	}
	if cfgErr == nil {
		firewallRule(servicePath(cfg.BinaryPathName), false)
	}
	return "Removed the btproxy service. Its settings and log stay in " + serviceDataDir(), nil
}

// servicePath is the executable in a service's command line: quoted, as CreateService writes it, or up to the
// first space.
func servicePath(cmdline string) string {
	if rest, ok := strings.CutPrefix(cmdline, `"`); ok {
		path, _, _ := strings.Cut(rest, `"`)
		return path
	}
	path, _, _ := strings.Cut(cmdline, " ")
	return path
}

// elevated explains an access denied error: managing services takes an elevated prompt.
func elevated(err error) error {
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("%w: run it from an elevated (administrator) prompt", err)
	}
	return err
}

// firewallRule adds or deletes the inbound rule for exe, named btproxy.
func firewallRule(exe string, add bool) error {
	args := []string{"advfirewall", "firewall", "delete", "rule", "name=btproxy", "program=" + exe}
	if add {
		firewallRule(exe, false) // no duplicates from an earlier install
		args = []string{"advfirewall", "firewall", "add", "rule", "name=btproxy", "dir=in", "action=allow",
			"program=" + exe, "enable=yes"}
	}
	out, err := exec.Command("netsh", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// serviceDataDir is %ProgramData%\btproxy, where the service keeps its settings and log.
func serviceDataDir() string {
	d := os.Getenv("ProgramData")
	if d == "" {
		d = `C:\ProgramData`
	}
	return filepath.Join(d, "btproxy")
}

// protectDir limits a directory and what is created in it to SYSTEM and administrators: the settings file
// can hold the API key.
func protectDir(path string) error {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
