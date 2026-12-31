package java

import (
	"unicode/utf16"
	"unicode/utf8"
)

// Network NBT has no root name. Discard unused payloads while still checking
// their lengths, list elements and nesting.
func (r *reader) nbt(keep bool) any {
	kind := r.u8()
	if kind == 0 {
		return nil
	}
	return r.tag(kind, 0, keep)
}

func (r *reader) tag(kind byte, depth int, keep bool) any {
	r.nodes++
	if keep {
		r.retained++
	}
	// Bound the call stack before descending, even when skipping the tag.
	r.check(depth <= 512 && r.nodes <= 262144)
	if depth >= 64 && keep {
		r.deep = true
	}
	if r.err != nil {
		return nil
	}
	switch kind {
	case 1:
		return int32(int8(r.u8()))
	case 2:
		return int32(int16(r.u16()))
	case 3:
		return r.i32()
	case 4:
		return r.i64()
	case 5:
		return r.f32()
	case 6:
		return r.f64()
	case 7, 11, 12:
		width := 1
		if kind == 11 {
			width = 4
		} else if kind == 12 {
			width = 8
		}
		n := int(r.i32())
		r.check(n >= 0 && n <= len(r.b)/width)
		r.take(n * width)
	case 8:
		return r.nbtString()
	case 9:
		child, n := r.u8(), int(r.i32())
		r.check(n >= 0 && n <= len(r.b) && n <= 262144-r.nodes && child <= 12 && (child != 0 || n == 0))
		if r.err != nil {
			return nil
		}
		var items []any
		for range n {
			v := r.tag(child, depth+1, keep)
			if r.err != nil {
				break
			}
			if keep {
				items = append(items, v)
			}
		}
		return items
	case 10:
		var fields map[string]any
		if keep {
			fields = make(map[string]any)
		}
		for r.err == nil {
			child := r.u8()
			if child == 0 {
				break
			}
			name := r.nbtString()
			v := r.tag(child, depth+1, keep)
			if keep {
				fields[name] = v
			}
		}
		return fields
	default:
		r.check(false)
	}
	return nil
}

// DataOutput.writeUTF encodes NUL and surrogate pairs in modified UTF-8.
func (r *reader) nbtString() string {
	b := r.take(int(r.u16()))
	if utf8.Valid(b) {
		return string(b)
	}
	units := make([]uint16, 0, len(b))
	for len(b) > 0 {
		switch {
		case len(b) >= 2 && b[0] == 0xc0 && b[1] == 0x80:
			units = append(units, 0)
			b = b[2:]
		case len(b) >= 3 && b[0] == 0xed && b[1]&0xe0 == 0xa0 && b[2]&0xc0 == 0x80:
			units = append(units, 0xd000|uint16(b[1]&63)<<6|uint16(b[2]&63))
			b = b[3:]
		default:
			ch, n := utf8.DecodeRune(b)
			if n == 1 && ch == utf8.RuneError || ch > 0xffff {
				r.check(false)
				return ""
			}
			units = append(units, uint16(ch))
			b = b[n:]
		}
	}
	return string(utf16.Decode(units))
}
