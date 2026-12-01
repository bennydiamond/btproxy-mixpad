// Package update finds the latest btproxy release, for the update entity in Home Assistant: from the package
// lists apt and opkg have already downloaded, or on Windows from GitHub.
package update

import (
	"strings"
)

// Release is the latest release as a source reports it. URL and Notes may be empty.
type Release struct {
	Version, URL, Notes string
}

// Normalize brings a version to the form btproxy stamps on itself, such as 0.7.0 or 1.0.0-rc1: it drops a leading
// v, turns the ~ that Debian versions use for a pre-release into -, and drops a package release (the -1 of
// opkg's 0.7.0-1).
func Normalize(v string) string {
	v = strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(v), "v"), "~", "-")
	if i := strings.LastIndexByte(v, '-'); i > 0 && allDigits(v[i+1:]) {
		core, _, _ := strings.Cut(v[:i], "-")
		if strings.Count(core, ".") == 2 {
			v = v[:i]
		}
	}
	return v
}

// Compare compares two versions after Normalize: -1 if a is older than b, 0 if the same, 1 if newer. The
// numbers compare as numbers, and a pre-release comes before its release.
func Compare(a, b string) int {
	a, b = Normalize(a), Normalize(b)
	ac, ap, _ := strings.Cut(a, "-")
	bc, bp, _ := strings.Cut(b, "-")
	as, bs := strings.Split(ac, "."), strings.Split(bc, ".")
	for i := range max(len(as), len(bs)) {
		if c := compareNum(part(as, i), part(bs, i)); c != 0 {
			return c
		}
	}
	switch {
	case ap == bp:
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	}
	return compareMixed(ap, bp)
}

func part(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return "0"
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// compareNum compares decimal numbers of any length; anything else compares as text.
func compareNum(a, b string) int {
	if !allDigits(a) || !allDigits(b) {
		return strings.Compare(a, b)
	}
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// compareMixed compares pre-release tags such as rc9 and rc10, runs of digits as numbers.
func compareMixed(a, b string) int {
	for a != "" && b != "" {
		ra, rb := run(a), run(b)
		if c := compareNum(ra, rb); c != 0 {
			return c
		}
		a, b = a[len(ra):], b[len(rb):]
	}
	return strings.Compare(a, b)
}

// run is the leading run of digits, or of other characters.
func run(s string) string {
	digit := s[0] >= '0' && s[0] <= '9'
	i := 1
	for i < len(s) && (s[i] >= '0' && s[i] <= '9') == digit {
		i++
	}
	return s[:i]
}
