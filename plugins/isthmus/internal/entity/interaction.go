package entity

import (
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
)

type Interaction struct {
	Player          uuid.UUID
	Sneaking, Body  bool
	Passengers      int
	Leash, GameTime int64
	MobRider        bool
	Tags            map[string][]int32
}

// InteractText returns the Bedrock translation key for one hand, or an empty string.
func (s *State) InteractText(in Interaction, stack items.Stack) string {
	name := s.Type.name()
	item := ""
	if stack.Count > 0 {
		item = strings.TrimPrefix(items.JavaName(stack.ID), "minecraft:")
	}
	tagged := func(tag string) bool { return item != "" && slices.Contains(in.Tags["minecraft:"+tag], stack.ID) }
	const prefix = "action.interact."
	if in.Leash == 1 {
		return prefix + "unleash"
	}
	if item == "lead" && in.Leash == 0 && s.canLeash(in) {
		return prefix + "leash"
	}
	if s.Type.Mob() && item == "name_tag" {
		for _, c := range stack.Added {
			if items.ComponentName(c.Type) == "minecraft:custom_name" {
				return prefix + "name"
			}
		}
	}
	adult := !s.Baby()
	ride := adult && !in.Sneaking && in.Passengers == 0
	shear := item == "shears"
	flags := s.integer("FLAGS")
	owner, _ := s.data["OWNERUUID"].(uuid.UUID)
	food := name
	switch name {
	case "mooshroom":
		food = "cow"
	case "mule", "donkey", "skeleton_horse", "zombie_horse":
		food = "horse"
	case "trader_llama":
		food = "llama"
	case "zombie_nautilus":
		food = "nautilus"
	case "tadpole":
		food = "frog"
	}
	feed := tagged(food + "_food")
	if s.Type.BoatVariant >= 0 {
		chest := strings.Contains(name, "_chest_")
		if chest && (in.Sneaking || in.Passengers > 0) {
			return prefix + "opencontainer"
		}
		if item == "lead" && in.Leash == 0 {
			return prefix + "leash"
		}
		if !in.Sneaking && in.Passengers < 2 {
			return prefix + "ride.boat"
		}
		return ""
	}
	switch name {
	case "villager", "wandering_trader":
		trade := name == "wandering_trader"
		if info, ok := s.data["VILLAGER_DATA"].(Villager); ok {
			trade = info.Profession > 0 && info.Profession < 15 && info.Profession != 11
		}
		if adult && trade && s.integer("POSE") != 2 && item != "villager_spawn_egg" {
			return prefix + "trade"
		}
	case "cow", "goat", "mooshroom":
		if adult && item == "bucket" {
			return prefix + "milk"
		}
		if name == "mooshroom" && adult {
			if item == "bowl" {
				return prefix + "moostew"
			}
			if shear {
				return prefix + "mooshear"
			}
		}
	case "sheep":
		if s.integer("WOOL")&16 == 0 {
			if shear && adult {
				return prefix + "shear"
			}
			if strings.HasSuffix(item, "_dye") {
				return prefix + "dye"
			}
		}
	case "snow_golem", "bogged":
		if shear && !s.boolean("SHEARED") && (name != "snow_golem" || s.integer("PUMPKIN")&16 != 0) {
			return prefix + "shear"
		}
	case "pig", "strider":
		if !feed && ride && s.Saddled {
			if name == "pig" {
				return prefix + "mount"
			}
			return prefix + "ride.strider"
		}
		if adult && !s.Saddled && item == "saddle" {
			return prefix + "saddle"
		}
		if s.Saddled && shear && !in.Sneaking {
			return prefix + "removesaddle"
		}
	case "horse", "skeleton_horse", "zombie_horse", "mule", "donkey", "llama", "trader_llama", "camel", "camel_husk":
		tamed := flags&2 != 0 || name == "camel" || name == "camel_husk"
		if adult && tamed && in.Sneaking {
			return prefix + "opencontainer"
		}
		if feed {
			return prefix + "feed"
		}
		if !adult || in.Passengers > 0 && (!strings.HasPrefix(name, "camel") || in.Passengers >= 2) {
			return ""
		}
		if tamed {
			if item == "chest" && !s.boolean("CHEST") && (food == "llama" || name == "donkey" || name == "mule") {
				return prefix + "attachchest"
			}
			if item == "saddle" && !s.Saddled && food != "llama" {
				return prefix + "saddle"
			}
			if shear && s.Saddled {
				return prefix + "removesaddle"
			}
			if strings.HasSuffix(item, "_horse_armor") || strings.HasSuffix(item, "_carpet") {
				return prefix + "opencontainer"
			}
		}
		if item == "" || tamed && item != "lead" {
			return prefix + "mount"
		}
	case "happy_ghast":
		if adult {
			if !in.Body && tagged("harnesses") {
				return prefix + "equipharness"
			}
			if in.Body && !in.Sneaking {
				if shear && in.Passengers == 0 {
					return prefix + "removeharness"
				}
				if in.Passengers < 4 {
					return prefix + "ride.horse"
				}
			}
		}
	case "nautilus", "zombie_nautilus":
		if flags&2 != 0 {
			return ""
		}
		if flags&4 != 0 && adult {
			if strings.HasSuffix(item, "_nautilus_armor") && !in.Body {
				return prefix + "equipnautilusarmor"
			}
			if shear && in.Body {
				return prefix + "removenautilusarmor"
			}
			if item == "saddle" && !s.Saddled {
				return prefix + "saddle"
			}
			if ride && item == "" {
				return prefix + "ride.horse"
			}
		} else if adult && tagged("nautilus_taming_items") {
			return prefix + "tame"
		}
	case "wolf", "cat", "parrot":
		if flags&4 == 0 {
			if name == "wolf" && item == "bone" && flags&2 == 0 || name == "parrot" && tagged("parrot_taming_items") {
				return prefix + "tame"
			}
		} else if owner == in.Player && owner != uuid.Nil {
			if name == "wolf" {
				if item == "wolf_armor" && !in.Body && adult {
					return prefix + "equipwolfarmor"
				}
				if shear && in.Body {
					return prefix + "removewolfarmor"
				}
				if in.Body && item == "armadillo_scute" {
					return prefix + "repairwolfarmor"
				}
			}
			if strings.HasSuffix(item, "_dye") && name != "parrot" {
				return prefix + "dye"
			}
			if !feed {
				if flags&1 != 0 {
					return prefix + "stand"
				}
				return prefix + "sit"
			}
		}
	case "minecart":
		if ride {
			return prefix + "ride.minecart"
		}
	case "chest_minecart", "hopper_minecart":
		return prefix + "opencontainer"
	case "armor_stand":
		if s.integer("CLIENT_FLAGS")&16 == 0 {
			return prefix + "armorstand.equip"
		}
	case "cushion":
		if ride {
			return prefix + "sit"
		}
	case "zombie_villager":
		if item == "golden_apple" {
			return prefix + "cure"
		}
	case "creeper":
		if item == "flint_and_steel" || item == "fire_charge" {
			return prefix + "creeper"
		}
	case "piglin":
		if adult && item == "gold_ingot" {
			return prefix + "barter"
		}
	case "allay":
		return prefix + "allay"
	case "dolphin":
		if tagged("fishes") {
			return prefix + "feed"
		}
	case "armadillo":
		if item == "brush" {
			return prefix + "brush"
		}
	case "copper_golem":
		if item == "honeycomb" {
			return prefix + "wax_on"
		}
		if tagged("axes") && s.integer("WEATHER_STATE") > 0 {
			return prefix + "scrape"
		}
		if shear {
			return prefix + "shear"
		}
	}
	if feed {
		return prefix + "feed"
	}
	return ""
}

// Calcite's Mob.can_be_leashed excludes several ageable mobs and permits some enemies.
func (s *State) canLeash(in Interaction) bool {
	switch s.Type.name() {
	case "wolf":
		until, _ := s.data["ANGER_END_TIME"].(int64)
		return s.integer("FLAGS")&2 == 0 && until <= in.GameTime
	case "sulfur_cube":
		return in.Body
	case "zombie_horse":
		return s.integer("FLAGS")&2 != 0 || !in.MobRider
	case "camel_husk":
		return !in.MobRider
	case "nautilus", "zombie_nautilus":
		return s.integer("FLAGS")&2 == 0 && (s.Type.name() == "nautilus" || !in.MobRider)
	case "allay", "armadillo", "axolotl", "bee", "camel", "cat", "chicken", "copper_golem",
		"cow", "dolphin", "donkey", "fox", "frog", "glow_squid", "goat", "happy_ghast",
		"hoglin", "horse", "iron_golem", "llama", "mooshroom", "mule", "ocelot", "parrot",
		"pig", "polar_bear", "rabbit", "sheep", "skeleton_horse", "sniffer", "snow_golem",
		"squid", "strider", "trader_llama", "zoglin":
		return true
	}
	return false
}
