package world

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestCustomBiome(t *testing.T) {
	var b BiomePalette
	c := model.BiomeClimate{Temperature: .1, Downfall: .3, Rain: true, Water: -15}
	r := model.Registries{Biomes: []string{"test:lake", "minecraft:plains", "bad name"}, Climates: map[uint32]model.BiomeClimate{0: c, 1: c, 2: c}}
	if !b.Reconcile(&r) || len(r.CustomBiomes) != 1 || r.CustomBiomes[0] != firstCustomBiome {
		t.Fatal(r)
	}
	var buf bytes.Buffer
	b.Definitions().Marshal(protocol.NewWriter(&buf, 0))
	var got packet.BiomeDefinitionList
	got.Marshal(protocol.NewReader(&buf, 0, true))
	def := got.BiomeDefinitions[len(got.BiomeDefinitions)-1]
	if got.StringList[def.NameIndex] != "test:lake" || def.BiomeID != firstCustomBiome || def.Temperature != c.Temperature || def.Downfall != c.Downfall || !def.Rain || def.MapWaterColour != c.Water {
		t.Fatal(def)
	}
	col := model.Column{Sections: []model.Section{{}}}
	verify(t, mode, col, overworld, r, Encode(col, overworld, r))
	r.Biomes[0], r.Biomes[1] = r.Biomes[1], r.Biomes[0]
	if b.Reconcile(&r) || r.CustomBiomes[1] != firstCustomBiome {
		t.Fatal("lost biome on registry reorder")
	}
	r.Climates[1] = model.BiomeClimate{}
	if b.Reconcile(&r) || len(r.CustomBiomes) != 0 {
		t.Fatal("reused a stale climate")
	}
	r.CustomBiomes = map[uint32]uint16{0: 65535}
	r.Biomes[0] = "test:invalid"
	Encode(col, overworld, r)
}

// The client disconnects while joining if one custom entry is out of range or has a bad name.
func TestCustomBiomeLimits(t *testing.T) {
	regs := model.Registries{Climates: map[uint32]model.BiomeClimate{}}
	for i := range maxCustomBiomes + 8 {
		regs.Biomes = append(regs.Biomes, fmt.Sprintf("test:cave/biome_%d", i))
		regs.Climates[uint32(i)] = model.BiomeClimate{Temperature: -.7, Downfall: 1.2}
	}
	regs.Biomes = append(regs.Biomes, "test:cave_biome_0", "minecraft:from_a_pack", "test:not_finite")
	for i := range 3 {
		regs.Climates[uint32(maxCustomBiomes+8+i)] = model.BiomeClimate{}
	}
	regs.Biomes[0], regs.Biomes[len(regs.Biomes)-3] = regs.Biomes[len(regs.Biomes)-3], regs.Biomes[0]
	regs.Biomes[1], regs.Biomes[len(regs.Biomes)-2] = regs.Biomes[len(regs.Biomes)-2], regs.Biomes[1]
	regs.Biomes[2], regs.Biomes[len(regs.Biomes)-1] = regs.Biomes[len(regs.Biomes)-1], regs.Biomes[2]
	regs.Climates[2] = model.BiomeClimate{Temperature: float32(math.Inf(1))}
	var b BiomePalette
	b.Reconcile(&regs)
	list := b.Definitions()
	seen := map[string]bool{}
	custom, plains := 0, false
	for _, def := range list.BiomeDefinitions {
		name := list.StringList[def.NameIndex]
		plains = plains || name == "minecraft:plains" && def.Depth != 0
		if seen[name] {
			t.Fatal("duplicate", name)
		}
		seen[name] = true
		if def.BiomeID == -1 {
			if !strings.HasPrefix(name, "minecraft:") {
				t.Fatal("the client refuses a short vanilla name beside custom ones", name)
			}
			continue
		}
		custom++
		if def.BiomeID < 30000 || !bedrockBiomeName.MatchString(name) || strings.HasPrefix(name, "minecraft:") || !finite(def.Temperature) {
			t.Fatal(name, def)
		}
		if def.Depth == 0 || def.MapWaterColour == 0 {
			t.Fatal("missing plains defaults", name, def)
		}
	}
	if custom != maxCustomBiomes || !plains || !seen["test:cave_biome_0"] || regs.CustomBiomes[2] != 0 {
		t.Fatal(custom, plains)
	}
}
