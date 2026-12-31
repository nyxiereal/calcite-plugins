package items

import (
	"slices"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

func (r *reader) tool() *world.ToolComponent {
	var t world.ToolComponent
	for range r.count(maxCollection) {
		set := r.holders()
		rule := world.MiningRule{Tag: set.tag, Blocks: set.ids}
		if r.flag() {
			speed := r.float()
			rule.Speed = &speed
		}
		if r.flag() {
			drops := r.flag()
			rule.CorrectForDrops = &drops
		}
		t.Rules = append(t.Rules, rule)
	}
	t.DefaultSpeed = r.float()
	r.v()
	r.flag()
	return &t
}

// Mining uses world.ToolRule for unmodified tools. A removed component must
// suppress that default. Read AquaAffinity from the equipped helmet separately.
func (c *Context) Mining(s Stack) world.Mining {
	if c == nil || s.Count == 0 {
		return world.Mining{}
	}
	p, err := c.parse(s)
	if err != nil {
		return world.Mining{}
	}
	m := world.Mining{Tool: JavaName(s.ID), BlockTags: c.BlockTags}
	m.Component, _ = p.fields["tool"].(*world.ToolComponent)
	for _, id := range s.Removed {
		if ComponentName(id) == "minecraft:tool" {
			m.Component = &world.ToolComponent{DefaultSpeed: 1}
		}
	}
	ench, _ := p.fields["enchantments"].([]enchantment)
	for _, e := range ench {
		switch short(lookup(c.Enchantments, e.id)) {
		case "efficiency":
			m.Efficiency = uint8(min(max(e.level, 0), 255))
		case "aqua_affinity":
			m.AquaAffinity = e.level > 0
		}
	}
	return m
}

func number(v any) int32 {
	switch n := v.(type) {
	case int8:
		return int32(n)
	case byte:
		return int32(n)
	case int16:
		return int32(n)
	case int32:
		return n
	case int:
		if n >= 0 && n <= 99 {
			return int32(n)
		}
	}
	return 0
}
func raw(v any) any {
	if m, ok := v.(map[string]any); ok && m["raw"] != nil {
		return m["raw"]
	}
	return v
}

// ActorItem translates a saved Java stack for world.ActorHooks.Item. Only
// fields with a Bedrock representation are copied into the block actor.
func (c *Context) ActorItem(java map[string]any) map[string]any {
	if c == nil {
		return nil
	}
	name, _ := java["id"].(string)
	if len(name) > 256 {
		return nil
	}
	if !strings.Contains(name, ":") {
		name = "minecraft:" + name
	}
	id, ok := JavaID(name)
	if !ok || id == 0 {
		return nil
	}
	count := int32(1)
	if n, ok := java["count"]; ok {
		count = number(n)
	}
	if count <= 0 || count > 99 {
		return nil
	}
	components, _ := java["components"].(map[string]any)
	if len(components) > 123 {
		return nil
	}
	fields := map[string]any{}
	for key, x := range components {
		key = short(key)
		switch key {
		case "custom_name", "item_name", "unbreakable":
			fields[key] = x
		case "damage", "map_id", "dyed_color", "base_color":
			fields[key] = number(x)
		case "lore":
			if lines, ok := x.([]any); ok && len(lines) <= 256 {
				fields[key] = lines
			}
		case "trim":
			m, _ := x.(map[string]any)
			material, _ := m["material"].(string)
			pattern, _ := m["pattern"].(string)
			if len(material) <= 256 && len(pattern) <= 256 {
				fields[key] = trim{holder{name: material}, holder{name: pattern}}
			}
		case "profile":
			m, _ := x.(map[string]any)
			user, _ := m["name"].(string)
			fields[key] = profile{name: clipped(user, 64)}
		case "potion_contents":
			m, _ := x.(map[string]any)
			s, _ := m["potion"].(string)
			if i := slices.Index(table.Potions, s); i >= 0 {
				fields[key] = potion{id: int32(i)}
			}
		case "written_book_content", "writable_book_content":
			m, _ := x.(map[string]any)
			var b book
			b.title, _ = raw(m["title"]).(string)
			b.author, _ = m["author"].(string)
			b.generation = number(m["generation"])
			pages, _ := m["pages"].([]any)
			if len(pages) > 100 {
				return nil
			}
			for _, page := range pages {
				b.pages = append(b.pages, raw(page))
			}
			fields[key] = b
		}
	}
	v := view{Context: *c, budget: 64 << 10}
	item := v.item(parsed{Stack: Stack{ID: id, Count: count}, fields: fields}, 0)
	if v.budget < 0 {
		return nil
	}
	out := map[string]any{"Name": table.Registry[table.Items[id].Index].Name, "Count": byte(count), "Damage": int16(item.MetadataValue)}
	if pages, ok := item.NBTData["pages"].([]map[string]any); ok {
		// ActorHooks reads the page count from a decoded NBT list.
		list := make([]any, len(pages))
		for i, page := range pages {
			list[i] = page
		}
		item.NBTData["pages"] = list
	}
	if len(item.NBTData) > 0 {
		out["tag"] = item.NBTData
	}
	return out
}
