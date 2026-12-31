package entity

import (
	"slices"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type enumProperty struct {
	name   string
	values []string
}

var climate = []enumProperty{{"minecraft:climate_variant", []string{"temperate", "warm", "cold"}}}
var properties = map[string][]enumProperty{
	"minecraft:chicken":         climate,
	"minecraft:cow":             climate,
	"minecraft:pig":             climate,
	"minecraft:zombie_nautilus": {{"minecraft:variant", []string{"default", "coral"}}},
	"minecraft:armadillo":       {{"minecraft:armadillo_state", []string{"unrolled", "rolled_up", "rolled_up_peeking", "rolled_up_relaxing", "rolled_up_unrolling"}}},
	"minecraft:copper_golem": {
		{"minecraft:oxidation_level", []string{"unoxidized", "exposed", "weathered", "oxidized"}},
		{"minecraft:chest_interaction", []string{"none", "take", "take_fail", "put", "put_fail"}},
	},
}

// PropertySchemas declares the integer property indices before the first actor spawn.
func PropertySchemas() []packet.Packet {
	out := make([]packet.Packet, 0, len(properties))
	for name, defs := range properties {
		fields := make([]map[string]any, len(defs))
		for i, def := range defs {
			fields[i] = map[string]any{"name": def.name, "type": int32(3), "enum": slices.Clone(def.values)}
		}
		out = append(out, &packet.SyncActorProperty{PropertyData: map[string]any{"type": name, "properties": fields}})
	}
	return out
}

func PropertyIndex(bedrock, key string) (uint32, bool) {
	for i, def := range properties[bedrock] {
		if def.name == key {
			return uint32(i), true
		}
	}
	return 0, false
}
