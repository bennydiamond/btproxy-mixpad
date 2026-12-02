package jsonx

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestObject(t *testing.T) {
	in := `{
		"s": "a\"b\\c\/d\b\f\n\r\té😀",
		"n": -1.5e3, "z": 0, "t": true, "f": false, "x": null,
		"l": ["x", "y"], "e": [], "nl": null, "dup": "1", "dup": "2"
	}`
	got, err := Object([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Value{
		"s": {Kind: String, Text: "a\"b\\c/d\b\f\n\r\té\U0001F600"},
		"n": {Kind: Number, Text: "-1.5e3"}, "z": {Kind: Number, Text: "0"},
		"t": {Kind: Bool, Text: "true"}, "f": {Kind: Bool, Text: "false"}, "x": {Kind: Null, Text: "null"},
		"l": {Kind: List, List: []string{"x", "y"}}, "e": {Kind: List, List: []string{}},
		"nl": {Kind: Null, Text: "null"}, "dup": {Kind: String, Text: "2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v\nwant %#v", got, want)
	}
	if got, err := Object([]byte(" {} ")); err != nil || len(got) != 0 {
		t.Errorf("empty object: %v, %v", got, err)
	}
}

// Everything encoding/json rejects is rejected, and so are values this package does not read: nested objects
// and lists of anything but strings.
func TestObjectRejects(t *testing.T) {
	for _, in := range []string{
		``, `[]`, `"s"`, `{`, `{"a"}`, `{"a":}`, `{"a":1,}`, `{"a":1}x`, `{"a":1}{}`, `{a:1}`, `{'a':1}`,
		`{"a":"\x"}`, `{"a":"\u12"}`, "{\"a\":\"\x01\"}", `{"a":"unterminated}`, `{"a":01}`, `{"a":1.}`,
		`{"a":.5}`, `{"a":-}`, `{"a":1e}`, `{"a":+1}`, `{"a":tru}`, `{"a":nul}`, `{"a":NaN}`, `{"a":["x",]}`,
		`{"a":{"b":1}}`, `{"a":[1]}`, `{"a":[["x"]]}`, "\xef\xbb\xbf{}", `{"a":"` + "\xff" + `"}`,
	} {
		if _, err := Object([]byte(in)); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

// Strings read as encoding/json reads them, invalid UTF-8 aside, which encoding/json replaces and this rejects.
func TestStringsMatchEncodingJSON(t *testing.T) {
	for _, s := range []string{`""`, `"plain"`, `"\u0000"`, `"\ud800"`, `"\udc00x"`, `"\ud83dA"`, `"日本"`,
		`" "`, `"tab\tx"`} {
		var want string
		if err := json.Unmarshal([]byte(s), &want); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		got, err := Object([]byte(`{"k":` + s + `}`))
		if err != nil || got["k"].Text != want {
			t.Errorf("%s: got %q, %v; want %q", s, got["k"].Text, err, want)
		}
	}
}

// Quote writes what encoding/json reads back as the same string.
func TestQuote(t *testing.T) {
	for _, s := range []string{"", "plain", "a\"b\\c", "\x00\x1f\x7f", "<&>", "  ", "é😀", "\n\r\t"} {
		var back string
		if err := json.Unmarshal([]byte(Quote(s)), &back); err != nil || back != s {
			t.Errorf("%q: %s read back as %q, %v", s, Quote(s), back, err)
		}
	}
	if got := Quote("a\"\n\x01"); got != `"a\"\n\u0001"` {
		t.Errorf("got %s", got)
	}
}

func TestStringMap(t *testing.T) {
	got := string(StringMap(map[string]string{"b": "2", "a": "1\""}, "  "))
	want := "{\n  \"a\": \"1\\\"\",\n  \"b\": \"2\"\n}"
	if got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
	if got := string(StringMap(nil, "")); got != "{}" {
		t.Errorf("empty: %s", got)
	}
	if got := string(StringMap(map[string]string{"a": "1", "b": "2"}, "")); got != `{"a":"1","b":"2"}` {
		t.Errorf("compact: %s", got)
	}
}

// For valid UTF-8 input, Object accepts a flat object of strings exactly when encoding/json does, with the same
// strings.
func FuzzObject(f *testing.F) {
	for _, s := range []string{`{}`, `{"a":"b"}`, `{"a":"é","b":"😀"}`, `{"a":1}`, `{"a":"x",}`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		if !utf8.ValidString(in) || strings.HasPrefix(in, string(rune(0xfeff))) {
			return
		}
		var want map[string]string
		jerr := json.Unmarshal([]byte(in), &want)
		got, err := Object([]byte(in))
		if jerr == nil {
			if err != nil {
				t.Fatalf("%q: encoding/json reads it, Object: %v", in, err)
			}
			for k, v := range want {
				if got[k].Kind != String || got[k].Text != v {
					t.Fatalf("%q: %q is %#v, want %q", in, k, got[k], v)
				}
			}
			return
		}
		if err == nil {
			for _, v := range got {
				if v.Kind == String {
					continue
				}
				return // a number, boolean, null or list: encoding/json refuses it into strings
			}
			if strings.TrimSpace(in) == "null" {
				return
			}
			t.Fatalf("%q: encoding/json refuses it (%v), Object reads %#v", in, jerr, got)
		}
	})
}
