package world

import (
	"bytes"
	"encoding/binary"
	"maps"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/df-mc/dragonfly/server/block/cube"
	dragonfly "github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var overworld = model.Dimension{Name: "minecraft:overworld", MinY: -64, Height: 384}
var registry = model.Registries{Biomes: []string{"minecraft:plains", "minecraft:ocean", "minecraft:desert", "minecraft:forest", "custom:unknown"}}

// Dragonfly decodes network palette values verbatim, but supplies its own
// air ID for an absent second layer. In hash mode this must be the air hash.
type decoderRegistry struct {
	chunk.BlockRegistry
	air uint32
}

func (r decoderRegistry) AirRuntimeID() uint32 { return r.air }

func verify(t *testing.T, m networkMode, col model.Column, dim model.Dimension, regs model.Registries, pk *packet.LevelChunk) {
	t.Helper()
	br := dragonfly.DefaultBlockRegistry
	br.Finalize()
	network := func(rid uint32) uint32 {
		if !m {
			return rid
		}
		hash, ok := br.RuntimeIDToHash(rid)
		if !ok {
			t.Fatalf("invalid runtime ID %d", rid)
		}
		return hash
	}
	air := network(br.AirRuntimeID())
	water := network(14898)
	r, def := cube.Range{-64, 319}, uint32(1)
	if dim.Overworld.MaxY > 320 {
		r = cube.Range{-512, 511}
	}
	switch dim.Name {
	case "minecraft:the_nether":
		r, def = cube.Range{0, 127}, 8
		if dim.NetherRoof {
			r[1] = 255
		}
	case "minecraft:the_end":
		r, def = cube.Range{0, 255}, 9
	}
	if pk.Position != (protocol.ChunkPos{col.Pos.X, col.Pos.Z}) || pk.Dimension != DimensionID(dim) || pk.SubChunkCount != uint32((r[1]-r[0]+1)/16) || len(pk.RawPayload) > MaxPayload || pk.CacheEnabled {
		t.Fatal("invalid LevelChunk header or size")
	}
	buf := bytes.NewBuffer(pk.RawPayload)
	decoded, err := chunk.NetworkDecodeBuffer(decoderRegistry{br, air}, buf, int(pk.SubChunkCount), r)
	if err != nil {
		t.Fatal(err)
	}
	readActors(t, buf)
	for y := r[0]; y <= r[1]; y++ {
		offset := y - int(dim.MinY)
		var s *model.Section
		if offset >= 0 && offset < int(dim.Height) && offset/16 < len(col.Sections) {
			s = &col.Sections[offset/16]
		}
		for z := uint8(0); z < 16; z++ {
			for x := uint8(0); x < 16; x++ {
				var id uint32
				biome := def
				if s != nil {
					id = s.Blocks.At((offset%16)*256 + int(z)*16 + int(x))
					b := s.Biome((offset%16)/4*16 + int(z/4)*4 + int(x/4))
					if uint64(b) < uint64(len(regs.Biomes)) {
						if mapped, ok := biomeIDs[regs.Biomes[b]]; ok {
							biome = mapped
						} else if custom, ok := regs.CustomBiomes[b]; ok {
							biome = uint32(custom)
						}
					}
				}
				primary, extra := network(1826), air
				if id < stateCount {
					st := states[id]
					primary = network(uint32(st.rid))
					if st.flags&4 != 0 {
						extra = water
					}
				}
				block, layer, bio := decoded.Block(x, int16(y), z, 0), decoded.Block(x, int16(y), z, 1), decoded.Biome(x, int16(y), z)
				if block != primary || layer != extra || bio != biome {
					t.Fatalf("at %d %d %d state %d got %d/%d biome %d, want %d/%d biome %d", x, y, z, id, block, layer, bio, primary, extra, biome)
				}
			}
		}
	}
}

func TestAllStates(t *testing.T) {
	col := model.Column{Pos: model.ChunkPos{X: -20, Z: 71}, Sections: make([]model.Section, 24)}
	regs := model.Registries{Biomes: slices.Sorted(maps.Keys(biomeIDs))}
	for i := range col.Sections {
		s := &col.Sections[i]
		for j := range 64 {
			s.Biomes.Set(biomeIndex(j), uint32((i+j)%len(regs.Biomes)))
		}
		if i == 23 {
			continue
		}

		for j := range model.SectionBlocks {
			if i < 10 {
				s.Blocks.Set(j, uint32(i*4096+j))
			} else {
				// Include every supported palette width and an explicit all-air array.
				s.Blocks.Set(j, uint32(j%(1<<(i-10))))
			}
		}
	}
	col.Sections[22].Blocks.Set(0, math.MaxUint32)
	col.Sections[22].Biomes.Set(biomeIndex(0), math.MaxUint32)
	for _, m := range []networkMode{true, false} {
		verify(t, m, col, overworld, regs, m.encode(col, overworld, regs))
	}
}

func TestDimensions(t *testing.T) {
	for _, dim := range []model.Dimension{
		{Name: "custom:tall", MinY: -2048, Height: 4096},
		{Name: "custom:tall", MinY: -2048, Height: 4096, Overworld: model.HeightRange{MinY: -2048, MaxY: 2048}},
		{Name: "minecraft:the_nether", Height: 256},
		{Name: "minecraft:the_nether", Height: 256, NetherRoof: true},
		{Name: "minecraft:the_end", Height: 256},
		{Name: "custom:short", MinY: -16, Height: 32},
	} {
		col := model.Column{Sections: make([]model.Section, dim.Height/16)}
		for i := range col.Sections {
			s := &col.Sections[i]

			s.Blocks.Set(0, uint32(i+1))
			s.Blocks.Set(4095, 16002)
			s.Biomes.Set(biomeIndex(1), uint32(i%5))
		}
		verify(t, mode, col, dim, registry, Encode(col, dim, registry))
		verify(t, mode, model.Column{}, dim, registry, Empty(model.ChunkPos{}, dim))
	}
}

func TestConcurrentOwnership(t *testing.T) {
	col := terrain()
	pk := Encode(col, overworld, registry)
	expected := bytes.Clone(pk.RawPayload)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 8 {
				second := Encode(col, overworld, registry)
				if !bytes.Equal(expected, second.RawPayload) {
					t.Error("wrong concurrent payload")
					return
				}
				clear(second.RawPayload)
				_ = BlockUpdate(model.BlockChange{State: 16002}, overworld)
			}
		})
	}
	wg.Wait()
	if !bytes.Equal(pk.RawPayload, expected) {
		t.Error("payload changed after reuse")
	}
}

