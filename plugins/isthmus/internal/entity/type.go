// Package entity translates Java protocol 779 actors for Bedrock protocol 2259.
package entity

import (
	"slices"
	"strings"
)

type Serializer byte

func (s Serializer) String() string {
	if int(s) >= len(serializerNames) {
		return "UNKNOWN"
	}
	return serializerNames[s]
}

type Field struct {
	Name       string
	Serializer Serializer
}

func extend(parent []Field, fields ...Field) []Field { return append(slices.Clip(parent), fields...) }

type Type struct {
	ID                               int32
	Java, Bedrock                    string
	Width, Height, EyeHeight, Offset float32
	BoatVariant                      int32 // -1 for other entities
	fields                           []Field
}

const TypeCount = int32(len(types))

func Lookup(id int32) (Type, bool) {
	if id < 0 || id >= TypeCount {
		return Type{}, false
	}
	return types[id], true
}
func (t Type) Field(index byte) (Field, bool) {
	if int(index) >= len(t.fields) {
		return Field{}, false
	}
	return t.fields[index], true
}
func (t Type) name() string { return strings.TrimPrefix(t.Java, "minecraft:") }

var identifiers = map[string]string{
	"end_crystal": "ender_crystal", "experience_orb": "xp_orb", "evoker_fangs": "evocation_fang", "eye_of_ender": "eye_of_ender_signal",
	"firework_rocket": "fireworks_rocket", "fishing_bobber": "fishing_hook", "experience_bottle": "xp_bottle", "lingering_potion": "splash_potion",
	"breeze_wind_charge": "breeze_wind_charge_projectile", "wind_charge": "wind_charge_projectile", "spectral_arrow": "arrow",
	"trident": "thrown_trident", "furnace_minecart": "minecart", "spawner_minecart": "minecart", "giant": "zombie", "zombie_villager": "zombie_villager_v2",
	"zombified_piglin": "zombie_pigman", "tropical_fish": "tropicalfish", "evoker": "evocation_illager", "illusioner": "evocation_illager",
	"villager": "villager_v2", "trader_llama": "llama", "text_display": "armor_stand", "interaction": "armor_stand",
	"block_display": "falling_block", "item_display": "item", "marker": "armor_stand", "mannequin": "player",
	"item_frame": "frame", "glow_item_frame": "glow_frame",
}

func newType(id int32, name string, w, h, eye float32, fields []Field) Type {
	target := identifiers[name]
	if target == "" {
		target = name
	}
	offset := float32(0)
	variant := int32(-1)
	switch target {
	case "player":
		offset = 1.62001
	case "item":
		offset = .125
	case "tnt":
		offset = .49
	}
	if strings.HasSuffix(name, "minecart") {
		offset = .35
	}
	if strings.HasSuffix(name, "_boat") || strings.HasSuffix(name, "_raft") {
		target = "boat"
		if strings.Contains(name, "_chest_") {
			target = "chest_boat"
		}
		offset = .375
		for i, wood := range []string{"oak", "spruce", "birch", "jungle", "acacia", "dark_oak", "mangrove", "bamboo", "cherry", "pale_oak", "poplar"} {
			if strings.HasPrefix(name, wood+"_") {
				variant = int32(i)
				break
			}
		}
	}
	return Type{id, "minecraft:" + name, "minecraft:" + target, w, h, eye, offset, variant, fields}
}

// Mob reports whether the type inherits the Java Mob metadata prefix.
func (t Type) Mob() bool { return len(t.fields) > 15 && t.fields[15].Name == "MOB_FLAGS" }
