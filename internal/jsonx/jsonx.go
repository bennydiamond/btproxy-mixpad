// Package jsonx reads and writes the little JSON btproxy keeps on disk: flat objects whose values are strings,
// numbers, booleans, null or lists of strings. It replaces encoding/json, which since Go 1.25 links the whole
// json/v2 engine, over 800 KB of the mipsle binary.
package jsonx

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Kind is what a value is.
type Kind int

const (
	String Kind = iota
	Number
	Bool
	Null
	List // of strings
)

// Value is one value of an object. Text is the string for String, and the literal as written for Number, Bool
// and Null ("1.5", "true", "null"); List holds a list's strings.
type Value struct {
	Kind Kind
	Text string
	List []string
}

// Object reads a JSON object. A key given twice keeps its last value, as with encoding/json. Nested objects,
// lists of anything but strings, and invalid UTF-8 are errors.
func Object(data []byte) (map[string]Value, error) {
	p := &parser{b: data}
	m, err := p.object()
	if err == nil {
		p.space()
		if p.i < len(p.b) {
			err = p.fail("data after the object")
		}
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

type parser struct {
	b []byte
	i int
}

func (p *parser) fail(what string) error {
	return fmt.Errorf("json: %s at offset %d", what, p.i)
}

func (p *parser) space() {
	for p.i < len(p.b) && (p.b[p.i] == ' ' || p.b[p.i] == '\t' || p.b[p.i] == '\n' || p.b[p.i] == '\r') {
		p.i++
	}
}

// next skips white space and tells whether c comes next, taking it if so.
func (p *parser) next(c byte) bool {
	p.space()
	if p.i < len(p.b) && p.b[p.i] == c {
		p.i++
		return true
	}
	return false
}

func (p *parser) object() (map[string]Value, error) {
	if !p.next('{') {
		return nil, p.fail("expected an object")
	}
	m := map[string]Value{}
	if p.next('}') {
		return m, nil
	}
	for {
		p.space()
		k, err := p.string()
		if err != nil {
			return nil, err
		}
		if !p.next(':') {
			return nil, p.fail("expected ':'")
		}
		v, err := p.value()
		if err != nil {
			return nil, fmt.Errorf("%q: %w", k, err)
		}
		m[k] = v
		if p.next('}') {
			return m, nil
		}
		if !p.next(',') {
			return nil, p.fail("expected ',' or '}'")
		}
	}
}

func (p *parser) value() (Value, error) {
	p.space()
	if p.i >= len(p.b) {
		return Value{}, p.fail("expected a value")
	}
	switch c := p.b[p.i]; {
	case c == '"':
		s, err := p.string()
		return Value{Kind: String, Text: s}, err
	case c == '[':
		l, err := p.list()
		return Value{Kind: List, List: l}, err
	case c == '{':
		return Value{}, p.fail("expected a string, number, boolean, null or list of strings")
	case c == '-' || c >= '0' && c <= '9':
		s, err := p.number()
		return Value{Kind: Number, Text: s}, err
	}
	for _, lit := range []struct {
		text string
		kind Kind
	}{{"true", Bool}, {"false", Bool}, {"null", Null}} {
		if bytes.HasPrefix(p.b[p.i:], []byte(lit.text)) {
			p.i += len(lit.text)
			return Value{Kind: lit.kind, Text: lit.text}, nil
		}
	}
	return Value{}, p.fail("expected a value")
}

func (p *parser) list() ([]string, error) {
	p.i++ // '['
	l := []string{}
	if p.next(']') {
		return l, nil
	}
	for {
		p.space()
		if p.i >= len(p.b) || p.b[p.i] != '"' {
			return nil, p.fail("expected a string in the list")
		}
		s, err := p.string()
		if err != nil {
			return nil, err
		}
		l = append(l, s)
		if p.next(']') {
			return l, nil
		}
		if !p.next(',') {
			return nil, p.fail("expected ',' or ']'")
		}
	}
}

// number takes a number as JSON's grammar has it and returns it as written.
func (p *parser) number() (string, error) {
	start := p.i
	digits := func() int {
		n := 0
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
			n++
		}
		return n
	}
	if p.b[p.i] == '-' {
		p.i++
	}
	if p.i < len(p.b) && p.b[p.i] == '0' {
		p.i++
	} else if digits() == 0 {
		return "", p.fail("bad number")
	}
	if p.i < len(p.b) && p.b[p.i] == '.' {
		p.i++
		if digits() == 0 {
			return "", p.fail("bad number")
		}
	}
	if p.i < len(p.b) && (p.b[p.i] == 'e' || p.b[p.i] == 'E') {
		p.i++
		if p.i < len(p.b) && (p.b[p.i] == '+' || p.b[p.i] == '-') {
			p.i++
		}
		if digits() == 0 {
			return "", p.fail("bad number")
		}
	}
	if p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' { // 01
		return "", p.fail("bad number")
	}
	return string(p.b[start:p.i]), nil
}

