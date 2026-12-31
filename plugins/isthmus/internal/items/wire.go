package items

import (
	"encoding/binary"
	"errors"
	"math"
	"unicode/utf8"
)

const (
	maxClientbound = 8 << 20 // Java packet limit
	maxBytes       = 2 << 20 // Bedrock views and serverbound stacks
	maxNodes       = 65536
	maxDepth       = 32
	maxCollection  = 4096
)

var ErrInvalid = errors.New("invalid or oversized Java inventory data")

type reader struct {
	b     []byte
	err   error
	nodes int
	ctx   Context
}

func (r *reader) check(ok bool) {
	if !ok {
		r.err = ErrInvalid
	}
}
func (r *reader) spend(n int) bool {
	r.check(n >= 0 && n <= maxNodes-r.nodes)
	if r.err != nil {
		return false
	}
	r.nodes += n
	return true
}
func (r *reader) take(n int) []byte {
	r.check(n >= 0 && n <= len(r.b))
	if r.err != nil {
		return nil
	}
	b := r.b[:n:n]
	r.b = r.b[n:]
	return b
}
func (r *reader) u8() byte {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}
func (r *reader) flag() bool { b := r.u8(); r.check(b <= 1); return b != 0 }
func (r *reader) i32() int32 {
	if b := r.take(4); b != nil {
		return int32(binary.BigEndian.Uint32(b))
	}
	return 0
}
func (r *reader) float() float32 { return math.Float32frombits(uint32(r.i32())) }
func (r *reader) v() int32 {
	var n uint32
	for i := range 5 {
		b := r.u8()
		if i == 4 {
			r.check(b < 16)
		}
		n |= uint32(b&127) << (7 * i)
		if b < 128 {
			return int32(n)
		}
	}
	r.err = ErrInvalid
	return 0
}
func (r *reader) id() int32 { n := r.v(); r.check(n >= 0); return n }
func (r *reader) count(max int) int {
	n := int(r.id())
	r.check(n <= max)
	if !r.spend(n) {
		return 0
	}
	return n
}
func (r *reader) str() string {
	n := int(r.id())
	r.check(n <= 32767*3)
	b := r.take(n)
	r.check(utf8.Valid(b) && utf8.RuneCount(b) <= 32767)
	return string(b)
}
func appendVar(b []byte, n int32) []byte { return binary.AppendUvarint(b, uint64(uint32(n))) }

// Component retains the original wire value, including any nested patches.
// The network type ID is separate from Data.
type Component struct {
	Type int32
	Data []byte
}
type Stack struct {
	ID, Count int32
	Added     []Component
	Removed   []int32
}

type parsed struct {
	Stack
	fields map[string]any
}

func (s Stack) valid() bool {
	if s.Count == 0 {
		return s.ID == 0 && len(s.Added) == 0 && len(s.Removed) == 0
	}
	return s.Count > 0 && s.Count <= 99 && s.ID > 0 && int(s.ID) < len(table.Items) && len(s.Added) <= len(table.Components) && len(s.Removed) <= len(table.Components)-len(s.Added)
}
func (s Stack) MaxCount() int32 {
	n := lookup(table.Items, s.ID).Max
	if len(s.Added) > len(table.Components) {
		return 0
	}
	for _, a := range s.Added {
		if ComponentName(a.Type) == "minecraft:max_stack_size" && len(a.Data) == 1 && a.Data[0] > 0 && a.Data[0] <= 99 {
			return int32(a.Data[0])
		}
	}
	return n
}

// PreviewOnly marks stacks whose Java data exceeds the Bedrock view budget.
// Retain the original stack for moves and equality checks.
func (s Stack) PreviewOnly() bool {
	if !s.valid() {
		return false
	}
	// Protocol 779 uses one byte for the count, patch counts and component IDs.
	remaining := maxBytes - 4 - len(s.Added) - len(s.Removed)
	if s.ID >= 128 {
		remaining--
	}
	for _, a := range s.Added {
		remaining -= len(a.Data)
		if remaining < 0 {
			return true
		}
	}
	return false
}

type stackFormat byte

const (
	ordinary stackFormat = iota
	template
	cost
	delimited
)

// Decode consumes one clientbound stack. Returned component data belongs to
// the stack. A packet decoder may immediately reuse its input buffer.
func Decode(data []byte) (Stack, int, error) {
	return decode(data, ordinary)
}

// DecodeTemplate consumes an item template with the ID before the count.
func DecodeTemplate(data []byte) (Stack, int, error) { return decode(data, template) }

// DecodeCost consumes a merchant cost, which has no removal count.
func DecodeCost(data []byte) (Stack, int, error) { return decode(data, cost) }

