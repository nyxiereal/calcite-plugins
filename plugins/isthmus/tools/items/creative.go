package main

import (
	"log"

	"github.com/df-mc/dragonfly/server/world"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items/data"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

type catalogue struct {
	Groups []struct{ Name, Category string }
	Items  []struct {
		ID      string
		GroupID int
		Damage  uint32
		Block   []byte `json:"block_state_b64"`
		Tag     []byte `json:"nbt_b64"`
	}
}

// Keep only the IDs needed for each variant. Block items use the state
// shown by Bedrock, including a zero ID for placeable items such as doors.
func (c catalogue) variants(indexes map[string]int) ([]data.Group, []data.Variant, map[string]data.Variant) {
	br := world.DefaultBlockRegistry
	br.Finalize()
	var groups []data.Group
	for _, g := range c.Groups {
		category := map[string]byte{"construction": 1, "nature": 2, "equipment": 3, "items": 4}[g.Category]
		if category == 0 {
			log.Fatal("unknown creative category ", g.Category)
		}
		groups = append(groups, data.Group{Name: g.Name, Category: category})
	}
	var items []data.Variant
	blocks := map[string]data.Variant{}
	for _, x := range c.Items {
		i, ok := indexes[x.ID]
		if !ok || x.GroupID < 0 || x.GroupID >= len(groups) {
			log.Fatal("invalid creative item ", x.ID)
		}
		v := data.Variant{Index: i, Group: x.GroupID, Meta: x.Damage}
		if len(x.Block) > 0 {
			var state map[string]any
			check(nbt.UnmarshalEncoding(x.Block, &state, nbt.LittleEndian))
			hash, ok := state["network_id"].(int32)
			if !ok {
				log.Fatal("missing block ID ", x.ID)
			}
			v.Hash = uint32(hash)
			rid, ok := br.HashToRuntimeID(v.Hash)
			if !ok || rid > 65535 {
				log.Fatal("missing creative block ", x.ID)
			}
			v.RID = uint16(rid)
		}
		if prev, ok := blocks[x.ID]; ok && prev.Hash != v.Hash {
			log.Fatal("ambiguous block ", x.ID)
		}
		blocks[x.ID] = v
		if len(x.Tag) > 0 {
			var tag struct {
				Ench []struct {
					ID    int16 `nbt:"id"`
					Level int16 `nbt:"lvl"`
				} `nbt:"ench"`
				Type      int32
				Color     int32 `nbt:"customColor"`
				Fireworks struct {
					Explosions []firework
					Flight     byte
				}
				FireworksItem firework
			}
			check(nbt.UnmarshalEncoding(x.Tag, &tag, nbt.LittleEndian))
			switch x.ID {
			case "minecraft:enchanted_book":
				if len(tag.Ench) != 1 {
					log.Fatal("unexpected creative enchantments")
				}
				v.Enchantment, v.Level = tag.Ench[0].ID, tag.Ench[0].Level
			case "minecraft:banner":
				v.Banner = tag.Type
			case "minecraft:firework_star":
				v.Color = tag.Color
				v.Firework = tag.FireworksItem.FireworkColor[0] + 1
			case "minecraft:firework_rocket":
				if len(tag.Fireworks.Explosions) == 1 {
					v.Firework = tag.Fireworks.Explosions[0].FireworkColor[0] + 1
				}
			default:
				log.Fatal("unmapped creative variant ", x.ID)
			}
		}
		items = append(items, v)
	}
	return groups, items, blocks
}

type firework struct {
	FireworkColor                                [1]byte
	FireworkFade                                 [0]byte
	FireworkFlicker, FireworkTrail, FireworkType byte
}
