package world

import (
	"strconv"
	"strings"

	"github.com/df-mc/dragonfly/server/item"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world/data"
)

var dyes = item.Colours()

func dye(name string) byte {
	for i, c := range dyes {
		if c.String() == name {
			return byte(i)
		}
	}
	return 15
}

func plainText(v any) string {
	var text strings.Builder
	var visit func(any)
	visit = func(v any) {
		switch part := v.(type) {
		case string:
			text.WriteString(part)
		case compound:
			visit(first(part, "text", "fallback", "translate", ""))
			visit(part["extra"])
		case []any:
			for _, child := range part {
				visit(child)
			}
		}
	}
	visit(v)
	return text.String()
}

func (h ActorHooks) render(component any) string {
	if component == nil {
		return ""
	}
	if h.Render != nil {
		return h.Render(component)
	}
	return plainText(component)
}

func (h ActorHooks) signText(side compound, width int) compound {
	var lines [4]string
	for i, v := range list(side["messages"]) {
		if i == 4 {
			break
		}
		lines[i] = signLine(strings.ReplaceAll(h.render(v), "\n", " "), width)
	}
	out := compound{"Text": strings.TrimRight(strings.Join(lines[:], "\n"), "\n"), "IgnoreLighting": flag(integer(side["has_glowing_text"]) != 0)}
	if color := str(side["color"]); color != "" {
		c := dyes[dye(color)].SignRGBA()
		if color == "white" {
			c.R, c.G, c.B = 249, 255, 254
		}
		out["SignTextColor"] = int32(c.A)<<24 | int32(c.R)<<16 | int32(c.G)<<8 | int32(c.B)
	}
	return out
}

// Java hides overlong text. Bedrock would wrap it into the next line.
func signLine(line string, width int) string {
	format := false
	for i, r := range line {
		if format {
			format = false
			continue
		}
		if r == '§' {
			format = true
			continue
		}
		width -= glyphWidth(r)
		if width <= 0 {
			return line[:i]
		}
	}
	return line
}

func glyphWidth(r rune) int {
	switch r {
	case '!', ',', '.', ':', ';', 'i', '|', '¡':
		return 2
	case '\'', 'l', 'ì', 'í':
		return 3
	case ' ', 'I', '[', ']', 't', '×', 'ï':
		return 4
	case '"', '(', ')', '*', '<', '>', 'f', 'k', '{', '}':
		return 5
	case '@', '~', '®':
		return 7
	default:
		return 6
	}
}

// WrapSign keeps explicit line breaks and moves whole words to the next line when possible.
func WrapSign(lines [4]string, hanging bool) (out [4]string) {
	limit := 90
	if hanging {
		limit = 60
	}
	next := 0
	for _, line := range lines {
		for next < len(out) {
			width, space, end := 0, -1, len(line)
			for i, r := range line {
				width += glyphWidth(r)
				if r == ' ' {
					space = i
				}
				if width > limit {
					end = i
					break
				}
			}
			if end == len(line) {
				out[next] = line
				next++
				break
			}
			if space > 0 && next < 3 {
				out[next], line = line[:space], line[space+1:]
			} else {
				out[next], line = line[:end], line[end:]
			}
			next++
		}
	}
	return out
}

var codes = map[string]string{
	"base": "b", "square_bottom_left": "bl", "square_bottom_right": "br", "square_top_left": "tl", "square_top_right": "tr",
	"stripe_bottom": "bs", "stripe_top": "ts", "stripe_left": "ls", "stripe_right": "rs", "stripe_center": "cs", "stripe_middle": "ms",
	"stripe_downright": "drs", "stripe_downleft": "dls", "small_stripes": "ss", "cross": "cr", "straight_cross": "sc", "triangle_bottom": "bt",
	"triangle_top": "tt", "triangles_bottom": "bts", "triangles_top": "tts", "diagonal_left": "ld", "diagonal_up_right": "rd", "diagonal_up_left": "lud",
	"diagonal_right": "rud", "circle": "mc", "rhombus": "mr", "half_vertical": "vh", "half_horizontal": "hh", "half_vertical_right": "vhr",
	"half_horizontal_bottom": "hhb", "border": "bo", "curly_border": "cbo", "gradient": "gra", "gradient_up": "gru", "bricks": "bri", "globe": "glb",
	"creeper": "cre", "skull": "sku", "flower": "flo", "mojang": "moj", "piglin": "pig", "flow": "flw", "guster": "gus",
}

