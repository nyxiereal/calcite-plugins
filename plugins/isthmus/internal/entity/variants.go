package entity

import (
	"github.com/google/uuid"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

func index(key string, keys ...string) int32 {
	for i, k := range keys {
		if k == key {
			return int32(i)
		}
	}
	return 0
}
func pick(id int32, values ...int32) int32 {
	if id < 0 || int(id) >= len(values) {
		return 0
	}
	return values[id]
}
func (s *State) variants(c Context, v *Snapshot) {
	name := s.Type.name()
	m := v.Metadata
	set := func(i uint8, on bool) {
		if on {
			flag(m, i, true)
		}
	}
	property := func(key string, value int32) {
		if c.PropertyIndex != nil {
			if id, ok := c.PropertyIndex(v.Identifier, "minecraft:"+key); ok {
				v.Properties.IntegerProperties = append(v.Properties.IntegerProperties, p.IntegerEntityProperty{Index: id, Value: value})
			}
		}
	}
	b := s.integer("FLAGS")
	variant := s.integer("VARIANT")
	key := c.registry(name+"_variant", variant)
	if id, ok := s.data["SOUND_VARIANT"].(int32); ok {
		v.SoundVariant = c.registry(name+"_sound_variant", id)
	}
	switch name {
	case "cat", "wolf", "parrot", "nautilus", "zombie_nautilus":
		set(p.EntityDataFlagSitting, b&1 != 0)
		set(p.EntityDataFlagAngry, b&2 != 0)
		set(p.EntityDataFlagTamed, b&4 != 0)
		m[p.EntityDataKeyOwner] = int64(0)
		if id, ok := s.data["OWNERUUID"].(uuid.UUID); ok && c.Owner != nil {
			m[p.EntityDataKeyOwner] = c.Owner(id)
		}
		if name == "cat" || name == "wolf" {
			collar, ok := s.data["COLLAR_COLOR"].(int32)
			if !ok {
				collar = 14
			}
			if b&4 == 0 {
				collar = 0
			}
			m[p.EntityDataKeyColorIndex] = byte(collar & 15)
		}
	case "horse", "zombie_horse", "skeleton_horse", "donkey", "mule", "llama", "trader_llama", "camel", "camel_husk":
		set(p.EntityDataFlagTamed, b&2 != 0 || name == "camel" || name == "camel_husk")
		set(p.EntityDataFlagEating, b&16 != 0)
		set(p.EntityDataFlagStanding, b&32 != 0)
		horseFlags := int32(0)
		if b&64 != 0 {
			horseFlags = 128
		} else if b&16 != 0 {
			horseFlags = 32
		}
		m[p.EntityDataKeyHorseFlags] = horseFlags
	}
	switch name {
	case "cat":
		variant = index(key, "white", "black", "red", "siamese", "british_shorthair", "calico", "persian", "ragdoll", "tabby", "all_black", "jellie")
	case "wolf":
		variant = index(key, "pale", "ashen", "black", "chestnut", "rusty", "snowy", "spotted", "striped", "woods")
	case "frog":
		variant = index(key, "temperate", "cold", "warm")
		if id, ok := s.data["TONGUE_TARGET"].(int32); ok {
			m[p.EntityDataKeyTarget] = c.unique(id)
		} else {
			m[p.EntityDataKeyTarget] = int64(0)
		}
	case "zombie_nautilus":
		variant = index(key, "temperate", "warm")
		property("variant", variant)
	case "chicken", "pig", "cow":
		variant = index(key, "temperate", "warm", "cold")
		property("climate_variant", variant)
	case "horse", "tropical_fish":
		code := s.integer("TYPE_VARIANT")
		variant = code & 255
		m[p.EntityDataKeyMarkVariant] = (code >> 8) & 255
		if name == "tropical_fish" {
			m[p.EntityDataKeyColorIndex] = byte(code>>16) & 15
			m[p.EntityDataKeyColorTwoIndex] = byte(code>>24) & 15
		}
	case "villager", "zombie_villager":
		info, ok := s.data["VILLAGER_DATA"].(Villager)
		if !ok {
			return
		}
		variant = pick(info.Profession, 0, 8, 11, 6, 7, 1, 2, 4, 12, 5, 13, 14, 3, 10, 9)
		m[p.EntityDataKeyMarkVariant] = pick(info.Region, 1, 2, 0, 3, 4, 5, 6)
		m[p.EntityDataKeyTradeTier] = max(0, min(4, info.Level-1))
		m[p.EntityDataKeyMaxTradeTier] = int32(4)
	case "sheep":
		wool := s.integer("WOOL")
		m[p.EntityDataKeyColorIndex] = byte(wool & 15)
		set(p.EntityDataFlagSheared, wool&16 != 0)
		return
	case "axolotl":
		variant = pick(variant, 0, 3, 2, 1, 4)
	case "parrot":
		variant = pick(variant, 0, 1, 2, 3, 4)
	case "llama", "trader_llama":
		m[p.EntityDataKeyStrength] = max(1, min(5, s.integer("STRENGTH")))
		m[p.EntityDataKeyContainerStrengthModifier] = int32(3)
	case "rabbit":
		variant = s.integer("TYPE")
		if variant == 99 {
			variant = 1
			set(p.EntityDataFlagAngry, true)
		}
	case "salmon", "mooshroom":
		variant = s.integer("TYPE")
	case "fox":
		variant = s.integer("TYPE")
		set(p.EntityDataFlagSitting, b&1 != 0)
		set(p.EntityDataFlagSneaking, b&4 != 0)
		set(p.EntityDataFlagInterested, b&8 != 0)
		set(p.EntityDataFlagSleeping, b&32 != 0)
	case "bat":
		set(p.EntityDataFlagResting, b&1 != 0)
		return
	case "blaze":
		set(p.EntityDataFlagOnFire, b&1 != 0)
		return
	case "spider", "cave_spider":
		set(p.EntityDataFlagWallClimbing, b&1 != 0)
		return
	case "bee":
		m[p.EntityDataKeyMarkVariant] = int32(bit(b&4 != 0))
		return
	case "vex":
		set(p.EntityDataFlagCharging, b&1 != 0)
		return
	case "snow_golem":
		set(p.EntityDataFlagSheared, s.integer("PUMPKIN")&16 == 0)
		return
	case "strider":
		set(p.EntityDataFlagShaking, s.boolean("SUFFOCATING"))
		return
	case "goat":
		m[p.EntityDataKeyGoatHornCount] = int32(bit(s.boolean("HAS_LEFT_HORN")) + bit(s.boolean("HAS_RIGHT_HORN")))
		return
	case "pufferfish":
		variant = pick(s.integer("PUFF_STATE"), 0, 1, 2)
		m[p.EntityDataKeyPuffedState] = byte(variant)
	case "panda":
		variant = s.integer("MAIN_GENE")
		if (variant == 4 || variant == 5) && s.integer("HIDDEN_GENE") != variant {
			variant = 0
		}
		set(p.EntityDataFlagSneezing, b&2 != 0)
		set(p.EntityDataFlagRolling, b&4 != 0)
		set(p.EntityDataFlagSitting, b&8 != 0)
		set(p.EntityDataFlagLayingDown, b&16 != 0)
		m[p.EntityDataKeySittingAmount] = float32(bit(b&8 != 0))
		m[p.EntityDataKeyEatingCounter] = s.integer("EAT_COUNTER")
		set(p.EntityDataFlagEating, s.integer("EAT_COUNTER") > 0)
	case "cushion":
		variant = s.integer("COLOR") & 15
		m[p.EntityDataKeyColorIndex] = byte(variant)
	case "armadillo":
		state := s.integer("ARMADILLO_STATE")
		property("armadillo_state", pick(state, 0, 1, 3, 4))
		set(p.EntityDataFlagRolling, state == 1)
		set(p.EntityDataFlagScared, state == 2)
		return
	case "copper_golem":
		property("oxidation_level", pick(s.integer("WEATHER_STATE"), 0, 1, 2, 3))
		property("chest_interaction", pick(s.integer("COPPER_GOLEM_STATE"), 0, 1, 2, 3, 4))
		return
	case "sniffer":
		state := s.integer("STATE")
		set(p.EntityDataFlagFeelingHappy, state == 1)
		set(p.EntityDataFlagScenting, state == 2 || state == 3)
		set(p.EntityDataFlagSearching, state == 4)
		set(p.EntityDataFlagDigging, state == 5)
		set(p.EntityDataFlagRising, state == 6)
		return
	default:
		return
	}
	m[p.EntityDataKeyVariant] = min(255, max(0, variant))
}

// Geyser's optional armor stand resource pack reads signs from flags and angles from metadata.
func (s *State) armorPose(m p.EntityMetadata) {
	for _, part := range [...]struct {
		key  string
		slot uint32
		sign [3]uint8
	}{
		{"HEAD_POSE", p.EntityDataKeyMarkVariant, [3]uint8{p.EntityDataFlagInterested, p.EntityDataFlagCharged, p.EntityDataFlagPowered}},
		{"BODY_POSE", p.EntityDataKeyVariant, [3]uint8{p.EntityDataFlagInLove, p.EntityDataFlagCelebrating, p.EntityDataFlagCelebratingSpecial}},
		{"LEFT_ARM_POSE", p.EntityDataKeyTradeTier, [3]uint8{p.EntityDataFlagCharging, p.EntityDataFlagCritical, p.EntityDataFlagDancing}},
		{"RIGHT_ARM_POSE", p.EntityDataKeyMaxTradeTier, [3]uint8{p.EntityDataFlagElder, p.EntityDataFlagEmoting, p.EntityDataFlagIdling}},
		{"LEFT_LEG_POSE", p.EntityDataKeySkinID, [3]uint8{p.EntityDataFlagCaptain, p.EntityDataFlagInUI, p.EntityDataFlagLingering}},
		{"RIGHT_LEG_POSE", p.EntityDataKeyHurtDirection, [3]uint8{p.EntityDataFlagPregnant, p.EntityDataFlagSheared, p.EntityDataFlagStalking}},
	} {
		angles, ok := s.data[part.key].([3]float32)
		if !ok {
			continue
		}
		flag(m, p.EntityDataFlagBribed, true)
		var top, packed int32
		for i, n := range angles {
			angle := (int32(n)%360+540)%360 - 180
			flag(m, part.sign[i], angle < 0)
			if angle < 0 {
				angle = -angle
			}
			top = top*2 + int32(bit(angle >= 100))
			packed = packed*100 + angle%100
		}
		m[part.slot] = top*1000000 + packed
	}
}
