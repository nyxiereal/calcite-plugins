package world

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"sync"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// MaxPayload bounds 24 sections with 4096 five-byte hashes, a 1-bit water
// layer and at most 64 distinct two-byte biome IDs per section.
const MaxPayload = 768 << 10

type encoder struct {
	buf     []byte
	n       int
	palette [model.SectionBlocks]uint16
	index   [max(paletteCount, firstCustomBiome+maxCustomBiomes)]uint16 // One-based so that unused entries are zero.
	cells   [model.SectionBlocks]uint16
	water   [128]uint32
	actors  []actorLocation
	tags    actorBuffer
}

var encoders = sync.Pool{New: func() any { return new(encoder) }}

// Encode converts a Java column, clipping or padding it to the Bedrock range.
// Each packet owns its payload and may be queued after Encode returns.
func Encode(col model.Column, dim model.Dimension, regs model.Registries) *packet.LevelChunk {
	return mode.encode(col, dim, regs)
}

// Empty builds an air column with the dimension's default biome.
func Empty(pos model.ChunkPos, dim model.Dimension) *packet.LevelChunk {
	return Encode(model.Column{Pos: pos}, dim, model.Registries{})
}

func (m networkMode) encode(col model.Column, dim model.Dimension, regs model.Registries) *packet.LevelChunk {
	return m.column(col, dim, regs, ActorHooks{})
}

// EncodeWithActors converts a column with session-specific item and skin handlers.
func EncodeWithActors(col model.Column, dim model.Dimension, regs model.Registries, h ActorHooks) *packet.LevelChunk {
	return mode.column(col, dim, regs, h)
}

func (m networkMode) column(col model.Column, dim model.Dimension, regs model.Registries, h ActorHooks) *packet.LevelChunk {
	b := limits(dim)
	e := encoders.Get().(*encoder)
	e.buf = e.buf[:0]
	e.actors = e.actors[:0]
	// Java dimension limits are multiples of 16. Use absolute section Y in v9.
	var sections [64]*model.Section
	var ends [65]int
	count := (b.maxY - b.minY) >> 4
	for i := range count {
		y := b.minY + i*16
		j := (y >> 4) - (dim.MinY >> 4)
		if b.contains(dim, y) && int64(j) < int64(len(col.Sections)) {
			sections[i] = &col.Sections[j]
		}
		e.blocks(sections[i], byte(y>>4), m)
		ends[i+1] = len(e.buf)
	}
	var prev *model.Section
	for i, s := range sections[:count] {
		if i > 0 && (s == prev || s != nil && prev != nil && sameBiomes(s, prev)) {
			e.buf = append(e.buf, 0xff) // Inherit the previous biome storage.
		} else {
			e.biomes(s, regs, b.biome)
		}
		prev = s
	}
	// A zero border count precedes the uncounted network NBT stream.
	e.buf = append(e.buf, 0)
	if len(e.buf) > MaxPayload {
		// Dense extended worlds can exceed the transport limit. Keep all biome
		// storages and drop only whole subchunks and their actors from the top.
		biomes := e.buf[ends[count]:]
		for count > 0 && ends[count]+len(biomes) > MaxPayload {
			count--
		}
		e.buf = append(e.buf[:ends[count]], biomes...)
		for len(e.actors) > 0 && int32(e.actors[len(e.actors)-1].y) >= b.minY+count*16 {
			e.actors = e.actors[:len(e.actors)-1]
		}
	}
	if len(e.actors) > 0 {
		e.writeActors(col, h)
	}
	payload := bytes.Clone(e.buf)
	encoders.Put(e)
	return &packet.LevelChunk{
		Position:      protocol.ChunkPos{col.Pos.X, col.Pos.Z},
		Dimension:     DimensionID(dim),
		SubChunkCount: uint32(count),
		RawPayload:    payload,
	}
}

func (e *encoder) value(id uint32) {
	e.buf = binary.AppendVarint(e.buf, int64(int32(id)))
}

func (e *encoder) add(rid uint16) uint16 {
	if idx := e.index[rid]; idx != 0 {
		return idx - 1
	}
	e.palette[e.n] = rid
	e.n++
	e.index[rid] = uint16(e.n)
	return uint16(e.n - 1)
}

