package items

import (
	"encoding/binary"
	"math"
	"unicode/utf16"
	"unicode/utf8"
)

// Java network NBT omits the root name. Its strings still use DataInput's
// modified UTF-8, including separate surrogate units for supplementary text.
func (r *reader) nbtString() string {
	n := int(r.u8())<<8 | int(r.u8())
	b := r.take(n)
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
			v, k := utf8.DecodeRune(b)
			if k == 1 && v == utf8.RuneError {
				r.err = ErrInvalid
				return ""
			}
			u = utf16.AppendRune(u, v)
			b = b[k:]
		}
	}
	return string(utf16.Decode(u))
}

func (r *reader) nbt(depth int) any { return r.tag(r.u8(), depth) }
func (r *reader) tag(kind byte, depth int) any {
	if depth > maxDepth || !r.spend(1) {
		r.err = ErrInvalid
		return nil
	}
	switch kind {
	case 1:
		return int8(r.u8())
	case 2:
		return int16(uint16(r.u8())<<8 | uint16(r.u8()))
	case 3:
		return r.i32()
	case 4, 6:
		if b := r.take(8); b != nil {
			v := binary.BigEndian.Uint64(b)
			if kind == 4 {
				return int64(v)
			}
			return math.Float64frombits(v)
		}
	case 5:
		return r.float()
	case 7, 11, 12:
		n := int(r.i32())
		width := map[byte]int{7: 1, 11: 4, 12: 8}[kind]
		r.check(n >= 0 && n <= len(r.b)/width)
		return array{kind, r.take(n * width)}
	case 8:
		return r.nbtString()
	case 9:
		typ := r.u8()
		n := int(r.i32())
		r.check(n >= 0 && n <= maxCollection && typ <= 12 && (n == 0 || typ != 0))
		if !r.spend(n) {
			return nil
		}
		list := make([]any, 0, min(n, 32))
		for range n {
			list = append(list, r.tag(typ, depth+1))
			if r.err != nil {
				break
			}
		}
		return list
	case 10:
		obj := map[string]any{}
		for r.err == nil {
			t := r.u8()
			if t == 0 {
				break
			}
			key := r.nbtString()
			r.check(len(obj) < maxCollection)
			obj[key] = r.tag(t, depth+1)
		}
		return obj
	}
	r.err = ErrInvalid
	return nil
}

type array struct {
	kind byte
	data []byte
}

// DecodeTextComponent reads one Java network NBT component and reports its wire length.
// A metadata field may be followed by other fields in the same packet.
func DecodeTextComponent(data []byte) (any, int, error) {
	r := reader{b: data, nodes: maxNodes - 8192}
	value := r.nbt(1)
	if r.err != nil || len(data)-len(r.b) > 64<<10 {
		return nil, 0, ErrInvalid
	}
	return value, len(data) - len(r.b), nil
}
