package java

import (
	"math"
	"unicode/utf16"
	"unicode/utf8"
)

// Calcite charges the decoded NBT allocation separately from the wire length.
type clickTag struct {
	packet
	budget int
}

func (t *clickTag) text(s string) bool {
	if len(s) > 65535 || !utf8.ValidString(s) {
		return false
	}
	start := len(t.packet)
	t.short(0)
	for _, u := range utf16.Encode([]rune(s)) {
		t.budget -= 2
		if t.budget < 0 {
			return false
		}
		switch {
		case u != 0 && u < 128:
			t.packet = append(t.packet, byte(u))
		case u < 2048:
			t.packet = append(t.packet, 0xc0|byte(u>>6), 0x80|byte(u&63))
		default:
			t.packet = append(t.packet, 0xe0|byte(u>>12), 0x80|byte(u>>6&63), 0x80|byte(u&63))
		}
	}
	n := len(t.packet) - start - 2
	t.packet[start], t.packet[start+1] = byte(n>>8), byte(n)
	return n <= 65535
}

func (t *clickTag) write(value any, depth int) bool {
	pos := len(t.packet)
	t.packet = append(t.packet, 0)
	return t.value(pos, value, depth)
}

func (t *clickTag) value(pos int, value any, depth int) bool {
	if t.budget < 0 || depth > 16 {
		return false
	}
	var kind byte
	switch x := value.(type) {
	case bool:
		kind = 1
		t.budget -= 9
		t.bool(x)
	case int8:
		kind = 1
		t.budget -= 9
		t.packet = append(t.packet, byte(x))
	case int16:
		kind = 2
		t.budget -= 10
		t.short(x)
	case int32:
		kind = 3
		t.budget -= 12
		t.int(x)
	case int:
		if x < math.MinInt32 || x > math.MaxInt32 {
			return false
		}
		return t.value(pos, int32(x), depth)
	case int64:
		kind = 4
		t.budget -= 16
		t.long(x)
	case float32:
		kind = 5
		t.budget -= 12
		t.float(x)
	case float64:
		kind = 6
		t.budget -= 16
		t.long(int64(math.Float64bits(x)))
	case string:
		kind = 8
		t.budget -= 36
		if !t.text(x) {
			return false
		}
	case []any:
		if depth >= 16 || len(x) > t.budget/4 {
			return false
		}
		kind = 9
		t.budget -= 36 + 4*len(x)
		item := len(t.packet)
		t.packet = append(t.packet, 0)
		t.int(int32(len(x)))
		for _, v := range x {
			if !t.value(item, v, depth+1) {
				return false
			}
		}
	case map[string]any:
		if depth >= 16 || len(x) > t.budget/64 {
			return false
		}
		kind = 10
		t.budget -= 48
		for key, v := range x {
			t.budget -= 64
			child := len(t.packet)
			t.packet = append(t.packet, 0)
			if !t.text(key) || !t.value(child, v, depth+1) {
				return false
			}
		}
		t.packet = append(t.packet, 0)
	default:
		return false
	}
	if t.packet[pos] != 0 && t.packet[pos] != kind {
		return false
	}
	t.packet[pos] = kind
	return t.budget >= 0
}