func (e *encoder) blocks(s *model.Section, y byte, m networkMode) {
	e.buf = append(e.buf, 9, 1, y)
	if s == nil {
		e.buf = append(e.buf, 1)
		e.value(m.air())
		return
	}
	layers := len(e.buf) - 2
	wet := false
	width, ids, words := s.Blocks.Storage()
	if len(ids) > 0 {
		// Resolve each palette entry once. Reorder Java y,z,x to Bedrock x,z,y.
		var mapped [256]state
		for i, id := range ids {
			st := lookup(id)
			st.rid = e.add(st.rid)
			mapped[i] = st
		}
		per, mask := 64/width, uint64(1<<width)-1
		j := 0
		for _, word := range words {
			for range min(per, model.SectionBlocks-j) {
				st := mapped[byte(word&mask)]
				word >>= width
				i := (j&15)<<8 | j&240 | j>>8
				e.cells[i] = st.rid
				if st.actor != 0 || st.wet() {
					wet = e.extra(j, i, y, st) || wet
				}
				j++
			}
		}
	} else if width == 0 {
		st := lookup(s.Blocks.At(0))
		e.add(st.rid)
		if st.actor != 0 || st.wet() {
			for j := range model.SectionBlocks {
				wet = e.extra(j, j, y, st) || wet
			}
		}
	} else {
		for j := range model.SectionBlocks {
			st := lookup(s.Blocks.At(j))
			i := (j&15)<<8 | j&240 | j>>8
			e.cells[i] = e.add(st.rid)
			wet = e.extra(j, i, y, st) || wet
		}
	}
	e.storage(m)
	if wet {
		e.buf[layers] = 2
		e.buf = append(e.buf, 3)
		for _, word := range e.water {
			e.buf = binary.LittleEndian.AppendUint32(e.buf, word)
		}
		clear(e.water[:])
		e.value(2)
		e.value(m.air())
		e.value(m.water())
	}
}

func (e *encoder) extra(j, i int, y byte, st state) bool {
	if st.actor != 0 && len(e.actors) < maxActors {
		e.actors = append(e.actors, actorLocation{byte(j), int16(int8(y))*16 + int16(j>>8), st.actor})
	}
	if st.wet() {
		e.water[i>>5] |= 1 << (i & 31)
	}
	return st.wet()
}

func sameBiomes(a, b *model.Section) bool {
	if a.Biomes == b.Biomes {
		return true
	}
	for i := range 64 {
		if a.Biome(i) != b.Biome(i) {
			return false
		}
	}
	return true
}

func (e *encoder) biomes(s *model.Section, regs model.Registries, fallback uint32) {
	if s == nil {
		e.buf = append(e.buf, 1)
		e.value(fallback)
		return
	}
	var cells [64]uint16
	for i := range cells {
		id := s.Biome(i)
		biome := fallback
		if uint64(id) < uint64(len(regs.Biomes)) {
			if mapped, ok := biomeIDs[regs.Biomes[id]]; ok {
				biome = mapped
			} else if rid := regs.CustomBiomes[id]; rid >= firstCustomBiome && rid < firstCustomBiome+maxCustomBiomes {
				biome = uint32(rid)
			}
		}
		cells[i] = e.add(uint16(biome))
	}
	if e.n > 1 {
		for i := range e.cells {
			e.cells[i] = cells[(i&12)<<2|(i>>4)&12|i>>10]
		}
	}
	e.storage(false)
}

// Bedrock packs whole indices in each little-endian word. The only legal
// widths are 0, 1, 2, 3, 4, 5, 6, 8 and 16.
func (e *encoder) storage(m networkMode) {
	n := e.n
	e.n = 0
	width := bits.Len(uint(n - 1))
	if width == 7 {
		width = 8
	} else if width > 8 {
		width = 16
	}
	e.buf = append(e.buf, byte(width<<1|1))
	if width > 0 {
		var word uint32
		shift := 0
		for _, idx := range e.cells {
			word |= uint32(idx) << shift
			shift += width
			if shift+width > 32 {
				e.buf = binary.LittleEndian.AppendUint32(e.buf, word)
				word, shift = 0, 0
			}
		}
		if shift != 0 {
			e.buf = binary.LittleEndian.AppendUint32(e.buf, word)
		}
		e.value(uint32(n))
	}
	for _, rid := range e.palette[:n] {
		e.value(m.id(rid))
		e.index[rid] = 0
	}
}

// Keep per-column work bounded even for a section entirely made of signs.
const maxActors = 4096

type actorLocation struct {
	xz    byte
	y     int16
	index uint16
}

func (e *encoder) writeActors(col model.Column, h ActorHooks) {
	count := min(len(col.BlockEntities), maxActors)
	byPos := make(map[model.BlockPos]model.BlockEntity, count)
	budget := 1 << 20
	for _, be := range col.BlockEntities[:count] {
		if len(be.NBT) <= maxActorBytes && len(be.NBT) <= budget && be.Pos.X>>4 == col.Pos.X && be.Pos.Z>>4 == col.Pos.Z {
			byPos[be.Pos] = be
			budget -= len(be.NBT)
		}
	}
	for _, loc := range e.actors {
		pos := model.BlockPos{X: col.Pos.X*16 + int32(loc.xz&15), Y: int32(loc.y), Z: col.Pos.Z*16 + int32(loc.xz>>4)}
		a := facts.Actors[loc.index]
		var tag compound
		if be, ok := byPos[pos]; ok && a.Type == int(be.Type) {
			if parsed, ok := readActor(be.NBT); ok {
				tag = parsed
			}
		}
		pk := actorPacket(pos, a, tag, h)
		if pk == nil {
			continue
		}
		e.tags.Reset()
		if !writeActor(&e.tags, pk.NBTData) {
			continue
		}
		if len(e.buf)+e.tags.Len() > MaxPayload {
			break
		}
		e.buf = append(e.buf, e.tags.Bytes()...)
	}
}
