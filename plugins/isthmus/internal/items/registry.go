// Package items translates Java 779 inventory data to Bedrock 2259 views.
package items

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items/data"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

//go:generate ../../tools/items/generate.sh
//go:embed table.json.gz
var compressed []byte

// Bedrock draws a data-driven item, such as a bundle or a spear, only from the definition the server sends.
//
//go:embed components.nbt
var componentData []byte

var components map[string]map[string]any

var lodestoneID int32
var table data.Table
var javaIDs = map[string]int32{}

func init() {
	r, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		panic(err)
	}
	defer r.Close()
	if err = json.NewDecoder(r).Decode(&table); err != nil {
		panic(err)
	}
	c, err := gzip.NewReader(bytes.NewReader(componentData))
	if err != nil {
		panic(err)
	}
	defer c.Close()
	if err = nbt.NewDecoderWithEncoding(c, nbt.BigEndian).Decode(&components); err != nil {
		panic(err)
	}
	for _, e := range table.Registry {
		if e.Name == "minecraft:lodestone_compass" {
			lodestoneID = int32(e.ID)
			break
		}
	}
	for i, m := range table.Items {
		javaIDs[m.Name] = int32(i)
	}
}

// Context holds session-specific registry order and language. Slice indices are
// Java network IDs. Keys in the tag maps are namespaced, without a leading #.
// Use the same SequentialBlocks setting as the world encoder.
type Context struct {
	Render                                                                 func(any) string
	SequentialBlocks                                                       bool
	Enchantments, TrimPatterns, TrimMaterials, BannerPatterns, Instruments []string
	BlockTags, ItemTags                                                    map[string][]int32
	Translations                                                           map[string]string
	// CustomModel maps a Java item and its custom model data to an installed
	// resource pack item. The callback never sees Bedrock input.
	CustomModel    func(string, ModelData) (protocol.ItemType, bool)
	TrackLodestone func(Lodestone) int32
	CustomHead     func(texture string) (protocol.ItemType, bool)
}

type ModelData struct {
	Floats  []float32
	Flags   []bool
	Strings []string
	Colors  []int32
}

func JavaID(name string) (int32, bool) { id, ok := javaIDs[name]; return id, ok }
func JavaName(id int32) string         { return lookup(table.Items, id).Name }
func ComponentName(id int32) string    { return lookup(table.Components, id) }
func lookup[T any](s []T, i int32) T {
	if i >= 0 && int(i) < len(s) {
		return s[i]
	}
	var zero T
	return zero
}
func short(name string) string { return strings.TrimPrefix(name, "minecraft:") }

// Registry returns all vanilla entries for GameData.Items and ItemRegistry.
func Registry() []protocol.ItemEntry {
	out := make([]protocol.ItemEntry, len(table.Registry))
	for i, e := range table.Registry {
		out[i] = protocol.ItemEntry{Name: e.Name, RuntimeID: e.ID, Version: e.Version, ComponentBased: e.ComponentBased, Data: components[e.Name]}
		// Java owns the boost duration. A vanilla Bedrock rocket predicts its own boost.
		if e.Name == "minecraft:firework_rocket" {
			out[i].Version, out[i].ComponentBased = protocol.ItemEntryVersionDataDriven, true
			out[i].Data = map[string]any{
				"name": e.Name, "id": int32(e.ID),
				"components": map[string]any{
					"item_properties": map[string]any{
						"allow_off_hand": byte(1), "max_stack_size": int32(64),
						"minecraft:icon": map[string]any{"textures": map[string]any{"default": "fireworks"}},
					},
					"minecraft:display_name": map[string]any{"value": "item.fireworks.name"},
					"minecraft:throwable":    map[string]any{"do_swing_animation": byte(1)},
					"minecraft:projectile":   map[string]any{"projectile_entity": "minecraft:snowball"},
				},
			}
		}
	}
	return out
}

func (c Context) base(s Stack) protocol.ItemStack {
	if s.Count == 0 {
		return protocol.ItemStack{}
	}
	m := table.Items[s.ID]
	block := m.Hash
	if c.SequentialBlocks {
		block = uint32(m.RID)
	}
	return protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: int32(table.Registry[m.Index].ID), MetadataValue: m.Meta}, Count: uint16(s.Count), BlockRuntimeID: int32(block)}
}

// CreativeContent is a catalogue. IDs never authorize a transaction.
func (c Context) CreativeContent() *packet.CreativeContent {
	p := &packet.CreativeContent{Groups: make([]protocol.CreativeGroup, 0, len(table.Groups)), Items: make([]protocol.CreativeItem, 0, len(table.Creative))}
	// Bedrock can crash on empty groups. Add each group with its first available preset.
	lastGroup := -1
	for i, v := range table.Creative {
		if _, ok := c.CreativePreset(uint32(i + 1)); !ok {
			continue
		}
		e := table.Registry[v.Index]
		block := v.Hash
		if c.SequentialBlocks {
			block = uint32(v.RID)
		}
		item := protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: int32(e.ID), MetadataValue: v.Meta}, Count: 1, BlockRuntimeID: int32(block)}
		switch e.Name {
		case "minecraft:enchanted_book":
			item.NBTData = map[string]any{"ench": []map[string]any{{"id": v.Enchantment, "lvl": v.Level}}}
		case "minecraft:banner":
			item.NBTData = map[string]any{"Type": v.Banner}
		case "minecraft:firework_rocket", "minecraft:firework_star":
			var list []map[string]any
			if v.Firework > 0 {
				ex := explosion{colors: []int32{lookup(dyes, int32(v.Firework-1))}}
				list = append(list, ex.nbt())
			}
			if e.Name == "minecraft:firework_star" && len(list) > 0 {
				item.NBTData = map[string]any{"FireworksItem": list[0], "customColor": v.Color}
			} else {
				item.NBTData = map[string]any{"Fireworks": map[string]any{"Flight": byte(1), "Explosions": list}}
			}
		}
		if v.Group != lastGroup {
			g := table.Groups[v.Group]
			group := protocol.CreativeGroup{Name: g.Name, Category: g.Category}
			if group.Name != "" {
				group.Icon = item
			}
			p.Groups = append(p.Groups, group)
			lastGroup = v.Group
		}
		p.Items = append(p.Items, protocol.CreativeItem{CreativeItemNetworkID: uint32(i + 1), Item: item, GroupIndex: uint32(len(p.Groups) - 1)})
	}
	return p
}
