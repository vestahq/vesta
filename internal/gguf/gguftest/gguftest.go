// Package gguftest writes GGUF headers for tests: what internal/gguf reads, with the key-value pairs a test names.
package gguftest

import (
	"bytes"
	"encoding/binary"
)

// Header is a GGUF header with the key-value pairs kvs, in order: a uint32, a []uint32, a []bool, a string or a
// []string per value.
func Header(kvs ...any) []byte {
	var b bytes.Buffer
	w := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	str := func(s string) { w(uint64(len(s))); b.WriteString(s) }
	b.WriteString("GGUF")
	w(uint32(3))
	w(uint64(0))
	w(uint64(len(kvs) / 2))
	for i := 0; i < len(kvs); i += 2 {
		str(kvs[i].(string))
		switch v := kvs[i+1].(type) {
		case uint32:
			w(uint32(4))
			w(v)
		case string:
			w(uint32(8))
			str(v)
		case []uint32:
			w(uint32(9))
			w(uint32(4))
			w(uint64(len(v)))
			w(v)
		case []bool:
			w(uint32(9))
			w(uint32(7))
			w(uint64(len(v)))
			w(v)
		case []string:
			w(uint32(9))
			w(uint32(8))
			w(uint64(len(v)))
			for _, s := range v {
				str(s)
			}
		}
	}
	return b.Bytes()
}
