package model

import (
	"math/bits"
	"slices"
)

// Palette stores a single value inline. Its zero value is an air section.
type Palette struct {
	single uint32
	data   *packed
}

type packed struct {
	ids        []uint32
	words      []uint64
	width, per int
}

func Uniform(id uint32) Palette { return Palette{single: id} }

// Packed takes ownership of checked Java words, low bits first, with padding
// at the top of each word. With no palette IDs, values are direct registry IDs.
func Packed(width int, ids []uint32, words []uint64) Palette {
	return Palette{data: &packed{ids, words, width, 64 / width}}
}

// Storage returns read-only views for bulk conversion. A zero width is uniform.
func (p Palette) Storage() (width int, ids []uint32, words []uint64) {
	if d := p.data; d != nil {
		return d.width, d.ids, d.words
	}
	return 0, nil, nil
}

func (p Palette) Bytes() int {
	if p.data == nil {
		return 0
	}
	return 64 + 4*cap(p.data.ids) + 8*cap(p.data.words)
}

func (p Palette) At(i int) uint32 {
	d := p.data
	if d == nil {
		return p.single
	}
	v := uint32(d.words[i/d.per]>>((i%d.per)*d.width)) & (1<<d.width - 1)
	if len(d.ids) > 0 {
		return d.ids[v]
	}
	return v
}

func (d *packed) put(i int, v uint32) {
	shift := (i % d.per) * d.width
	word := &d.words[i/d.per]
	*word = *word&^((uint64(1)<<d.width-1)<<shift) | uint64(v)<<shift
}

func (p *Palette) Set(i int, id uint32) {
	if p.At(i) == id {
		return
	}
	d := p.data
	if d == nil {
		*p = Packed(4, []uint32{p.single, id}, make([]uint64, SectionBlocks/16))
		p.data.put(i, 1)
		return
	}
	if len(d.ids) > 0 {
		if j := slices.Index(d.ids, id); j >= 0 {
			d.put(i, uint32(j))
			return
		}
		if len(d.ids) < 256 {
			if len(d.ids) == 1<<d.width {
				p.widen(d.width+1, false)
				d = p.data
			}
			d.ids = append(d.ids, id)
			d.put(i, uint32(len(d.ids)-1))
			return
		}
	}
	// Java switches to direct IDs after eight bits of palette indexes.
	if len(d.ids) > 0 || bits.Len32(id) > d.width {
		width := 16
		if id > 65535 || slices.ContainsFunc(d.ids, func(x uint32) bool { return x > 65535 }) {
			width = 32
		}
		p.widen(width, true)
	}
	p.data.put(i, id)
}

func (p *Palette) widen(width int, direct bool) {
	d := p.data
	per := 64 / width
	ids := d.ids
	if direct {
		ids = nil
	}
	next := Packed(width, ids, make([]uint64, (SectionBlocks+per-1)/per))
	// Copy indexes when widening an indirect palette. Only direct storage needs IDs.
	old := *d
	if !direct {
		old.ids = nil
	}
	src := Palette{data: &old}
	for j := range SectionBlocks {
		next.data.put(j, src.At(j))
	}
	*p = next
}
