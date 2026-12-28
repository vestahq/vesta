// Package gguf reads what a GGUF file's header says about the KV cache a model needs: its architecture, layers,
// attention heads and head sizes. It reads the header only, from any reader (a file, or the first bytes of a download),
// and stops at the tokenizer, which follows the model's parameters in the files llama.cpp writes.
package gguf

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Meta is the header's model parameters that size the KV cache. A count the header does not give is 0.
type Meta struct {
	Arch       string
	Layers     uint64
	Embedding  uint64
	ContextLen uint64 // the context the model was trained for: llama-server's context when -c is not given
	Heads      []uint64
	HeadsKV    []uint64 // one per layer when the header gives an array (0 for a layer without attention), else one value
	KeyLen     uint64
	ValueLen   uint64
	// FullAttentionInterval is n when every n-th layer has attention and the others are recurrent (Qwen3-Next and
	// its kin); 0 when every layer has attention or HeadsKV says which.
	FullAttentionInterval uint64
	// SlidingWindow is the window of the layers with sliding-window attention, 0 for none. SWAPattern says which
	// layers they are: one flag per layer (1 for a sliding-window layer), or one number n (every n-th layer has full
	// attention, the others the window). With a window and no pattern, every layer counts as full.
	SlidingWindow uint64
	SWAPattern    []uint64
	// LoopStart, LoopEnd and LoopCount say that layers [LoopStart, LoopEnd) run LoopCount times (a looped model),
	// each pass with a cache of its own; LoopCount 0 is no loop.
	LoopStart, LoopEnd, LoopCount uint64
}

// ErrNotGGUF is the error of a reader that does not start with a GGUF header.
var ErrNotGGUF = errors.New("not a GGUF file")

// value types of the format.
const (
	tUint8 = iota
	tInt8
	tUint16
	tInt16
	tUint32
	tInt32
	tFloat32
	tBool
	tString
	tArray
	tUint64
	tInt64
	tFloat64
)

// maxString bounds one string of the header, so a corrupt length cannot ask for gigabytes.
const maxString = 1 << 24

// Read reads the header of the GGUF file r starts with. It returns once the model's parameters are read: at the first
// tokenizer key, or at the end of the key-value section.
func Read(r io.Reader) (Meta, error) {
	br := bufio.NewReaderSize(r, 1<<16)
	d := decoder{r: br}
	magic := make([]byte, 4)
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != "GGUF" {
		return Meta{}, ErrNotGGUF
	}
	version := d.u32()
	if version < 2 {
		return Meta{}, fmt.Errorf("gguf version %d is not supported", version)
	}
	d.u64() // tensors
	n := d.u64()
	var m Meta
	for i := uint64(0); i < n && d.err == nil; i++ {
		key := d.str()
		typ := d.u32()
		if d.err != nil {
			break
		}
		if strings.HasPrefix(key, "tokenizer.") && m.Arch != "" {
			return m, nil
		}
		switch {
		case key == "general.architecture" && typ == tString:
			m.Arch = d.str()
			continue
		case m.Arch == "" || !strings.HasPrefix(key, m.Arch+"."):
			d.skip(typ)
			continue
		}
		var dst *[]uint64
		var one *uint64
		switch strings.TrimPrefix(key, m.Arch+".") {
		case "block_count":
			one = &m.Layers
		case "embedding_length":
			one = &m.Embedding
		case "context_length":
			one = &m.ContextLen
		case "attention.head_count":
			dst = &m.Heads
		case "attention.head_count_kv":
			dst = &m.HeadsKV
		case "attention.key_length":
			one = &m.KeyLen
		case "attention.value_length":
			one = &m.ValueLen
		case "full_attention_interval":
			one = &m.FullAttentionInterval
		case "attention.sliding_window":
			one = &m.SlidingWindow
		case "attention.sliding_window_pattern":
			dst = &m.SWAPattern
		case "loop.start":
			one = &m.LoopStart
		case "loop.end":
			one = &m.LoopEnd
		case "loop.count":
			one = &m.LoopCount
		default:
			d.skip(typ)
			continue
		}
		vals := d.ints(typ)
		switch {
		case one != nil && len(vals) > 0:
			*one = vals[0]
		case dst != nil:
			*dst = vals
		}
	}
	if d.err != nil {
		return Meta{}, fmt.Errorf("read gguf header: %w", d.err)
	}
	if m.Arch == "" {
		return Meta{}, errors.New("gguf header names no architecture")
	}
	return m, nil
}

