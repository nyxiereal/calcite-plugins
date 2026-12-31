package items

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"slices"
	"strings"
	"unicode/utf16"
)

// HashedStack is a container-click prediction, never an item source.
type HashedStack struct {
	ID, Count int32
	Added     []ComponentHash
	Removed   []int32
}
type ComponentHash struct {
	Type int32
	Hash uint32
}

func DecodeHashed(data []byte) (HashedStack, int, error) {
	r := reader{b: data}
	var h HashedStack
	if r.flag() {
		h.ID = r.id()
		h.Count = r.id()
		r.check(h.Count > 0)
		for range r.count(len(table.Components)) {
			h.Added = append(h.Added, ComponentHash{r.id(), uint32(r.i32())})
		}
		for range r.count(len(table.Components)) {
			h.Removed = append(h.Removed, r.id())
		}
	}
	if r.err != nil || !h.valid() {
		return HashedStack{}, 0, ErrInvalid
	}
	return h, len(data) - len(r.b), nil
}
func (h HashedStack) valid() bool {
	if h.Count == 0 {
		return h.ID == 0 && len(h.Added) == 0 && len(h.Removed) == 0
	}
	if h.Count < 1 || h.Count > 99 || JavaName(h.ID) == "" || h.ID == 0 || len(h.Added) > 123 || len(h.Removed) > 123-len(h.Added) {
		return false
	}
	var seen [123]bool
	for _, a := range h.Added {
		if ComponentName(a.Type) == "" || seen[a.Type] {
			return false
		}
		seen[a.Type] = true
	}
	for _, id := range h.Removed {
		if ComponentName(id) == "" || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
func EncodeHashed(h HashedStack) ([]byte, error) {
	if !h.valid() {
		return nil, ErrInvalid
	}
	if h.Count == 0 {
		return []byte{0}, nil
	}
	b := appendVar([]byte{1}, h.ID)
	b = appendVar(b, h.Count)
	b = appendVar(b, int32(len(h.Added)))
	for _, a := range h.Added {
		b = appendVar(b, a.Type)
		b = binary.BigEndian.AppendUint32(b, a.Hash)
	}
	b = appendVar(b, int32(len(h.Removed)))
	for _, id := range h.Removed {
		b = appendVar(b, id)
	}
	return b, nil
}

// ErrNoHash means the codec needs a registry or a saved representation we
// cannot reproduce. Omit the slot prediction and let Java resynchronise it.
var ErrNoHash = errors.New("no prediction for Java component")

func (c Context) Hash(s Stack) (HashedStack, error) {
	if s.PreviewOnly() {
		return HashedStack{}, ErrNoHash
	}
	p, err := c.parse(s)
	if err != nil {
		return HashedStack{}, err
	}
	h := HashedStack{ID: s.ID, Count: s.Count, Removed: slices.Clone(s.Removed)}
	for _, a := range s.Added {
		key := short(ComponentName(a.Type))
		value := c.saved(key, p.fields[key])
		hash, ok := hashValue(value)
		if !ok {
			return HashedStack{}, fmt.Errorf("%w: %s", ErrNoHash, key)
		}
		h.Added = append(h.Added, ComponentHash{a.Type, hash})
	}
	return h, nil
}

var dyeNames = strings.Fields("white orange magenta light_blue yellow lime pink gray light_gray cyan purple blue brown green red black")

func enum(names []string, id int32) any {
	if v := lookup(names, id); v != "" {
		return v
	}
	return nil
}
func list[T any](m map[string]any, key string, s []T) {
	if len(s) == 0 {
		return
	}
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	m[key] = out
}
func (e explosion) saved() map[string]any {
	m := map[string]any{"shape": enum([]string{"small_ball", "large_ball", "star", "creeper", "burst"}, e.shape)}
	list(m, "colors", e.colors)
	list(m, "fade_colors", e.fade)
	if e.trail {
		m["has_trail"] = true
	}
	if e.twinkle {
		m["has_twinkle"] = true
	}
	return m
}

func (c Context) template(p parsed) any {
	m := map[string]any{"id": JavaName(p.ID)}
	if p.Count != 1 {
		m["count"] = p.Count
	}
	patch := map[string]any{}
	for k, v := range p.fields {
		patch["minecraft:"+k] = c.saved(k, v)
	}
	for _, id := range p.Removed {
		patch["!"+ComponentName(id)] = map[string]any{}
	}
	if len(patch) > 0 {
		m["components"] = patch
	}
	return m
}

// HashOps sees the persistent codec's values, not the stream bytes. An
// unresolved holder or unimplemented conversion must not become a guessed ID.
func (c Context) saved(key string, value any) any {
	switch v := value.(type) {
	case tracker:
		out := map[string]any{}
		if t := v.target; t.Dimension != "" {
			var pos []byte
			for _, n := range []int32{t.X, t.Y, t.Z} {
				pos = binary.BigEndian.AppendUint32(pos, uint32(n))
			}
			out["target"] = map[string]any{"dimension": t.Dimension, "pos": array{11, pos}}
		}
		if !v.tracked {
			out["tracked"] = false
		}
		return out
	case int32:
		switch key {
		case "max_stack_size", "max_damage", "damage", "repair_cost", "map_id", "ominous_bottle_amplifier", "dyed_color":
			return v
		case "rarity":
			return enum([]string{"common", "uncommon", "rare", "epic"}, v)
		case "dye", "base_color", "wolf/collar", "tropical_fish/base_color", "tropical_fish/pattern_color", "cat/collar", "sheep/color", "shulker/color", "cushion/color":
			return enum(dyeNames, v)
		case "villager_food":
			return map[string]any{"nutrition": v}
		case "enchantable":
			return map[string]any{"value": v}
		}
	case holder:
		if v.id >= 0 && v.name != "" {
			return v.name
		}
	case []stew:
		var out []any
		for _, e := range v {
			if e.name == "" {
				return nil
			}
			m := map[string]any{"id": "minecraft:" + e.name}
			if e.ticks != 160 {
				m["duration"] = e.ticks
			}
			out = append(out, m)
		}
		return out
	case book:
		m := map[string]any{}
		if key == "written_book_content" {
			title := map[string]any{"raw": v.title}
			if v.filteredTitle != nil {
				title["filtered"] = v.filteredTitle
			}
			m["title"] = title
			m["author"] = v.author
			if v.generation != 0 {
				m["generation"] = v.generation
			}
			if v.resolved {
				m["resolved"] = true
			}
		}
		if len(v.pages) > 0 {
			var pages []any
			for i, page := range v.pages {
				p := map[string]any{"raw": page}
				if filtered := v.filtered[i]; filtered != nil {
					p["filtered"] = filtered
				}
				pages = append(pages, p)
			}
			m["pages"] = pages
		}
		return m
	case []enchantment:
		m := map[string]any{}
		for _, e := range v {
			name := lookup(c.Enchantments, e.id)
			if name == "" {
				return nil
			}
			m[name] = e.level
		}
		return m
	case trim:
		if v.material.id >= 0 && v.pattern.id >= 0 && v.material.name != "" && v.pattern.name != "" {
			return map[string]any{"material": v.material.name, "pattern": v.pattern.name}
		}
	case []layer:
		var layers []any
		for _, l := range v {
			if l.pattern.id < 0 || l.pattern.name == "" {
				return nil
			}
			layers = append(layers, map[string]any{"pattern": l.pattern.name, "color": enum(dyeNames, l.color)})
		}
		return layers
	case ModelData:
		m := map[string]any{}
		list(m, "floats", v.Floats)
		list(m, "flags", v.Flags)
		list(m, "strings", v.Strings)
		list(m, "colors", v.Colors)
		return m
	case explosion:
		return v.saved()
	case fireworks:
		m := map[string]any{}
		if v.flight != 0 {
			m["flight_duration"] = int8(v.flight)
		}
		if len(v.list) != 0 {
			var out []any
			for _, e := range v.list {
				out = append(out, e.saved())
			}
			m["explosions"] = out
		}
		return m
	case potion:
		if len(v.effects) > 0 {
			return nil
		}
		m := map[string]any{}
		if v.id >= 0 {
			m["potion"] = lookup(table.Potions, v.id)
		}
		if v.color != nil {
			m["custom_color"] = *v.color
		}
		if v.name != "" {
			m["custom_name"] = v.name
		}
		return m
	case parsed:
		return c.template(v)
	case []parsed:
		if key == "pot_decorations" {
			m := map[string]any{}
			for i, side := range []string{"back", "left", "right", "front"} {
				if v[i].Count > 0 {
					m[side] = c.template(v[i])
				}
			}
			return m
		}
		var entries []any
		for i, p := range v {
			if p.Count == 0 {
				continue
			}
			t := c.template(p)
			if key == "container" {
				t = map[string]any{"slot": int32(i), "item": t}
			}
			entries = append(entries, t)
		}
		return entries
	case bool, float32, string, map[string]any, []any, array:
		return v
	}
	return nil
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// HashOps.CRC32C_INSTANCE writes little-endian primitives. Container clicks
// put the resulting hash on the network as a big-endian int.
func hashValue(v any) (uint32, bool) {
	le := binary.LittleEndian
	var b []byte
	switch x := v.(type) {
	case int8:
		b = []byte{6, byte(x)}
	case int16:
		b = le.AppendUint16([]byte{7}, uint16(x))
	case int32:
		b = le.AppendUint32([]byte{8}, uint32(x))
	case int64:
		b = le.AppendUint64([]byte{9}, uint64(x))
	case float32:
		b = le.AppendUint32([]byte{10}, math.Float32bits(x))
	case float64:
		b = le.AppendUint64([]byte{11}, math.Float64bits(x))
	case string:
		units := utf16.Encode([]rune(x))
		b = le.AppendUint32([]byte{12}, uint32(len(units)))
		for _, u := range units {
			b = le.AppendUint16(b, u)
		}
	case bool:
		b = []byte{13, 0}
		if x {
			b[1] = 1
		}
	case array:
		width := map[byte]int{7: 1, 11: 4, 12: 8}[x.kind]
		if width == 0 || len(x.data)%width != 0 {
			return 0, false
		}
		start := map[byte]byte{7: 14, 11: 16, 12: 18}[x.kind]
		b = []byte{start}
		for i := 0; i < len(x.data); i += width {
			for j := width - 1; j >= 0; j-- {
				b = append(b, x.data[i+j])
			}
		}
		b = append(b, start+1)
	case []any:
		b = []byte{4}
		for _, value := range x {
			h, ok := hashValue(value)
			if !ok {
				return 0, false
			}
			b = le.AppendUint32(b, h)
		}
		b = append(b, 5)
	case map[string]any:
		entries := make([]uint64, 0, len(x))
		for k, value := range x {
			kh, _ := hashValue(k)
			vh, ok := hashValue(value)
			if !ok {
				return 0, false
			}
			entries = append(entries, uint64(kh)<<32|uint64(vh))
		}
		slices.Sort(entries)
		b = []byte{2}
		for _, p := range entries {
			b = le.AppendUint32(b, uint32(p>>32))
			b = le.AppendUint32(b, uint32(p))
		}
		b = append(b, 3)
	default:
		return 0, false
	}
	return crc32.Checksum(b, castagnoli), true
}