func FuzzColumn(f *testing.F) {
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0x82, 0x3e, 0, 0, 1, 0, 0, 0})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		s := model.Section{}
		for i := 0; i < model.SectionBlocks && len(data) >= 4; i++ {
			id := binary.LittleEndian.Uint32(data)
			s.Blocks.Set(i, id)
			s.Biomes.Set(biomeIndex(i%64), id)
			data = data[4:]
		}
		col := model.Column{Sections: []model.Section{s}}
		verify(t, mode, col, overworld, registry, Encode(col, overworld, registry))
	})
}

// A synthetic hillside with caves, ores, a shoreline, some trees and mixed biomes.
func terrain() model.Column {
	col := model.Column{Sections: make([]model.Section, 24)}
	for i := range 10 {
		s := &col.Sections[i]

		for j := range 64 {
			s.Biomes.Set(biomeIndex(j), []uint32{1, 0, 0, 3}[j%4])
		}
		for j := range model.SectionBlocks {
			x, y, z := j%16, i*16+j/256-64, j/16%16
			h := 57 + x + z/3
			var id uint32
			switch {
			case y == -64:
				id = 88
			case y > h && y <= 62:
				id = 89
			case x == 10 && z == 7 && y > h && y <= h+5:
				id = 140
			case x >= 8 && x <= 12 && z >= 5 && z <= 9 && y > h+3 && y <= h+6:
				id = 294
			case y > h:
				continue
			case y == h && y < 63:
				id = 121
			case y == h:
				id = 9
			case y >= h-3:
				id = 10
			case (x*x+z*3+y*y/4)%89 < 6:
				continue
			case (j*17+i)%131 == 0:
				id = 136
			case y < 0:
				id = 35891
			default:
				id = 1
			}
			s.Blocks.Set(j, id)
		}
	}
	return col
}

