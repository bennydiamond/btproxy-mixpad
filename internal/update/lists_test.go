package update

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

const testList = `Package: btproxy
Version: 0.6.0
Architecture: mipsel_24kc

Package: luci-app-btproxy
Version: 0.9.0

Package: btproxy
Version: 0.7.0-1
Architecture: mipsel_24kc
`

func writeFile(t *testing.T, path string, b []byte) string {
	t.Helper()
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func gzipped(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write([]byte(s))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestFromList(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string][]byte{"plain": []byte(testList), "gzip": gzipped(t, testList)} {
		got, err := FromList(writeFile(t, filepath.Join(dir, name), content))
		if err != nil || got != "0.7.0" {
			t.Errorf("%s: %q, %v; want 0.7.0", name, got, err)
		}
	}
	got, err := FromList(writeFile(t, filepath.Join(dir, "other"), []byte("Package: bash\nVersion: 5.2\n")))
	if err != nil || got != "" {
		t.Errorf("without btproxy: %q, %v", got, err)
	}
	if _, err := FromList(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing file: no error")
	}
}

func TestFromAptLists(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "yuzi-co.github.io_btproxy_deb_dists_stable_main_binary-arm64_Packages"),
		[]byte("Package: btproxy\nVersion: 0.7.0\n"))
	writeFile(t, filepath.Join(dir, "yuzi-co.github.io_btproxy_deb_dists_stable_main_binary-amd64_Packages"),
		[]byte("Package: btproxy\nVersion: 0.8.0\n"))
	// A list from another repository that happens to name btproxy is not read.
	writeFile(t, filepath.Join(dir, "deb.debian.org_debian_dists_trixie_main_binary-amd64_Packages"),
		[]byte("Package: btproxy\nVersion: 9.9.9\n"))
	got, err := FromAptLists(dir)
	if err != nil || got != "0.8.0" {
		t.Errorf("got %q, %v; want 0.8.0", got, err)
	}
	if got, err := FromAptLists(t.TempDir()); err != nil || got != "" {
		t.Errorf("empty dir: %q, %v", got, err)
	}
}
