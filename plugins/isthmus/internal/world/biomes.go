package world

import (
	"regexp"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Keep IDs below the palette index limit shared with the block encoder.
const (
	firstCustomBiome = 20000
	maxCustomBiomes  = 512
)

var biomeName = regexp.MustCompile(`^[a-z0-9_.-]+:[a-z0-9_./-]+$`)

// BiomePalette keeps an ID stable across Java reconnects for one Bedrock client.
type BiomePalette struct {
	ids         map[string]uint16
	definitions []customBiome
}

type customBiome struct {
	name    string
	climate model.BiomeClimate
}

// Reconcile updates the Java ID lookup. If it returns true the client needs a new list.
func (b *BiomePalette) Reconcile(regs *model.Registries) bool {
	regs.CustomBiomes = nil
	if len(regs.Climates) == 0 {
		return false
	}
	if b.ids == nil {
		b.ids = make(map[string]uint16)
	}
	before := len(b.definitions)
	for i, name := range regs.Biomes {
		climate, ok := regs.Climates[uint32(i)]
		if !ok || len(name) > 256 || !biomeName.MatchString(name) {
			continue
		}
		if _, vanilla := biomeIDs[name]; vanilla {
			continue
		}
		id, exists := b.ids[name]
		if !exists {
			if len(b.definitions) == maxCustomBiomes {
				continue
			}
			id = firstCustomBiome + uint16(len(b.definitions))
			b.ids[name] = id
			b.definitions = append(b.definitions, customBiome{name, climate})
		} else if b.definitions[id-firstCustomBiome].climate != climate {
			// A client may still hold chunks encoded with the original definition.
			continue
		}
		if regs.CustomBiomes == nil {
			regs.CustomBiomes = make(map[uint32]uint16)
		}
		regs.CustomBiomes[uint32(i)] = id
	}
	return len(b.definitions) != before
}

func (b *BiomePalette) Definitions() *packet.BiomeDefinitionList {
	list := BiomeDefinitions()
	if len(b.definitions) == 0 {
		return list
	}
	var plains protocol.BiomeDefinition
	for _, def := range list.BiomeDefinitions {
		if list.StringList[def.NameIndex] == "minecraft:plains" {
			plains = def
			break
		}
	}
	for i, v := range b.definitions {
		c := v.climate
		d := protocol.BiomeDefinition{NameIndex: int16(len(list.StringList)), BiomeID: int16(firstCustomBiome + i),
			Temperature: c.Temperature, Downfall: c.Downfall, Rain: c.Rain, FoliageSnow: plains.FoliageSnow,
			Depth: plains.Depth, Scale: plains.Scale, MapWaterColour: plains.MapWaterColour}
		if c.Water != 0 {
			d.MapWaterColour = c.Water
		}
		list.StringList = append(list.StringList, v.name)
		list.BiomeDefinitions = append(list.BiomeDefinitions, d)
	}
	return list
}