func BenchmarkOverworld(b *testing.B) {
	col := terrain()
	b.ReportAllocs()
	size := len(Encode(col, overworld, registry).RawPayload)
	for b.Loop() {
		Encode(col, overworld, registry)
	}
	b.ReportMetric(float64(size), "payload-B")
}

func TestDenseColumn(t *testing.T) {
	var blocks [4096]uint32
	seen := map[uint16]bool{}
	for id, s := range states {
		if seen[s.rid] || binary.PutVarint(make([]byte, 5), int64(int32(hashes[s.rid]))) != 5 {
			continue
		}
		blocks[len(seen)] = uint32(id)
		seen[s.rid] = true
		if len(seen) == len(blocks) {
			break
		}
	}
	if len(seen) != 4096 {
		t.Fatal("need 4096 distinct five-byte IDs")
	}
	regs := model.Registries{Biomes: slices.Sorted(maps.Keys(biomeIDs))}
	col := model.Column{Sections: make([]model.Section, 24)}
	for i := range col.Sections {
		s := &col.Sections[i]
		for j, id := range blocks {
			s.Blocks.Set(j, id)
		}
		for j := range 64 {
			s.Biomes.Set(biomeIndex(j), uint32((i+j)%len(regs.Biomes)))
		}
	}
	pk := networkMode(true).encode(col, overworld, regs)
	if len(pk.RawPayload) < 750<<10 {
		t.Fatalf("expected a near-limit payload, got %d bytes", len(pk.RawPayload))
	}
	verify(t, true, col, overworld, regs, pk)
	dim := model.Dimension{MinY: -512, Height: 1024, Overworld: model.HeightRange{MinY: -512, MaxY: 512}}
	for len(col.Sections) < 64 {
		col.Sections = append(col.Sections, col.Sections[len(col.Sections)%24])
	}
	pk = Encode(col, dim, regs)
	if len(pk.RawPayload) > MaxPayload || pk.SubChunkCount >= 64 || pk.SubChunkCount == 0 {
		t.Fatal(len(pk.RawPayload), pk.SubChunkCount)
	}
	buf := bytes.NewBuffer(pk.RawPayload)
	if _, err := chunk.NetworkDecodeBuffer(decoderRegistry{dragonfly.DefaultBlockRegistry, mode.air()}, buf, int(pk.SubChunkCount), cube.Range{-512, 511}); err != nil {
		t.Fatal(err)
	}
	readActors(t, buf)
}

func readActors(t *testing.T, buf *bytes.Buffer) []compound {
	t.Helper()
	if border, err := buf.ReadByte(); err != nil || border != 0 {
		t.Fatal("missing border count")
	}
	var out []compound
	for buf.Len() > 0 {
		var tag compound
		if err := nbt.NewDecoder(buf).Decode(&tag); err != nil {
			t.Fatal(err)
		}
		if str(tag["id"]) == "" || len(out) >= maxActors {
			t.Fatal("bad actor stream")
		}
		out = append(out, tag)
	}
	return out
}

func biomeIndex(i int) int { return (i>>4)*1024 + ((i>>2)&3)*64 + (i&3)*4 + 0x222 }

func TestExtendedDimensionData(t *testing.T) {
	if DimensionData(model.HeightRange{}) != nil {
		t.Fatal("overrode vanilla dimensions")
	}
	defs := DimensionData(model.HeightRange{MinY: -2048, MaxY: 480})
	if len(defs) != 1 || defs[0].MinimumY != -512 || defs[0].HeightRange != 992 || defs[0].DimensionType != 3 {
		t.Fatal(defs)
	}
}
