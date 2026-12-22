package cookbook

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/vestahq/vesta/internal/strictjson"
)

// ErrNoPool is returned by the pools.json functions for a Pool the file does not hold.
var ErrNoPool = errors.New("no such Pool in pools.json")

// ParsePools reads the bytes of vesta/pools.json as Load does.
func ParsePools(raw []byte) (map[string]Pool, error) {
	var pools map[string]Pool
	if err := strictjson.Decode(raw, &pools); err != nil {
		return nil, err
	}
	return pools, nil
}

// poolSpan locates the entry of name among the top-level members of the object raw: the byte range of its value, and
// the whitespace that starts the line its key is on ("" when the key does not start its line).
func poolSpan(raw []byte, name string) (start, end int, indent string, err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return 0, 0, "", errors.New("pools.json is not a JSON object")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return 0, 0, "", err
		}
		key, _ := keyTok.(string)
		keyEnd := int(dec.InputOffset())
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return 0, 0, "", err
		}
		if key != name {
			continue
		}
		end = int(dec.InputOffset())
		start = end - len(val)
		return start, end, lineIndent(raw, keyStart(raw, keyEnd)), nil
	}
	return 0, 0, "", fmt.Errorf("%w: %q", ErrNoPool, name)
}

// keyStart is the offset of the opening quote of the JSON string that ends just before keyEnd.
func keyStart(raw []byte, keyEnd int) int {
	for i := keyEnd - 2; i >= 0; i-- {
		if raw[i] != '"' {
			continue
		}
		slashes := 0
		for j := i - 1; j >= 0 && raw[j] == '\\'; j-- {
			slashes++
		}
		if slashes%2 == 0 {
			return i
		}
	}
	return 0
}

// lineIndent is the run of spaces and tabs between the start of the line and offset at, or "" when something else is
// in front of it on the line.
func lineIndent(raw []byte, at int) string {
	from := bytes.LastIndexByte(raw[:at], '\n') + 1
	if len(bytes.Trim(raw[from:at], " \t")) > 0 {
		return ""
	}
	return string(raw[from:at])
}

// PoolBase is the hash of the entry of name in raw, as the file holds it: "sha256:" and 64 hex digits. An edit names
// it to say which version of the Pool it started from.
func PoolBase(raw []byte, name string) (string, error) {
	start, end, _, err := poolSpan(raw, name)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw[start:end])
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// SplicePool returns raw with the entry of name replaced by p, every other byte kept: the other Pools, their order,
// the file's whitespace and its trailing newline. The new entry is written in the shape of the old: on one line when
// the old one was, else indented like its key.
func SplicePool(raw []byte, name string, p Pool) ([]byte, error) {
	start, end, indent, err := poolSpan(raw, name)
	if err != nil {
		return nil, err
	}
	var entry []byte
	if bytes.IndexByte(raw[start:end], '\n') < 0 {
		compact, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		entry = spaced(compact)
	} else {
		unit := indent
		if unit == "" {
			unit = "  "
		}
		if entry, err = json.MarshalIndent(p, indent, unit); err != nil {
			return nil, err
		}
	}
	out := make([]byte, 0, len(raw)-(end-start)+len(entry))
	out = append(out, raw[:start]...)
	out = append(out, entry...)
	return append(out, raw[end:]...), nil
}

// spaced puts a space after every colon and comma of compact JSON that is outside a string, as a person writes a
// one-line entry.
func spaced(compact []byte) []byte {
	out := make([]byte, 0, len(compact)+len(compact)/4)
	inString, escaped := false, false
	for _, c := range compact {
		out = append(out, c)
		switch {
		case escaped:
			escaped = false
		case inString && c == '\\':
			escaped = true
		case c == '"':
			inString = !inString
		case !inString && (c == ':' || c == ','):
			out = append(out, ' ')
		}
	}
	return out
}