// KVBytes is the KV cache llama.cpp allocates for a context of ctx tokens shared by seqs sequences, with keys stored as
// typeK and values as typeV ("f16", "q8_0", "q4_0", ...; "" is f16, llama.cpp's default). A layer with full attention
// holds the whole context, a sliding-window one its window for each sequence and a batch; a looped layer counts once
// per pass. ok is false when the header does not say enough to count.
func (m Meta) KVBytes(ctx, seqs uint64, typeK, typeV string) (uint64, bool) {
	if m.Layers == 0 {
		return 0, false
	}
	kb, okK := typeSize(typeK)
	vb, okV := typeSize(typeV)
	if !okK || !okV {
		return 0, false
	}
	heads := at(m.Heads, 0)
	keyLen, valueLen := m.KeyLen, m.ValueLen
	if heads > 0 && m.Embedding > 0 {
		if keyLen == 0 {
			keyLen = m.Embedding / heads
		}
		if valueLen == 0 {
			valueLen = m.Embedding / heads
		}
	}
	if keyLen == 0 || valueLen == 0 {
		return 0, false
	}
	window := min(ctx, m.SlidingWindow*max(seqs, 1)+swaBatch)
	var total float64
	for layer := range m.Layers {
		kv := m.headsKV(layer)
		if kv == 0 {
			continue
		}
		tokens := ctx
		if m.slidingWindow(layer) {
			tokens = window
		}
		passes := uint64(1)
		if m.LoopCount > 1 && layer >= m.LoopStart && layer < m.LoopEnd {
			passes = m.LoopCount
		}
		total += float64(passes*tokens) * float64(kv) * (float64(keyLen)*kb + float64(valueLen)*vb)
	}
	return uint64(total), true
}

// swaBatch is what a sliding-window layer's cache holds beyond its window: llama.cpp adds a batch to it.
const swaBatch = 512

// slidingWindow reports whether layer has sliding-window attention.
func (m Meta) slidingWindow(layer uint64) bool {
	switch {
	case m.SlidingWindow == 0:
		return false
	case len(m.SWAPattern) > 1:
		return at(m.SWAPattern, layer) != 0
	case len(m.SWAPattern) == 1 && m.SWAPattern[0] > 1:
		return (layer+1)%m.SWAPattern[0] != 0
	}
	return false
}

// headsKV is the number of KV heads of layer: 0 for a layer without attention.
func (m Meta) headsKV(layer uint64) uint64 {
	if m.FullAttentionInterval > 1 && (layer+1)%m.FullAttentionInterval != 0 {
		return 0
	}
	if len(m.HeadsKV) > 1 {
		return at(m.HeadsKV, layer)
	}
	if len(m.HeadsKV) == 1 {
		return m.HeadsKV[0]
	}
	if len(m.Heads) > 1 {
		return at(m.Heads, layer)
	}
	return at(m.Heads, 0)
}

func at(xs []uint64, i uint64) uint64 {
	if i < uint64(len(xs)) {
		return xs[i]
	}
	return 0
}

