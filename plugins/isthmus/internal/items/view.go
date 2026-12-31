package items

import (
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var potionMeta = []uint32{0, 1, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 42, 37, 38, 39, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 2, 40, 41, 43, 44, 45, 46, 47, 48}
var enchantments = strings.Fields("protection fire_protection feather_falling blast_protection projectile_protection thorns respiration depth_strider aqua_affinity sharpness smite bane_of_arthropods knockback fire_aspect looting efficiency silk_touch unbreaking fortune power punch flame infinity luck_of_the_sea lure frost_walker mending binding_curse vanishing_curse impaling riptide loyalty channeling multishot piercing quick_charge soul_speed swift_sneak wind_burst density breach lunge")
var bannerCodes = map[string]string{
	"base": "b", "square_bottom_left": "bl", "square_bottom_right": "br", "square_top_left": "tl", "square_top_right": "tr",
	"stripe_bottom": "bs", "stripe_top": "ts", "stripe_left": "ls", "stripe_right": "rs", "stripe_center": "cs", "stripe_middle": "ms", "stripe_downright": "drs", "stripe_downleft": "dls", "small_stripes": "ss", "cross": "cr", "straight_cross": "sc", "triangle_bottom": "bt", "triangle_top": "tt", "triangles_bottom": "bts", "triangles_top": "tts", "diagonal_left": "ld", "diagonal_up_right": "rd", "diagonal_up_left": "lud", "diagonal_right": "rud", "circle": "mc", "rhombus": "mr", "half_vertical": "vh", "half_horizontal": "hh", "half_vertical_right": "vhr", "half_horizontal_bottom": "hhb", "border": "bo", "curly_border": "cbo", "gradient": "gra", "gradient_up": "gru", "bricks": "bri", "globe": "glb", "creeper": "cre", "skull": "sku", "flower": "flo", "mojang": "moj", "piglin": "pig", "flow": "flw", "guster": "gus",
}
var dyes = []int32{1973019, 11743532, 3887386, 5320730, 2437522, 8073150, 2651799, 11250603, 4408131, 14188952, 4312372, 14602026, 6719955, 12801229, 15435844, 15790320}

func fireworksColors(colors []int32) any {
	// gophertunnel encodes byte slices as NBT lists and arrays as byte arrays.
	n := min(len(colors), 64)
	a := reflect.New(reflect.ArrayOf(n, reflect.TypeFor[byte]())).Elem()
	for i, c := range colors[:n] {
		a.Index(i).SetUint(uint64(closest(c, dyes)))
	}
	return a.Interface()
}
func (e explosion) nbt() map[string]any {
	return map[string]any{"FireworkType": byte(e.shape), "FireworkColor": fireworksColors(e.colors), "FireworkFade": fireworksColors(e.fade), "FireworkTrail": e.trail, "FireworkFlicker": e.twinkle}
}

// Bedrock projects an authoritative slot. Supply a positive, session-unique
// network ID for every non-empty stack and rotate it when the slot changes.
func (c Context) Bedrock(s Stack, networkID int32) (protocol.ItemInstance, error) {
	p, err := c.parse(s)
	if err != nil || s.Count != 0 && networkID <= 0 {
		return protocol.ItemInstance{}, ErrInvalid
	}
	if s.Count == 0 {
		return protocol.ItemInstance{}, nil
	}
	var item protocol.ItemStack
	if s.PreviewOnly() {
		item = c.base(s)
	} else {
		v := view{Context: c, budget: maxBytes}
		item = v.item(p, networkID)
		if v.budget < 0 {
			item = c.base(s)
		}
	}
	return protocol.ItemInstance{StackNetworkID: networkID, Stack: item}, nil
}

// Resolve checks a reference against the server's current slot. Client NBT,
// block permissions and blocking ticks are never imported, even on a match.
func (c Context) Resolve(server Stack, networkID int32, client protocol.ItemInstance) (Stack, bool) {
	expected, err := c.Bedrock(server, networkID)
	if err != nil || client.StackNetworkID != expected.StackNetworkID || client.Stack.ItemType != expected.Stack.ItemType || client.Stack.Count != expected.Stack.Count || client.Stack.BlockRuntimeID != expected.Stack.BlockRuntimeID {
		return Stack{}, false
	}
	return server, true
}

type view struct {
	Context
	budget int
}

func (v *view) text(x any) string {
	if v.budget < 0 {
		return ""
	}
	s := v.Text(x)
	v.budget -= len(s)
	return s
}
func (v *view) blocks(x any) []string {
	sets, _ := x.([]holderSet)
	var out []string
	for _, s := range sets {
		ids := s.ids
		if s.tag != "" {
			ids = v.BlockTags[s.tag]
		}
		for _, id := range ids {
			if len(out) >= 512 || v.budget < 0 {
				return out
			}
			v.budget -= 64
			if name := lookup(table.Blocks, id); name != "" {
				if j, ok := JavaID(name); ok {
					name = table.Registry[table.Items[j].Index].Name
				}
				out = append(out, name)
			}
		}
	}
	return out
}
func (v *view) item(p parsed, networkID int32) protocol.ItemStack {
	out := v.base(p.Stack)
	if p.Count == 0 || v.budget < 0 {
		return out
	}
	v.budget -= 128
	name := JavaName(p.ID)
	bundle := name == "minecraft:bundle" || strings.HasSuffix(name, "_bundle")
	if len(p.fields) == 0 && !bundle {
		return out
	}
	tag := map[string]any{}
	f := p.fields
	if bundle && networkID > 0 {
		tag["bundle_id"] = networkID
	}
	if m, ok := f["custom_model_data"].(ModelData); ok && v.CustomModel != nil {
		if t, ok := v.CustomModel(name, m); ok {
			out.ItemType = t
			out.BlockRuntimeID = 0
		}
	}
	out.CanBreak = v.blocks(f["can_break"])
	out.CanBePlacedOn = v.blocks(f["can_place_on"])
	display := map[string]any{}
	if title, ok := f["custom_name"]; ok {
		display["Name"] = v.text(title)
	} else if title, ok := f["item_name"]; ok {
		display["Name"] = v.text(title)
	}
	if head, ok := f["profile"].(profile); ok {
		if head.name != "" && display["Name"] == nil {
			key := "block.minecraft.player_head.named"
			display["Name"] = v.text(map[string]any{"translate": key, "fallback": "%s's Head", "with": []any{head.name}})
		}
		if v.CustomHead != nil && head.texture != "" {
			if t, ok := v.CustomHead(head.texture); ok {
				out.ItemType = t
				out.BlockRuntimeID = 0
			}
		}
	}
	if lines, ok := f["lore"].([]any); ok {
		lore := make([]string, 0, len(lines))
		for _, line := range lines {
			lore = append(lore, v.text(line))
		}
		display["Lore"] = lore
	}
	if len(display) > 0 {
		tag["display"] = display
	}
	if damage, ok := f["damage"].(int32); ok {
		tag["Damage"] = damage
	}
	// A zero RepairCost tag prevents Bedrock from matching some crafting inputs.
	if cost, ok := f["repair_cost"].(int32); ok && cost != 0 {
		tag["RepairCost"] = cost
	}
	if _, ok := f["unbreakable"]; ok {
		tag["Unbreakable"] = byte(1)
	}
	if color, ok := f["dyed_color"].(int32); ok {
		tag["customColor"] = color
	}
	if id, ok := f["map_id"].(int32); ok {
		tag["map_uuid"] = int64(id)
		tag["map_name_index"] = id
		tag["map_display_players"] = byte(1)
	}
	if amp, ok := f["ominous_bottle_amplifier"].(int32); ok && amp >= 0 && amp <= 4 {
		out.MetadataValue = uint32(amp)
	}
	if horn, ok := f["instrument"].(holder); ok {
		if i := slices.Index(horns, short(horn.name)); i >= 0 {
			out.MetadataValue = uint32(i)
		}
	}
	if effects, ok := f["suspicious_stew_effects"].([]stew); ok && len(effects) > 0 {
		if i := slices.Index(stews, effects[0]); i >= 0 {
			out.MetadataValue = uint32(i)
		}
	}
	if base, ok := f["base_color"].(int32); ok {
		tag["Base"] = 15 - base
	}
	if t, ok := f["trim"].(trim); ok && t.pattern.name != "" && t.material.name != "" {
		tag["Trim"] = map[string]any{"Material": short(t.material.name), "Pattern": short(t.pattern.name)}
	}
	var ench []map[string]any
	for _, key := range []string{"enchantments", "stored_enchantments"} {
		list, _ := f[key].([]enchantment)
		for _, e := range list {
			if id, ok := v.EnchantmentID(e.id); ok {
				ench = append(ench, map[string]any{"id": int16(id), "lvl": int16(e.level)})
			}
		}
	}
	glint, override := f["enchantment_glint_override"].(bool)
	if glint || !override && len(ench) > 0 {
		tag["ench"] = ench
	}
	if pot, ok := f["potion_contents"].(potion); ok {
		if pot.id >= 0 {
			out.MetadataValue = potionMeta[pot.id]
			if name == "minecraft:tipped_arrow" {
				out.MetadataValue++
			}
		}
		if pot.color != nil {
			tag["customColor"] = *pot.color
		}
	}
	if layers, ok := f["banner_patterns"].([]layer); ok {
		var patterns []map[string]any
		for _, l := range layers {
			if code := bannerCodes[short(l.pattern.name)]; code != "" {
				patterns = append(patterns, map[string]any{"Pattern": code, "Color": 15 - l.color})
			}
		}
		tag["Patterns"] = patterns
	}
	for _, key := range []string{"written_book_content", "writable_book_content"} {
		if b, ok := f[key].(book); ok {
			if key == "written_book_content" {
				tag["title"] = clipped(b.title, 512)
				tag["author"] = clipped(b.author, 512)
				tag["generation"] = b.generation
			}
			var pages []map[string]any
			for _, page := range b.pages {
				pages = append(pages, map[string]any{"text": v.text(page), "photoname": ""})
			}
			tag["pages"] = pages
		}
	}
	if e, ok := f["firework_explosion"].(explosion); ok {
		tag["FireworksItem"] = e.nbt()
		if len(e.colors) > 0 {
			tag["customColor"] = e.colors[0]
			if name == "minecraft:firework_star" {
				out.MetadataValue = uint32(closest(e.colors[0], dyes))
			}
		}
	}
	if fw, ok := f["fireworks"].(fireworks); ok {
		var list []map[string]any
		for _, e := range fw.list {
			list = append(list, e.nbt())
		}
		tag["Fireworks"] = map[string]any{"Flight": byte(fw.flight), "Explosions": list}
	}
	if loaded, ok := f["charged_projectiles"].([]parsed); ok && len(loaded) > 0 && loaded[0].Count > 0 {
		tag["chargedItem"] = v.nested(loaded[0])
	}
	if t, ok := f["lodestone_tracker"].(tracker); ok && name == "minecraft:compass" && lodestoneID != 0 {
		out.NetworkID = lodestoneID
		var id int32
		if t.target.Dimension != "" && v.TrackLodestone != nil {
			id = v.TrackLodestone(t.target)
		}
		tag["trackingHandle"] = id
	}
	if contents, ok := f["container"].([]parsed); ok {
		var list []map[string]any
		for i, slot := range contents {
			if slot.Count == 0 {
				continue
			}
			item := v.nested(slot)
			item["Slot"] = byte(i)
			list = append(list, item)
		}
		tag["Items"] = list
	}
	if len(tag) > 0 {
		out.NBTData = tag
	}
	return out
}

// Bundle returns a full dynamic container update. IDs correspond to Java
// order. Bedrock displays the contents in reverse order and needs 64 slots.
func (c Context) Bundle(s Stack, id int32, ids []int32) (*packet.InventoryContent, error) {
	storage, err := c.Bedrock(s, id)
	if err != nil || storage.Stack.NBTData["bundle_id"] == nil {
		return nil, ErrInvalid
	}
	p, err := c.parse(s)
	if err != nil {
		return nil, err
	}
	slots, _ := p.fields["bundle_contents"].([]parsed)
	if len(ids) != len(slots) || len(ids) > 64 {
		return nil, errors.New("invalid bundle slot count")
	}
	pk := &packet.InventoryContent{WindowID: 125, Content: make([]protocol.ItemInstance, 64), Container: protocol.FullContainerName{ContainerID: protocol.ContainerDynamic, DynamicContainerID: protocol.Option(uint32(id))}, StorageItem: storage}
	v := view{Context: c, budget: maxBytes}
	seen := map[int32]bool{id: true}
	for i, slot := range slots {
		if ids[i] <= 0 || seen[ids[i]] {
			return nil, ErrInvalid
		}
		seen[ids[i]] = true
		pk.Content[len(slots)-1-i] = protocol.ItemInstance{StackNetworkID: ids[i], Stack: v.item(slot, ids[i])}
	}
	if v.budget < 0 {
		return nil, ErrInvalid
	}
	return pk, nil
}

// BundleContents returns Java order, which is the reverse of the Bedrock
// dynamic container. The returned patches own their component data.
func (c Context) BundleContents(s Stack) ([]Stack, error) {
	p, err := c.parse(s)
	if err != nil {
		return nil, err
	}
	slots, _ := p.fields["bundle_contents"].([]parsed)
	if len(slots) > 64 {
		return nil, ErrInvalid
	}
	out := make([]Stack, len(slots))
	for i, slot := range slots {
		out[i] = slot.Stack
		for j, a := range slot.Added {
			out[i].Added[j].Data = slices.Clone(a.Data)
		}
	}
	return out, nil
}

// BannerPatternID resolves a Bedrock loom pattern in the session registry.
func (c Context) BannerPatternID(shortCode string) (int32, bool) {
	if shortCode == "" || len(shortCode) > 4 || len(c.BannerPatterns) > maxCollection {
		return 0, false
	}
	for i, name := range c.BannerPatterns {
		if bannerCodes[short(name)] == shortCode {
			return int32(i), true
		}
	}
	return 0, false
}

// HeadTexture returns the unmodified textures property, without a network
// lookup. A profile's separate skin override is not a textures property.
func HeadTexture(s Stack) string {
	property, _ := HeadProfile(s)
	return property
}

// HeadProfile returns the Java texture property and profile UUID of a player head.
func HeadProfile(s Stack) (string, [16]byte) {
	if JavaName(s.ID) == "minecraft:player_head" {
		if p, err := (Context{}).parse(s); err == nil {
			head, _ := p.fields["profile"].(profile)
			return head.property, head.owner
		}
	}
	return "", [16]byte{}
}

// EnchantmentID maps the session's Java registry to a Bedrock enchantment.
func (c Context) EnchantmentID(java int32) (byte, bool) {
	id := slices.Index(enchantments, short(lookup(c.Enchantments, java)))
	if id < 0 {
		return 0, false
	}
	return byte(id), true
}

func (v *view) nested(slot parsed) map[string]any {
	inner := v.item(slot, 0)
	name := table.Registry[table.Items[slot.ID].Index].Name
	if inner.NetworkID == lodestoneID {
		name = "minecraft:lodestone_compass"
	}
	item := map[string]any{"Name": name, "Count": byte(inner.Count), "Damage": int16(inner.MetadataValue)}
	if len(inner.NBTData) > 0 {
		item["tag"] = inner.NBTData
	}
	return item
}
