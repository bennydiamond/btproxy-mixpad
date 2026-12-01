package update

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// FromList returns the highest version of the btproxy package in a list in the Packages format that apt and
// opkg download, plain or gzip-compressed; "" when the list has none.
func FromList(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	br := bufio.NewReader(f)
	var r io.Reader = br
	if magic, _ := br.Peek(2); bytes.Equal(magic, []byte{0x1f, 0x8b}) {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return "", err
		}
		defer gz.Close()
		r = gz
	}
	best := ""
	pkg := ""
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			pkg = ""
			continue
		}
		if v, ok := strings.CutPrefix(line, "Package:"); ok {
			pkg = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "Version:"); ok && pkg == "btproxy" {
			if v = Normalize(v); best == "" || Compare(v, best) > 0 {
				best = v
			}
		}
	}
	return best, sc.Err()
}

// FromAptLists returns the highest btproxy version in the lists apt keeps in dir from btproxy's own repository,
// whose file names carry its URL; "" when there are none.
func FromAptLists(dir string) (string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*btproxy*_Packages*"))
	if err != nil {
		return "", err
	}
	best := ""
	for _, p := range paths {
		v, err := FromList(p)
		if err != nil {
			return "", err
		}
		if v != "" && (best == "" || Compare(v, best) > 0) {
			best = v
		}
	}
	return best, nil
}
