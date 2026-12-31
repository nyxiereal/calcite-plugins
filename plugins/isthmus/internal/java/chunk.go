package java

import (
	"encoding/binary"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

// The 26.4.1 blocks report ends at state 37839. State 0 is air.
const blockStates = 37840

func (r *reader) palette(limit int) model.Palette {
	width := int(r.u8())
	if width > 16 || limit < 1 {
		r.check(false)
		return model.Palette{}
	}
	if width == 0 {
		id := uint32(r.varint())
		r.check(id < uint32(limit))
		return model.Uniform(id)
	}
	var ids []uint32
	if width <= 8 {
		n := r.count(1 << width)
		r.check(n > 0)
		ids = make([]uint32, n)
		for i := range ids {
			ids[i] = uint32(r.varint())
			r.check(ids[i] < uint32(limit))
		}
		limit = n
	}
	per := 64 / width
	count := (model.SectionBlocks + per - 1) / per
	raw := r.take(count * 8)
	if r.err != nil {
		return model.Palette{}
	}
	words := make([]uint64, count)
	mask := uint64(1<<width) - 1
	for i := range words {
		v := binary.BigEndian.Uint64(raw[8*i:])
		words[i] = v
		// Check palette references without materialising a second array.
		if v != 0 && uint64(limit) <= mask {
			for range min(per, model.SectionBlocks-i*per) {
				if v&mask >= uint64(limit) {
					r.check(false)
					return model.Palette{}
				}
				v >>= width
			}
		}
	}
	if len(ids) == 1 {
		return model.Uniform(ids[0])
	}
	return model.Packed(width, ids, words)
}

func (r *reader) column(height int32, biomeCount int) (*model.Column, error) {
	if height <= 0 || height > 4096 || height%16 != 0 {
		return nil, errInvalid
	}
	c := &model.Column{Pos: model.ChunkPos{X: r.i32(), Z: r.i32()}}
	for range r.count(16) {
		r.varint()
		r.take(8 * r.count(256))
	}
	data := reader{b: r.blob(2 << 20)}
	if r.err != nil {
		return nil, r.err
	}
	c.Sections = make([]model.Section, height/16)

	for i := range c.Sections {
		section := &c.Sections[i]
		nonAir, fluids := data.u16(), data.u16()
		data.check(nonAir <= 4096 && fluids <= 4096)
		section.Blocks = data.palette(blockStates)
		section.Biomes = data.palette(biomeCount)
		if data.err != nil {
			return nil, data.err
		}
	}
	if err := data.done(); err != nil {
		return nil, err
	}
	n := r.count(len(r.b) / 5)
	r.check(n <= len(r.b)/5)
	if r.err != nil {
		return nil, r.err
	}
	c.BlockEntities = make([]model.BlockEntity, min(n, len(c.Sections)*model.SectionBlocks))
	for i := range n {
		xz := r.u8()
		pos := model.BlockPos{X: c.Pos.X*16 + int32(xz>>4), Y: int32(int16(r.u16())), Z: c.Pos.Z*16 + int32(xz&15)}
		if i < len(c.BlockEntities) {
			c.BlockEntities[i] = r.blockEntity(pos)
		} else {
			r.varint()
			r.nodes = 0
			r.nbt(false)
		}
		if r.err != nil {
			return nil, r.err
		}
	}
	layers := len(c.Sections) + 2
	for range 4 {
		r.blob((layers + 7) / 8)
	}
	for range 2 {
		for range r.count(layers) {
			r.blob(2048)
		}
	}
	return c, r.done()
}

func (r *reader) blockEntity(pos model.BlockPos) model.BlockEntity {
	kind := uint32(r.varint())
	r.check(kind < 49) // 26.4.1 block_entity_type registry
	// A chunk may send TAG_End instead of a compound. Preserve the tag ID in either case.
	data := r.b
	r.check(len(data) > 0 && (data[0] == 0 || data[0] == 10))
	r.nodes = 0
	r.nbt(false)
	size := len(data) - len(r.b)
	r.check(size <= 2<<20)
	if r.err != nil {
		return model.BlockEntity{}
	}
	return model.BlockEntity{Pos: pos, Type: kind, NBT: append([]byte(nil), data[:size]...)}
}

func (r *reader) blockPos() model.BlockPos {
	pos := r.i64()
	return model.BlockPos{X: int32(pos >> 38), Y: int32(pos << 52 >> 52), Z: int32(pos << 26 >> 38)}
}

func (r *reader) blocks(single bool) Blocks {
	if single {
		p := r.blockPos()
		state := uint32(r.varint())
		r.check(state < blockStates)
		return Blocks{Changes: []model.BlockChange{{Pos: p, State: state}}}
	}
	pos := r.i64()
	x, y, z := int32(pos>>42)*16, int32(pos<<44>>44)*16, int32(pos<<22>>42)*16
	changes := make([]model.BlockChange, r.count(4096))
	for i := range changes {
		v := r.variable(64)
		r.check(v>>12 < blockStates)
		p := model.BlockPos{X: x + int32(v>>8&15), Y: y + int32(v&15), Z: z + int32(v>>4&15)}
		changes[i] = model.BlockChange{Pos: p, State: uint32(v >> 12)}
	}
	return Blocks{Changes: changes}
}