func patterns(values []any) []compound {
	var out []compound
	for _, v := range values {
		p := obj(v)
		if code, ok := codes[strings.TrimPrefix(str(p["pattern"]), "minecraft:")]; ok {
			out = append(out, compound{"Pattern": code, "Color": int32(15 - dye(str(p["color"])))})
			if len(out) == 20 {
				break
			}
		}
	}
	return out
}

func (h ActorHooks) items(n, tag compound, a data.Actor) {
	put := func(dst compound, key string, v any) compound {
		if h.Item == nil || obj(v) == nil {
			return nil
		}
		item := h.Item(obj(v))
		if len(item) > 0 {
			dst[key] = item
		}
		return item
	}
	switch a.Kind {
	case "shelf":
		// Bedrock selects the shelf slot by list index.
		items := []compound{emptyItem(), emptyItem(), emptyItem()}
		if h.Item != nil {
			for _, v := range list(tag["Items"]) {
				stack := obj(v)
				slot := integer(stack["Slot"])
				if stack != nil && slot >= 0 && slot < 3 {
					if it := h.Item(stack); len(it) != 0 {
						items[slot] = it
					}
				}
			}
		}
		n["Items"] = items
	case "campfire":
		times := ints(tag["CookingTimes"])
		for i, v := range list(tag["Items"]) {
			if i >= 4 {
				break
			}
			slot := int(integer(obj(v)["Slot"]))
			if slot < 0 || slot >= 4 {
				continue
			}
			suffix := strconv.Itoa(slot + 1)
			if put(n, "Item"+suffix, v) != nil && slot < len(times) {
				n["ItemTime"+suffix] = times[slot]
			}
		}
	case "decorated_pot":
		sherds := []string{"minecraft:brick", "minecraft:brick", "minecraft:brick", "minecraft:brick"}
		for i, v := range list(tag["sherds"]) {
			if i >= 4 {
				break
			}
			if s := str(v); s != "" {
				sherds[i] = strings.Replace(s, "_pottery_pattern", "_pottery_sherd", 1)
			}
		}
		if sides := obj(tag["sherds"]); sides != nil {
			for i, key := range []string{"back", "left", "right", "front"} {
				sherds[i] = sherd(obj(sides[key]))
			}
		}
		n["sherds"] = sherds
		put(n, "item", tag["item"])
	case "lectern":
		book := put(n, "book", tag["Book"])
		held := len(book) > 0
		if !held && a.Props["has_book"] == "true" {
			// Java never says which book it is until someone opens it, and the client crashes if hasBook has no book.
			n["book"] = compound{"Name": "minecraft:writable_book", "Count": byte(1), "Damage": int16(0)}
			held = true
		}
		n["hasBook"] = flag(held)
		n["page"] = max(int32(0), integer(tag["Page"])/2)
		n["totalPages"] = int32(len(list(obj(book["tag"])["pages"])))
		if held {
			n["totalPages"] = max(int32(1), n["totalPages"].(int32))
		}
	case "brushable_block":
		dir := integer(tag["hit_direction"])
		if tag["hit_direction"] != nil && dir >= 0 && dir <= 5 && h.Item != nil {
			stack := obj(tag["item"])
			if len(stack) == 0 || str(stack["id"]) == "minecraft:air" {
				return
			}
			if item := h.Item(stack); len(item) != 0 {
				n["item"] = compound{"Name": str(item["Name"]), "Count": byte(integer(item["Count"]))}
				n["brush_direction"] = byte(dir)
				n["brush_count"] = int32(number(a.Props["dusted"]))
				n["type"] = a.Name
			}
		}
	case "jukebox":
		put(n, "RecordItem", first(tag, "item", "RecordItem"))
	case "vault":
		src := obj(tag["shared_data"])
		n["display_item"] = emptyItem()
		put(n, "display_item", src["display_item"])
		var connected []int64
		for _, v := range list(src["connected_players"]) {
			if id, ok := h.entity(v); ok {
				connected = append(connected, id)
			}
		}
		n["connected_players"] = connected
		n["connected_particle_range"] = float32(4.5)
		if r, ok := src["connected_particles_range"].(float64); ok && r >= 0 && r <= 128 {
			n["connected_particle_range"] = float32(r)
		}

	default:
		if h.Item == nil {
			return
		}
		var items []compound
		for i, v := range list(tag["Items"]) {
			if i >= 54 {
				break
			}
			stack := obj(v)
			if stack == nil {
				continue
			}
			slot := integer(stack["Slot"])
			if slot < 0 || slot >= 54 {
				continue
			}
			if translated := h.Item(stack); len(translated) > 0 {
				translated["Slot"] = byte(slot)
				items = append(items, translated)
			}
		}
		if len(items) > 0 {
			n["Items"] = items
		}
	}
}