// DecodeDelimited consumes a serverbound stack. Only the outer component
// patch is length-prefixed. Templates nested in a component use normal patches.
func DecodeDelimited(data []byte) (Stack, int, error) { return decode(data, delimited) }
func decode(data []byte, format stackFormat) (Stack, int, error) {
	limit := maxClientbound
	if format == delimited {
		limit = maxBytes
	}
	r := reader{b: data[:min(len(data), limit)]}
	size := len(r.b)
	s := r.stack(0, format, false).Stack
	if r.err != nil {
		return Stack{}, 0, r.err
	}
	s.ownData()
	return s, size - len(r.b), nil
}

func (s Stack) ownData() {
	for i, a := range s.Added {
		s.Added[i].Data = append([]byte(nil), a.Data...)
	}
}

func (r *reader) stack(depth int, format stackFormat, keep bool) parsed {
	var s parsed
	if depth > maxDepth || !r.spend(1) {
		r.err = ErrInvalid
		return s
	}
	if format == template || format == cost {
		s.ID = r.id()
		s.Count = r.id()
		r.check(s.Count > 0)
	} else {
		s.Count = r.id()
		if s.Count == 0 {
			return s
		}
		s.ID = r.id()
	}
	r.check(s.valid())
	adds := r.count(len(table.Components))
	removes := 0
	if format != cost {
		removes = r.count(len(table.Components) - adds)
	}
	if keep {
		s.fields = make(map[string]any, adds)
	}
	var seen [123]bool
	for i := range adds + removes {
		id := r.id()
		if ComponentName(id) == "" || seen[id] || r.err != nil {
			r.err = ErrInvalid
			break
		}
		seen[id] = true
		if i >= adds {
			s.Removed = append(s.Removed, id)
			continue
		}
		var rest []byte
		if format == delimited {
			payload := r.take(int(r.id()))
			rest, r.b = r.b, payload
		}
		b := r.b
		name := short(ComponentName(id))
		value := r.component(name, depth+1)
		if keep {
			s.fields[name] = value
		}
		n := len(b) - len(r.b)
		s.Added = append(s.Added, Component{id, b[:n:n]})
		if format == delimited {
			r.check(len(r.b) == 0)
			r.b = rest
		}
	}
	return s
}

// parse validates caller-supplied stacks too. All components of one item
// share the same work budget, including nested containers.
func (c Context) parse(s Stack) (parsed, error) {
	if !s.valid() {
		return parsed{}, ErrInvalid
	}
	p := parsed{Stack: s}
	var seen [123]bool
	if len(s.Added) > 0 {
		p.fields = make(map[string]any, len(s.Added))
	}
	r := reader{ctx: c}
	remaining := maxClientbound
	for _, a := range s.Added {
		name := short(ComponentName(a.Type))
		remaining -= len(a.Data)
		if remaining < 0 || name == "" || seen[a.Type] {
			return parsed{}, ErrInvalid
		}
		seen[a.Type] = true
		r.b = a.Data
		p.fields[name] = r.component(name, 1)
		if r.err != nil || len(r.b) != 0 {
			return parsed{}, ErrInvalid
		}
	}
	for _, id := range s.Removed {
		if ComponentName(id) == "" || seen[id] {
			return parsed{}, ErrInvalid
		}
		seen[id] = true
	}
	return p, nil
}

// Encode uses Java's clientbound format. EncodeDelimited is the length-prefixed
// variant for serverbound stacks. Neither function accepts Bedrock items.
func Encode(s Stack) ([]byte, error)          { return encode(s, false) }
func EncodeDelimited(s Stack) ([]byte, error) { return encode(s, true) }
func encode(s Stack, delimited bool) ([]byte, error) {
	limit := maxClientbound
	if delimited {
		limit = maxBytes
		if s.PreviewOnly() {
			return nil, ErrInvalid
		}
	}
	if _, err := (Context{}).parse(s); err != nil {
		return nil, err
	}
	b := appendVar(nil, s.Count)
	if s.Count == 0 {
		return b, nil
	}
	b = appendVar(b, s.ID)
	b = appendVar(b, int32(len(s.Added)))
	b = appendVar(b, int32(len(s.Removed)))
	for _, a := range s.Added {
		b = appendVar(b, a.Type)
		if delimited {
			b = appendVar(b, int32(len(a.Data)))
		}
		b = append(b, a.Data...)
	}
	for _, id := range s.Removed {
		b = appendVar(b, id)
	}
	if len(b) > limit {
		return nil, ErrInvalid
	}
	return b, nil
}