// string reads a quoted string. A lone surrogate reads as U+FFFD, as with encoding/json.
func (p *parser) string() (string, error) {
	if p.i >= len(p.b) || p.b[p.i] != '"' {
		return "", p.fail("expected a string")
	}
	p.i++
	var sb strings.Builder
	for {
		if p.i >= len(p.b) {
			return "", p.fail("unterminated string")
		}
		c := p.b[p.i]
		switch {
		case c == '"':
			p.i++
			return sb.String(), nil
		case c < 0x20:
			return "", p.fail("control character in string")
		case c == '\\':
			r, err := p.escape()
			if err != nil {
				return "", err
			}
			sb.WriteRune(r)
		case c < utf8.RuneSelf:
			sb.WriteByte(c)
			p.i++
		default:
			r, n := utf8.DecodeRune(p.b[p.i:])
			if r == utf8.RuneError && n == 1 {
				return "", p.fail("invalid UTF-8")
			}
			sb.WriteRune(r)
			p.i += n
		}
	}
}

// escape reads one escape sequence, a surrogate pair as one.
func (p *parser) escape() (rune, error) {
	if p.i+1 >= len(p.b) {
		return 0, p.fail("bad escape")
	}
	c := p.b[p.i+1]
	p.i += 2
	if i := strings.IndexByte(`"\/bfnrt`, c); i >= 0 {
		return rune("\"\\/\b\f\n\r\t"[i]), nil
	}
	if c != 'u' {
		return 0, p.fail("bad escape")
	}
	r, err := p.hex4()
	if err != nil {
		return 0, err
	}
	if !utf16.IsSurrogate(r) {
		return r, nil
	}
	if r < 0xdc00 && p.i+1 < len(p.b) && p.b[p.i] == '\\' && p.b[p.i+1] == 'u' {
		save := p.i
		p.i += 2
		r2, err := p.hex4()
		if err != nil {
			return 0, err
		}
		if d := utf16.DecodeRune(r, r2); d != utf8.RuneError {
			return d, nil
		}
		p.i = save // not a pair: the second escape stands on its own
	}
	return utf8.RuneError, nil
}

func (p *parser) hex4() (rune, error) {
	if p.i+4 > len(p.b) {
		return 0, p.fail("bad \\u escape")
	}
	v, err := strconv.ParseUint(string(p.b[p.i:p.i+4]), 16, 16)
	if err != nil {
		return 0, p.fail("bad \\u escape")
	}
	p.i += 4
	return rune(v), nil
}

// Quote writes s as a JSON string. Control characters, '"' and '\' are escaped; the rest is written as it is,
// invalid UTF-8 as U+FFFD.
func Quote(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 2)
	sb.WriteByte('"')
	for _, r := range s { // ranging turns invalid UTF-8 into U+FFFD
		switch {
		case r == '"' || r == '\\':
			sb.WriteByte('\\')
			sb.WriteRune(r)
		case r == '\n':
			sb.WriteString(`\n`)
		case r == '\r':
			sb.WriteString(`\r`)
		case r == '\t':
			sb.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&sb, `\u%04x`, r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// StringMap writes m as an object with its keys sorted: on one line with indent "", else one key per line
// indented by indent.
func StringMap(m map[string]string, indent string) []byte {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return Fields(indent, func(field func(key, raw string)) {
		for _, k := range keys {
			field(k, Quote(m[k]))
		}
	})
}

// Fields writes an object with the fields fill gives, in its order, each value already written as JSON (raw),
// laid out as StringMap lays them out.
func Fields(indent string, fill func(field func(key, raw string))) []byte {
	var sb strings.Builder
	sb.WriteByte('{')
	n := 0
	fill(func(key, raw string) {
		if n > 0 {
			sb.WriteByte(',')
		}
		if indent != "" {
			sb.WriteString("\n" + indent)
		}
		sb.WriteString(Quote(key))
		sb.WriteByte(':')
		if indent != "" {
			sb.WriteByte(' ')
		}
		sb.WriteString(raw)
		n++
	})
	if indent != "" && n > 0 {
		sb.WriteByte('\n')
	}
	sb.WriteByte('}')
	return []byte(sb.String())
}

// Strings writes a list of strings on one line.
func Strings(l []string) string {
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = Quote(s)
	}
	return "[" + strings.Join(q, ",") + "]"
}
