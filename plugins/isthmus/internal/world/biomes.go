package world

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The client disconnects with "InitialConnection-90" on a custom ID outside 30000 to 65534.
// The definition and the encoder also need them below 32768.
const (
	firstCustomBiome = 30000
	maxCustomBiomes  = 512
)

var (
	biomeName        = regexp.MustCompile(`^[a-z0-9_.-]+:[a-z0-9_./-]+$`)
	bedrockBiomeName = regexp.MustCompile(`^[a-z0-9_.-]+:[a-z0-9_.-]+$`)
)

// clientBiomeName hashes names with slashes. Replacing the slash could make two names equal.
func clientBiomeName(name string) string {
	if bedrockBiomeName.MatchString(name) && !strings.HasPrefix(name, "minecraft:") && !strings.HasPrefix(name, "isthmus:") {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return "isthmus:" + hex.EncodeToString(sum[:16])
}

func finite(v float32) bool { return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) }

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
		if !ok || !finite(climate.Temperature) || !finite(climate.Downfall) || len(name) > 256 || !biomeName.MatchString(name) {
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
	// Beside custom biomes the client only takes vanilla ones by their full names. Some short names
	// are also tags, so add the full ones instead of changing them.
	list.StringList = slices.Clone(list.StringList)
	list.BiomeDefinitions = slices.Clone(list.BiomeDefinitions)
	for i := range list.BiomeDefinitions {
		def := &list.BiomeDefinitions[i]
		name := list.StringList[def.NameIndex]
		def.NameIndex = int16(len(list.StringList))
		list.StringList = append(list.StringList, "minecraft:"+name)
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
		list.StringList = append(list.StringList, clientBiomeName(v.name))
		list.BiomeDefinitions = append(list.BiomeDefinitions, d)
	}
	return list
}
