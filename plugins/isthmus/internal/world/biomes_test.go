package world

import (
	"bytes"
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