// typeSize is the bytes of one element of a KV cache of type t, as llama.cpp's -ctk and -ctv name it.
func typeSize(t string) (float64, bool) {
	switch strings.ToLower(t) {
	case "", "f16", "bf16":
		return 2, true
	case "f32":
		return 4, true
	case "q8_0":
		return 34.0 / 32, true
	case "q5_1":
		return 24.0 / 32, true
	case "q5_0":
		return 22.0 / 32, true
	case "q4_1":
		return 20.0 / 32, true
	case "q4_0", "iq4_nl":
		return 18.0 / 32, true
	}
	return 0, false
}

type decoder struct {
	r   *bufio.Reader
	err error
}

func (d *decoder) read(n int) []byte {
	if d.err != nil {
		return nil
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(d.r, b); err != nil {
		d.err = err
		return nil
	}
	return b
}

func (d *decoder) discard(n uint64) {
	if d.err != nil {
		return
	}
	if _, err := d.r.Discard(int(n)); err != nil {
		d.err = err
	}
}

func (d *decoder) u32() uint32 {
	if b := d.read(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (d *decoder) u64() uint64 {
	if b := d.read(8); b != nil {
		return binary.LittleEndian.Uint64(b)
	}
	return 0
}

func (d *decoder) strLen() uint64 {
	n := d.u64()
	if n > maxString {
		d.err = fmt.Errorf("string of %d bytes", n)
		return 0
	}
	return n
}

func (d *decoder) str() string {
	n := d.strLen()
	if d.err != nil {
		return ""
	}
	return string(d.read(int(n)))
}

// size is the bytes of one value of a fixed-size type, 0 for a string or an array.
func size(typ uint32) uint64 {
	switch typ {
	case tUint8, tInt8, tBool:
		return 1
	case tUint16, tInt16:
		return 2
	case tUint32, tInt32, tFloat32:
		return 4
	case tUint64, tInt64, tFloat64:
		return 8
	}
	return 0
}

// skip reads past one value of typ.
func (d *decoder) skip(typ uint32) {
	switch typ {
	case tString:
		d.discard(d.strLen())
	case tArray:
		elem, n := d.u32(), d.u64()
		if s := size(elem); s > 0 {
			d.discard(s * n)
			return
		}
		for i := uint64(0); i < n && d.err == nil; i++ {
			d.skip(elem)
		}
	default:
		if s := size(typ); s > 0 {
			d.discard(s)
		} else if d.err == nil {
			d.err = fmt.Errorf("unknown value type %d", typ)
		}
	}
}

// ints reads one value of typ as unsigned integers: one for a number, each element for an array of numbers. A
// negative number reads as 0.
func (d *decoder) ints(typ uint32) []uint64 {
	if typ != tArray {
		return []uint64{d.int(typ)}
	}
	elem, n := d.u32(), d.u64()
	if size(elem) == 0 || n > 1<<16 {
		for i := uint64(0); i < n && d.err == nil; i++ {
			d.skip(elem)
		}
		return nil
	}
	out := make([]uint64, 0, n)
	for i := uint64(0); i < n && d.err == nil; i++ {
		out = append(out, d.int(elem))
	}
	return out
}

func (d *decoder) int(typ uint32) uint64 {
	b := d.read(int(size(typ)))
	if b == nil {
		if d.err == nil {
			d.err = fmt.Errorf("value type %d is not a number", typ)
		}
		return 0
	}
	switch typ {
	case tUint8, tBool:
		return uint64(b[0])
	case tInt8:
		return uint64(max(int8(b[0]), 0))
	case tUint16:
		return uint64(binary.LittleEndian.Uint16(b))
	case tInt16:
		return uint64(max(int16(binary.LittleEndian.Uint16(b)), 0))
	case tUint32:
		return uint64(binary.LittleEndian.Uint32(b))
	case tInt32:
		return uint64(max(int32(binary.LittleEndian.Uint32(b)), 0))
	case tUint64:
		return binary.LittleEndian.Uint64(b)
	case tInt64:
		return uint64(max(int64(binary.LittleEndian.Uint64(b)), 0))
	}
	return 0 // floats are not counts
}
