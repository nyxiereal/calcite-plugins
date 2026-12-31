package world

import (
	"encoding/binary"
	"math"
	"unicode/utf16"
	"unicode/utf8"
)

type compound = map[string]any

const maxActorBytes = 64 << 10

// Check counts before allocating. NetworkBigEndian omits the root name and
// Java strings use DataInput's modified UTF-8.
type actorReader struct {
	b     []byte
	nodes int
	bad   bool
}

func readActor(b []byte) (compound, bool) {
	if len(b) == 0 || len(b) == 1 && b[0] == 0 {
		return nil, true
	}
	if len(b) > maxActorBytes || b[0] != 10 {
		return nil, false
	}
	r := actorReader{b: b[1:]}
	data, _ := r.tag(10, 0).(compound)
	return data, !r.bad && len(r.b) == 0
}

func (r *actorReader) take(n int) []byte {
	if n < 0 || n > len(r.b) {
		r.bad = true
		return nil
	}
	b := r.b[:n]
	r.b = r.b[n:]
	return b
}

func (r *actorReader) num(n int) uint64 {
	var v uint64
	for _, b := range r.take(n) {
		v = v<<8 | uint64(b)
	}
	return v
}

func (r *actorReader) str() string {
	b := r.take(int(r.num(2)))
	if utf8.Valid(b) {
		return string(b)
	}
	var u []uint16
	for len(b) > 0 {
		switch {
		case len(b) >= 2 && b[0] == 0xc0 && b[1] == 0x80:
			u = append(u, 0)
			b = b[2:]
		case len(b) >= 3 && b[0] == 0xed && b[1]&0xe0 == 0xa0 && b[2]&0xc0 == 0x80:
			u = append(u, 0xd000|uint16(b[1]&63)<<6|uint16(b[2]&63))
			b = b[3:]
		default:
			c, n := utf8.DecodeRune(b)
			if n == 1 && c == utf8.RuneError {
				r.bad = true
				return ""
			}
			u = utf16.AppendRune(u, c)
			b = b[n:]
		}
	}
	return string(utf16.Decode(u))
}

func (r *actorReader) tag(t byte, depth int) any {
	r.nodes++
	if depth >= 32 || r.nodes > 4096 || r.bad {
		r.bad = true
		return nil
	}
	switch t {
	case 1:
		return int8(r.num(1))
	case 2:
		return int16(r.num(2))
	case 3:
		return int32(r.num(4))
	case 4:
		return int64(r.num(8))
	case 5:
		return math.Float32frombits(uint32(r.num(4)))
	case 6:
		return math.Float64frombits(r.num(8))
	case 7:
		return r.take(int(r.num(4)))
	case 8:
		return r.str()
	case 9:
		typ, n := byte(r.num(1)), int(r.num(4))
		if n < 0 || n > len(r.b) || n > 4096-r.nodes || typ > 12 || n > 0 && typ == 0 {
			r.bad = true
			return nil
		}
		items := make([]any, 0, min(n, 32))
		for range n {
			items = append(items, r.tag(typ, depth+1))
			if r.bad {
				break
			}
		}
		return items
	case 10:
		obj := compound{}
		for !r.bad {
			kind := byte(r.num(1))
			if kind == 0 {
				break
			}
			key := r.str()
			obj[key] = r.tag(kind, depth+1)
		}
		return obj
	case 11, 12:
		n := int(r.num(4))
		if n < 0 || n > len(r.b)/4 {
			r.bad = true
			return nil
		}
		if t == 11 {
			out := make([]int32, n)
			for i := range out {
				out[i] = int32(binary.BigEndian.Uint32(r.take(4)))
			}
			return out
		}
		if n > len(r.b)/8 {
			r.bad = true
			return nil
		}
		out := make([]int64, n)
		for i := range out {
			out[i] = int64(binary.BigEndian.Uint64(r.take(8)))
		}
		return out
	default:
		r.bad = true
		return nil
	}
}

func integer(v any) int32 {
	switch n := v.(type) {
	case int8:
		return int32(n)
	case int16:
		return int32(n)
	case int32:
		return n
	case int64:
		return int32(n)
	case byte:
		return int32(n)
	}
	return 0
}

func flag(ok bool) byte {
	if ok {
		return 1
	}
	return 0
}
func str(v any) string   { s, _ := v.(string); return s }
func obj(v any) compound { m, _ := v.(compound); return m }
func list(v any) []any   { l, _ := v.([]any); return l }
func ints(v any) []int32 {
	if a, ok := v.([]int32); ok {
		return a
	}
	var out []int32
	for _, n := range list(v) {
		out = append(out, integer(n))
	}
	return out
}