func emptyItem() compound { return compound{"Name": "", "Count": byte(0), "Damage": int16(0)} }

func ominous(layers []compound) bool {
	codes := [...]string{"mr", "bs", "cs", "bo", "ms", "hh", "mc", "bo"}
	colors := [...]int32{6, 7, 8, 7, 0, 7, 7, 0}
	if len(layers) != len(codes) {
		return false
	}
	for i, layer := range layers {
		if layer["Pattern"] != codes[i] || layer["Color"] != colors[i] {
			return false
		}
	}
	return true
}

func sherd(stack compound) string {
	components := obj(stack["components"])
	if _, removed := components["!minecraft:provides_pottery_pattern"]; removed {
		return "minecraft:brick"
	}
	name := strings.TrimPrefix(str(stack["id"]), "minecraft:")
	if pattern := str(components["minecraft:provides_pottery_pattern"]); pattern != "" {
		name = strings.TrimSuffix(strings.TrimPrefix(pattern, "minecraft:"), "_pottery_pattern") + "_pottery_sherd"
	}
	switch strings.TrimSuffix(name, "_pottery_sherd") {
	case "angler", "archer", "arms_up", "blade", "brewer", "burn", "danger", "explorer", "flow", "friend", "guster", "heart", "heartbreak", "howl", "miner", "mourner", "plenty", "prize", "scrape", "sheaf", "shelter", "skull", "snort":
		if strings.HasSuffix(name, "_pottery_sherd") {
			return "minecraft:" + name
		}
	}
	return "minecraft:brick"
}

func structure(n, tag compound) {
	n["structureName"], n["dataField"] = str(tag["name"]), str(tag["metadata"])
	n["data"] = int32(1)
	switch strings.ToUpper(str(tag["mode"])) {
	case "LOAD":
		n["data"] = int32(2)
	case "CORNER":
		n["data"] = int32(3)
	case "DATA":
		n["data"] = int32(4)
	}
	mirror := map[string]byte{"FRONT_BACK": 1, "LEFT_RIGHT": 2}[strings.ToUpper(str(tag["mirror"]))]
	rotation := map[string]byte{"CLOCKWISE_90": 1, "CLOCKWISE_180": 2, "COUNTERCLOCKWISE_90": 3}[strings.ToUpper(str(tag["rotation"]))]
	n["mirror"], n["rotation"] = mirror, rotation
	n["ignoreEntities"], n["isPowered"], n["showBoundingBox"] = byte(integer(tag["ignoreEntities"])), byte(integer(tag["powered"])), byte(integer(tag["showboundingbox"]))
	n["seed"] = long(tag["seed"])
	integrity, _ := tag["integrity"].(float32)
	n["integrity"] = integrity
	x, z := integer(tag["sizeX"]), integer(tag["sizeZ"])
	n["xStructureSize"], n["yStructureSize"], n["zStructureSize"] = x, integer(tag["sizeY"]), z
	dx, dz := StructureOffset(x, z, mirror, rotation)
	n["xStructureOffset"], n["zStructureOffset"] = integer(tag["posX"])+dx, integer(tag["posZ"])+dz
	n["yStructureOffset"] = integer(tag["posY"])
}

// StructureOffset converts Java's rotation origin to Bedrock's minimum corner.
func StructureOffset(x, z int32, mirror, rotation byte) (int32, int32) {
	dx, dz := max(1, x)-1, max(1, z)-1
	if mirror == 1 {
		dx = -dx
	}
	if mirror == 2 {
		dz = -dz
	}
	for range rotation {
		dx, dz = -dz, dx
	}
	return min(dx, 0), min(dz, 0)
}
