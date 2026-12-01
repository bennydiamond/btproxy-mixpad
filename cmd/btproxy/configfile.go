package main

import (
	"fmt"

	"github.com/yuzi-co/btproxy/internal/jsonx"
)

// The settings file is a flat JSON object of flag values. The page saves strings, but a file written by hand
// may give numbers, booleans or null, which read as their literal text ("3", "true") and "".

// parseConfig reads a settings file. Nested objects and arrays are rejected.
func parseConfig(data []byte) (map[string]string, error) {
	raw, err := jsonx.Object(data)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(raw))
	for k, v := range raw {
		switch v.Kind {
		case jsonx.Null:
			m[k] = ""
		case jsonx.List:
			return nil, fmt.Errorf("json: %q: expected a string, number, boolean or null", k)
		default:
			m[k] = v.Text
		}
	}
	return m, nil
}

// formatConfig writes m as parseConfig reads it: sorted keys, one per line.
func formatConfig(m map[string]string) []byte {
	return append(jsonx.StringMap(m, "  "), '\n')
}
