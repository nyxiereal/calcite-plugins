package items

// Component stream layouts follow Calcite registry/streams.calx. A component
// has no length prefix here. Even values with no Bedrock equivalent must be
// consumed exactly, or the next slot would start in the wrong place.
type holderSet struct {
	tag string
	ids []int32
}
type Lodestone struct {
	Dimension string
	X, Y, Z   int32
}
type tracker struct {
	target  Lodestone
	tracked bool
}
type holder struct {
	id   int32
	name string
}
type trim struct{ material, pattern holder }
type layer struct {
	pattern holder
	color   int32
}
type profile struct {
	name, texture, property string
	owner                   [16]byte
}
type explosion struct {
	shape          int32
	colors, fade   []int32
	trail, twinkle bool
}
type book struct {
	title, author string
	generation    int32
	pages         []any
	filtered      []any
	filteredTitle any
	resolved      bool
}
type potion struct {
	id      int32
	color   *int32
	effects []map[string]any
	name    string
}
type enchantment struct{ id, level int32 }

func (r *reader) holders() holderSet {
	n := r.count(maxCollection + 1)
	var h holderSet
	if n == 0 {
		h.tag = r.str()
	} else {
		for range n - 1 {
			h.ids = append(h.ids, r.id())
		}
	}
	return h
}
func (r *reader) optionalString() string {
	if r.flag() {
		return r.str()
	}
	return ""
}
func (r *reader) sound() {
	if r.id() == 0 {
		r.str()
		if r.flag() {
			r.take(4)
		}
	}
}
func (r *reader) optionalSound() {
	if r.flag() {
		r.sound()
	}
}
func (r *reader) holder(names []string, kind string, d int) holder {
	id := r.id() - 1
	if id >= 0 {
		return holder{id, lookup(names, id)}
	}
	name := r.str()
	if kind == "banner" {
		r.str()
	} else {
		r.nbt(d)
		if kind == "pattern" {
			r.flag()
		}
	}
	return holder{id, name}
}
func (r *reader) effect(d int) map[string]any {
	if d > maxDepth || !r.spend(1) {
		r.err = ErrInvalid
		return nil
	}
	m := map[string]any{"amplifier": r.v(), "duration": r.v(), "ambient": r.flag(), "show_particles": r.flag(), "show_icon": r.flag()}
	if r.flag() {
		m["hidden_effect"] = r.effect(d + 1)
	}
	return m
}
func (r *reader) effects(d int) []map[string]any {
	var out []map[string]any
	for range r.count(maxCollection) {
		id := r.id()
		m := r.effect(d)
		if r.err != nil {
			break
		}
		m["id"] = id
		out = append(out, m)
	}
	return out
}
func (r *reader) consume(d int) {
	for range r.count(maxCollection) {
		switch r.id() {
		case 0:
			r.effects(d)
			r.take(4)
		case 1:
			r.holders()
		case 2:
		case 3:
			r.take(4)
			r.flag()
		case 4:
			r.sound()
		default:
			r.err = ErrInvalid
		}
	}
}
func (r *reader) adventure(d int) []holderSet {
	var sets []holderSet
	for range r.count(maxCollection) {
		if r.flag() {
			sets = append(sets, r.holders())
		}
		if r.flag() {
			for range r.count(maxCollection) {
				r.str()
				if r.flag() {
					r.str()
				} else {
					r.optionalString()
					r.optionalString()
				}
			}
		}
		if r.flag() {
			r.nbt(d)
		}
		for range r.count(123) {
			r.component(short(ComponentName(r.id())), d+1)
		}
		for range r.count(64) {
			r.flag()
			r.id()
			r.nbt(d)
		}
	}
	return sets
}
func (r *reader) ints() []int32 {
	var out []int32
	for range r.count(maxCollection) {
		out = append(out, r.i32())
	}
	return out
}
func (r *reader) explosion() explosion {
	return explosion{r.id(), r.ints(), r.ints(), r.flag(), r.flag()}
}
func (r *reader) component(name string, d int) any {
	if d > maxDepth || !r.spend(1) {
		r.err = ErrInvalid
		return nil
	}
	switch name {
	case "max_stack_size", "max_damage", "damage", "repair_cost", "map_id", "ominous_bottle_amplifier", "additional_trade_cost", "map_post_processing", "rarity", "dye", "base_color", "enchantable", "villager_food", "damage_type", "block_transformer", "provides_pottery_pattern", "wolf/collar", "tropical_fish/base_color", "tropical_fish/pattern_color", "cat/collar", "sheep/color", "shulker/color", "cushion/color",
		"villager/variant", "wolf/variant", "wolf/sound_variant", "fox/variant", "salmon/size", "parrot/variant", "tropical_fish/pattern", "mooshroom/variant", "rabbit/variant", "pig/variant", "pig/sound_variant", "cow/variant", "cow/sound_variant", "chicken/variant", "chicken/sound_variant", "zombie_nautilus/variant", "frog/variant", "horse/variant", "llama/variant", "axolotl/variant", "cat/variant", "cat/sound_variant":
		return r.v()
	case "unbreakable", "glider", "waxed", "creative_slot_lock":
		return map[string]any{}
	case "custom_data", "intangible_projectile", "map_decorations", "debug_stick_state", "recipes", "lock", "container_loot", "dispense_behavior", "custom_name", "item_name", "bucket_entity_data":
		return r.nbt(d)
	case "minimum_attack_charge", "potion_duration_scale":
		return r.float()
	case "item_model", "tooltip_style", "note_block_sound":
		return r.str()
	case "lore":
		var lines []any
		for range r.count(256) {
			lines = append(lines, r.nbt(d))
		}
		return lines
	case "stored_enchantments", "enchantments":
		var list []enchantment
		for range r.count(maxCollection) {
			list = append(list, enchantment{r.id(), r.v()})
		}
		return list
	case "dyed_color":
		return r.i32()
	case "enchantment_glint_override":
		return r.flag()
	case "food":
		m := map[string]any{"nutrition": r.v(), "saturation": r.float()}
		if r.flag() {
			m["can_always_eat"] = true
		}
		return m
	case "custom_model_data":
		var m ModelData
		for range r.count(maxCollection) {
			m.Floats = append(m.Floats, r.float())
		}
		for range r.count(maxCollection) {
			m.Flags = append(m.Flags, r.flag())
		}
		for range r.count(maxCollection) {
			m.Strings = append(m.Strings, r.str())
		}
		m.Colors = r.ints()
		return m
	case "weapon":
		m := map[string]any{}
		if n := r.v(); n != 1 {
			m["item_damage_per_attack"] = n
		}
		if seconds := r.float(); seconds != 0 {
			m["disable_blocking_for_seconds"] = seconds
		}
		return m
	case "use_effects":
		m := map[string]any{}
		if r.flag() {
			m["can_sprint"] = true
		}
		if !r.flag() {
			m["interact_vibrations"] = false
		}
		if speed := r.float(); speed != 0.2 {
			m["speed_multiplier"] = speed
		}
		return m
	case "use_cooldown":
		m := map[string]any{"seconds": r.float()}
		if r.flag() {
			m["cooldown_group"] = r.str()
		}
		return m
	case "attack_range":
		m := map[string]any{}
		defaults := [...]float32{0, 3, 0, 5, 0.3, 1}
		for i, key := range []string{"min_reach", "max_reach", "min_creative_reach", "max_creative_reach", "hitbox_margin", "mob_factor"} {
			if n := r.float(); n != defaults[i] {
				m[key] = n
			}
		}
		return m
	case "painting/variant":
		if r.id() == 0 {
			r.v()
			r.v()
			r.str()
			for range 2 {
				if r.flag() {
					r.nbt(d)
				}
			}
		}
	case "can_place_on", "can_break":
		return r.adventure(d)
	case "attribute_modifiers":
		for range r.count(maxCollection) {
			r.id()
			r.str()
			r.take(8)
			r.v()
			r.v()
			switch r.id() {
			case 0, 1:
			case 2:
				r.nbt(d)
			default:
				r.err = ErrInvalid
			}
		}
	case "tooltip_display":
		m := map[string]any{}
		if !r.flag() {
			m["split_lines"] = false
		}
		if r.flag() {
			m["hide_tooltip"] = true
		}
		var hidden []any
		for range r.count(123) {
			name := ComponentName(r.id())
			r.check(name != "")
			hidden = append(hidden, name)
		}
		if len(hidden) > 0 {
			m["hidden_components"] = hidden
		}
		return m
	case "consumable":
		r.take(4)
		r.v()
		r.optionalSound()
		r.flag()
		r.consume(d)
	case "death_protection":
		r.consume(d)
	case "use_remainder", "sulfur_cube_content":
		return r.stack(d, template, true)
	case "charged_projectiles", "bundle_contents", "container", "pot_decorations":
		limit := map[string]int{"charged_projectiles": 1024, "bundle_contents": maxCollection, "container": 256}[name]
		n := 4
		if limit != 0 {
			n = r.count(limit)
		}
		var slots []parsed
		for range n {
			var slot parsed
			if name != "container" && name != "pot_decorations" || r.flag() {
				slot = r.stack(d, template, true)
			}
			if r.err != nil {
				break
			}
			slots = append(slots, slot)
		}
		return slots
	case "repairable", "damage_resistant", "provides_banner_patterns":
		return r.holders()
	case "tool":
		return r.tool()
	case "equippable":
		r.v()
		r.optionalSound()
		r.optionalString()
		r.optionalString()
		if r.flag() {
			r.holders()
		}
		for range 5 {
			r.flag()
		}
		r.optionalSound()
	case "blocks_attacks":
		r.take(8)
		for range r.count(maxCollection) {
			r.take(4)
			if r.flag() {
				r.holders()
			}
			r.take(8)
		}
		r.take(12)
		if r.flag() {
			r.holders()
		}
		r.optionalSound()
		r.optionalSound()
	case "piercing_weapon":
		r.flag()
		r.flag()
		r.optionalSound()
		r.optionalSound()
	case "kinetic_weapon":
		r.v()
		r.v()
		for range 3 {
			if r.flag() {
				r.v()
				r.take(8)
			}
		}
		r.take(8)
		r.optionalSound()
		r.optionalSound()
	case "attack_animation", "interact_animation":
		m := map[string]any{}
		if id := r.v(); id != 1 {
			m["type"] = enum([]string{"none", "whack", "stab"}, id)
		}
		if n := r.v(); n != 6 {
			m["duration"] = n
		}
		return m
	case "potion_contents":
		p := potion{id: -1}
		if r.flag() {
			p.id = r.id()
			r.check(int(p.id) < len(table.Potions))
		}
		if r.flag() {
			v := r.i32()
			p.color = &v
		}
		p.effects = r.effects(d)
		p.name = r.optionalString()
		return p
	case "suspicious_stew_effects":
		var list []stew
		for range r.count(maxCollection) {
			list = append(list, stew{short(lookup(table.Effects, r.id())), r.v()})
		}
		return list
	case "writable_book_content", "written_book_content":
		var b book
		written := name == "written_book_content"
		if written {
			b.title = r.str()
			if r.flag() {
				b.filteredTitle = r.str()
			}
			b.author = r.str()
			b.generation = r.v()
		}
		readPage := func() any {
			if written {
				return r.nbt(d)
			}
			return r.str()
		}
		for range r.count(100) {
			b.pages = append(b.pages, readPage())
			var filtered any
			if r.flag() {
				filtered = readPage()
			}
			b.filtered = append(b.filtered, filtered)
		}
		if written {
			b.resolved = r.flag()
		}
		return b
	case "trim":
		return trim{r.holder(r.ctx.TrimMaterials, "material", d), r.holder(r.ctx.TrimPatterns, "pattern", d)}
	case "provides_trim_material":
		return r.holder(r.ctx.TrimMaterials, "material", d)
	case "instrument", "jukebox_playable":
		if id := r.id(); id > 0 {
			if name == "instrument" {
				return holder{id - 1, lookup(r.ctx.Instruments, id-1)}
			}
			return nil
		} else {
			r.sound()
			if name == "instrument" {
				r.take(8)
				r.v()
				r.nbt(d)
			} else {
				r.nbt(d)
				r.take(4)
				r.v()
			}
		}
	case "banner_patterns":
		var layers []layer
		for range r.count(maxCollection) {
			layers = append(layers, layer{r.holder(r.ctx.BannerPatterns, "banner", d), r.id()})
		}
		return layers
	case "entity_data", "block_entity_data":
		r.id()
		r.nbt(d)
	case "bees":
		for range r.count(maxCollection) {
			r.id()
			r.nbt(d)
			r.v()
			r.v()
		}
	case "block_state":
		m := map[string]any{}
		for range r.count(maxCollection) {
			key := r.str()
			m[key] = r.str()
		}
		return m
	case "lodestone_tracker":
		var t tracker
		if r.flag() {
			t.target.Dimension = r.str()
			packed := int64(r.i32())<<32 | int64(uint32(r.i32()))
			t.target.X = int32(packed >> 38)
			t.target.Y = int32(packed << 52 >> 52)
			t.target.Z = int32(packed << 26 >> 38)
		}
		t.tracked = r.flag()
		return t
	case "firework_explosion":
		return r.explosion()
	case "fireworks":
		flight := r.id()
		var list []explosion
		for range r.count(256) {
			list = append(list, r.explosion())
		}
		return fireworks{flight, list}
	case "profile":
		var p profile
		if r.flag() {
			copy(p.owner[:], r.take(16))
			p.name = r.str()
		} else {
			p.name = r.optionalString()
			if r.flag() {
				copy(p.owner[:], r.take(16))
			}
		}
		for range r.count(16) {
			key := r.str()
			v := r.str()
			if key == "textures" {
				p.texture = v
				p.property = v
			}
			r.optionalString()
		}
		if texture := r.optionalString(); texture != "" {
			p.texture = texture
		}
		r.optionalString()
		r.optionalString()
		if r.flag() {
			r.flag()
		}
		return p
	case "compostable", "cooking_fuel", "brewing_fuel":
		for i := range 2 {
			if i == 1 && name == "compostable" {
				break
			}
			if r.flag() {
				r.take(4)
			} else {
				r.str()
			}
		}
	case "mob_visibility":
		r.holders()
		r.take(4)
	case "break_sound":
		r.sound()
	case "sign_text_front", "sign_text_back":
		for range 4 {
			r.nbt(d)
		}
		if r.flag() {
			for range 4 {
				r.nbt(d)
			}
		}
		r.v()
		r.flag()
	default:
		r.err = ErrInvalid
	}
	return nil
}

type fireworks struct {
	flight int32
	list   []explosion
}
