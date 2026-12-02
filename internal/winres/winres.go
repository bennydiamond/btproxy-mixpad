// Package winres makes the object file that gives btproxy.exe its version resource: what Windows shows under
// Properties, Details. The Go linker takes a .syso file in the package's folder into the executable.
package winres

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
)

// FileName is what the object file has to be called, for the linker to use it for this platform only.
const FileName = "version_windows_amd64.syso"

// Syso is the object file for a version such as 0.10.0 or 1.0.0-rc1.
func Syso(version string) ([]byte, error) {
	n, err := numbers(version)
	if err != nil {
		return nil, err
	}
	version = strings.TrimPrefix(version, "v")
	return object(resources(versionInfo(version, n))), nil
}

// numbers is a version's three numbers, and 0: a pre-release's tag is left to the strings.
func numbers(version string) (n [4]uint16, err error) {
	core, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return n, fmt.Errorf("version %q: want three numbers", version)
	}
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return n, fmt.Errorf("version %q: %w", version, err)
		}
		n[i] = uint16(v)
	}
	return n, nil
}

var le = binary.LittleEndian

// versionInfo is a VS_VERSIONINFO.
func versionInfo(version string, n [4]uint16) []byte {
	var flags uint32
	if strings.Contains(version, "-") {
		flags = 2 // VS_FF_PRERELEASE
	}
	var fixed []byte
	ms, ls := uint32(n[0])<<16|uint32(n[1]), uint32(n[2])<<16|uint32(n[3])
	// Signature, structure version, file and product version, flags mask, flags, VOS_NT_WINDOWS32, VFT_APP.
	for _, v := range []uint32{0xfeef04bd, 0x10000, ms, ls, ms, ls, 0x3f, flags, 0x40004, 1, 0, 0, 0} {
		fixed = le.AppendUint32(fixed, v)
	}
	var table []byte
	for _, s := range [][2]string{{"CompanyName", "yuzi-co"}, {"FileDescription", "btproxy Bluetooth proxy"},
		{"FileVersion", version}, {"InternalName", "btproxy"}, {"LegalCopyright", "MIT License"},
		{"OriginalFilename", "btproxy.exe"}, {"ProductName", "btproxy"}, {"ProductVersion", version}} {
		value := utf16z(s[1])
		table = append(pad(table), block(s[0], 1, len(value)/2, value, nil)...)
	}
	strs := block("StringFileInfo", 1, 0, nil, block("040904b0", 1, 0, nil, table)) // US English, UTF-16
	vars := block("VarFileInfo", 1, 0, nil, block("Translation", 0, 4, []byte{0x09, 0x04, 0xb0, 0x04}, nil))
	return block("VS_VERSION_INFO", 0, len(fixed), fixed, append(pad(strs), vars...))
}

// block is the structure all of a version resource is made of. The value's length counts bytes, or characters for
// text (kind 1).
func block(key string, kind, valueLen int, value, children []byte) []byte {
	b := make([]byte, 6)
	b = pad(append(b, utf16z(key)...))
	b = append(b, value...)
	if children != nil {
		b = append(pad(b), children...)
	}
	le.PutUint16(b[0:], uint16(len(b)))
	le.PutUint16(b[2:], uint16(valueLen))
	le.PutUint16(b[4:], uint16(kind))
	return b
}

// pad aligns to 4 bytes.
func pad(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func utf16z(s string) []byte {
	var b []byte
	for _, u := range append(utf16.Encode([]rune(s)), 0) {
		b = le.AppendUint16(b, u)
	}
	return b
}

const (
	dirSize   = 24 // a resource directory with one entry
	dataEntry = 3 * dirSize
)

// resources is a .rsrc section with one resource: type 16 (RT_VERSION), name 1, US English. The address in its data
// entry is relative to the section until the linker relocates it.
func resources(data []byte) []byte {
	var b []byte
	for _, e := range [][2]uint32{{16, 1<<31 | dirSize}, {1, 1<<31 | 2*dirSize}, {0x409, dataEntry}} {
		b = append(b, make([]byte, 14)...)
		b = le.AppendUint16(b, 1) // one entry, by id
		b = le.AppendUint32(b, e[0])
		b = le.AppendUint32(b, e[1])
	}
	b = le.AppendUint32(b, dataEntry+16)
	b = le.AppendUint32(b, uint32(len(data)))
	b = append(b, make([]byte, 8)...)
	return pad(append(b, data...))
}

// object is a COFF object file for amd64 with the section, the one relocation and the symbol that names the section.
func object(rsrc []byte) []byte {
	const header, section, reloc = 20, 40, 10
	raw := header + section
	relocs := raw + len(rsrc)
	symbols := relocs + reloc
	var b []byte
	b = le.AppendUint16(b, 0x8664) // machine
	b = le.AppendUint16(b, 1)      // sections
	b = le.AppendUint32(b, 0)
	b = le.AppendUint32(b, uint32(symbols))
	b = le.AppendUint32(b, 1) // symbols
	b = le.AppendUint32(b, 0) // no optional header, no flags

	name := []byte(".rsrc\x00\x00\x00")
	b = append(b, name...)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint32(b, uint32(len(rsrc)))
	b = le.AppendUint32(b, uint32(raw))
	b = le.AppendUint32(b, uint32(relocs))
	b = le.AppendUint32(b, 0)
	b = le.AppendUint32(b, 1)          // one relocation
	b = le.AppendUint32(b, 0x40000040) // initialized data, readable

	b = append(b, rsrc...)

	b = le.AppendUint32(b, dataEntry)
	b = le.AppendUint32(b, 0) // symbol 0
	b = le.AppendUint16(b, 3) // IMAGE_REL_AMD64_ADDR32NB

	b = append(b, name...)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint16(b, 1)    // in section 1
	b = le.AppendUint16(b, 0)    // type
	b = append(b, 3, 0)          // static, no auxiliary symbols
	return le.AppendUint32(b, 4) // an empty string table
}
