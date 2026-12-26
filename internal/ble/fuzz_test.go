package ble

import (
	"bytes"
	"testing"
)

// FuzzAD walks any advertising data a nearby device can send. The structures ADs yields must lie within the
// data and make up WholeAD, and AppendAD and AppendADs must keep their result within MaxAdvert and parseable.
func FuzzAD(f *testing.F) {
	for _, ad := range [][]byte{adIBeacon, adMiBeacon, adLists, adLongBase, adSD32, adBroken,
		{2, 0x01, 0x06, 0, 4, 0x09, 'a', 'b', 'c'}, append([]byte{57, 0xff}, make([]byte, 56)...)} {
		f.Add(ad, []byte{2, 1, 6})
	}
	f.Add(append([]byte{2, 1, 6}, bytes.Repeat([]byte{0xaa}, 100)...), []byte(nil))
	f.Fuzz(func(t *testing.T, data, prefix []byte) {
		n := 0
		for typ, v := range ADs(data) {
			if 2+len(v) > len(data)-n || data[n] != byte(len(v)+1) || data[n+1] != typ ||
				!bytes.Equal(data[n+2:n+2+len(v)], v) {
				t.Fatalf("structure %x at %d of %x", v, n, data)
			}
			n += 2 + len(v)
		}
		whole := WholeAD(data)
		if len(whole) != n || !bytes.Equal(WholeAD(whole), whole) {
			t.Fatalf("WholeAD(%x) = %x after %d bytes of structures", data, whole, n)
		}

		// A prefix as the decoder builds one: complete structures within MaxAdvert.
		var dst []byte
		for typ, v := range ADs(prefix) {
			dst = AppendAD(dst, typ, v)
		}
		if len(dst) > MaxAdvert || len(WholeAD(dst)) != len(dst) {
			t.Fatalf("AppendAD built %x", dst)
		}
		got := AppendADs(bytes.Clone(dst), data)
		if !bytes.HasPrefix(got, dst) {
			t.Fatalf("AppendADs(%x, %x) = %x lost the prefix", dst, data, got)
		}
		if len(dst)+len(data) <= MaxAdvert {
			if !bytes.Equal(got[len(dst):], data) {
				t.Fatalf("AppendADs(%x, %x) = %x, want the data as is", dst, data, got)
			}
		} else if len(got) > MaxAdvert || len(WholeAD(got)) != len(got) {
			t.Fatalf("AppendADs(%x, %x) = %x", dst, data, got)
		}
	})
}

// FuzzAdvFilter matches any advertisement against a filter with every kind of entry. Bytes after the last
// complete structure must not change the result, and Allow must not allocate.
func FuzzAdvFilter(f *testing.F) {
	for _, ad := range [][]byte{adIBeacon, adMiBeacon, adLists, adLongBase, adSD32, adBroken} {
		f.Add(ad, uint64(0x582BDB010203), false)
		f.Add(ad, uint64(0x512345678901), true)
	}
	allow, err := ParseAdvFilter("58:2b:db, aa:bb:cc:dd:ee:ff, 01:*, uuid:fe95, uuid:12345678, mfr:0x004c, "+
		"uuid:6e400001-b5a3-f393-e0a9-e50e24dcca9e", "mfr:6, uuid:181a", false)
	if err != nil {
		f.Fatal(err)
	}
	deny, err := ParseAdvFilter("", "uuid:180d, c0:*, uuid:6e400001-b5a3-f393-e0a9-e50e24dcca9e", true)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, data []byte, addr uint64, random bool) {
		ad := Advert{Addr: addr & 0xffffffffffff, Data: data}
		if random {
			ad.AddrType = AddrRandom
		}
		for _, fl := range []*AdvFilter{allow, deny} {
			got := fl.Allow(ad)
			cut := ad
			cut.Data = WholeAD(data)
			if fl.Allow(cut) != got {
				t.Fatalf("%v: Allow(%x) = %v, but %v without the trailing bytes", fl, data, got, !got)
			}
			if n := testing.AllocsPerRun(1, func() { fl.Allow(ad) }); n != 0 {
				t.Fatalf("%v: %v allocations for %x", fl, n, data)
			}
		}
	})
}

// FuzzParseAdvFilter parses any filter configuration. A filter that parses must parse again from its String,
// to the same String.
func FuzzParseAdvFilter(f *testing.F) {
	f.Add("58:2b:db, aa:bb:cc:dd:ee:ff, 01:*, uuid:fe95, uuid:6e400001-b5a3-f393-e0a9-e50e24dcca9e", "mfr:0x004c",
		true)
	f.Add("uuid:0x12345678, uuid:0000fe95-0000-1000-8000-00805f9b34fb, mfr:76", "58:2B:DB:01:*", false)
	f.Add("58:2B", "", false)
	f.Add("uuid:fe9", "*", false)
	f.Fuzz(func(t *testing.T, allow, deny string, denyRandom bool) {
		fl, err := ParseAdvFilter(allow, deny, denyRandom)
		if err != nil || fl == nil {
			return
		}
		list := func(s string) string {
			if s == "-" {
				return ""
			}
			return s
		}
		a, d := list(fl.allow.String()), list(fl.deny.String())
		again, err := ParseAdvFilter(a, d, denyRandom)
		if err != nil || again.String() != fl.String() {
			t.Fatalf("%q, %q: %v parses back as %v, %v", allow, deny, fl, again, err)
		}
	})
}
