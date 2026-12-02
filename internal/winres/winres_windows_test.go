package winres

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Go linker takes the object file, and Windows finds the version in the executable.
func TestVersionInExecutable(t *testing.T) {
	dir := t.TempDir()
	for name, b := range map[string]string{"go.mod": "module x\n\ngo 1.27\n", "main.go": "package main\n\nfunc main() {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Syso("0.10.0-rc1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), b, 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "x.exe")
	cmd := exec.Command("go", "build", "-o", exe, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := exec.Command(exe).Run(); err != nil {
		t.Errorf("the executable does not run: %v", err)
	}
	n, err := windows.GetFileVersionInfoSize(exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	info := make([]byte, n)
	if err := windows.GetFileVersionInfo(exe, 0, n, unsafe.Pointer(&info[0])); err != nil {
		t.Fatal(err)
	}
	query := func(key string) (unsafe.Pointer, uint32) {
		var p unsafe.Pointer
		var size uint32
		if err := windows.VerQueryValue(unsafe.Pointer(&info[0]), key, unsafe.Pointer(&p), &size); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		return p, size
	}
	for key, want := range map[string]string{"ProductName": "btproxy", "FileVersion": "0.10.0-rc1", "ProductVersion": "0.10.0-rc1",
		"CompanyName": "yuzi-co", "OriginalFilename": "btproxy.exe", "FileDescription": "btproxy Bluetooth proxy"} {
		p, _ := query(`\StringFileInfo\040904b0\` + key)
		if got := windows.UTF16PtrToString((*uint16)(p)); got != want {
			t.Errorf("%s %q, want %q", key, got, want)
		}
	}
	p, _ := query(`\`)
	if f := (*windows.VS_FIXEDFILEINFO)(p); f.FileVersionMS != 10 || f.FileVersionLS != 0 || f.FileFlags != 2 {
		t.Errorf("fixed version %#x %#x, flags %#x", f.FileVersionMS, f.FileVersionLS, f.FileFlags)
	}
}
