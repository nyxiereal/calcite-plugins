package items

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

var commonText = map[string]string{
	"block.minecraft.player_head.named": "%s's Head",
	"container.inventory":               "Inventory", "container.crafting": "Crafting", "container.chest": "Chest", "container.enderchest": "Ender Chest",
	"container.barrel": "Barrel", "container.shulkerBox": "Shulker Box", "container.furnace": "Furnace",
	"container.enchant": "Enchant", "container.repair": "Repair and Name", "container.brewing": "Brewing Stand",
	"item.minecraft.written_book": "Written Book", "item.minecraft.filled_map": "Map", "item.minecraft.bundle": "Bundle",
	"item.minecraft.potion": "Potion", "item.minecraft.shield": "Shield", "item.minecraft.enchanted_book": "Enchanted Book",
}

var colors = strings.Fields("black dark_blue dark_green dark_aqua dark_red dark_purple gold gray dark_gray blue green aqua red light_purple yellow white")
var chatRGB = []int32{0, 0x0000aa, 0x00aa00, 0x00aaaa, 0xaa0000, 0xaa00aa, 0xffaa00, 0xaaaaaa, 0x555555, 0x5555ff, 0x55ff55, 0x55ffff, 0xff5555, 0xff55ff, 0xffff55, 0xffffff}

func closest(color int32, palette []int32) int {
	best, dist := 0, 1<<30
	for i, rgb := range palette {
		d := 0
		for shift := 0; shift < 24; shift += 8 {
			delta := int(color>>shift&255) - int(rgb>>shift&255)
			d += delta * delta
		}
		if d < dist {
			best, dist = i, d
		}
	}
	return best
}

type style struct {
	color  string
	format [3]bool
}
type formatter struct {
	strings.Builder
	ctx     Context
	current style
	budget  int
}

func clipped(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
func (f *formatter) write(s string, st style) {
	if s == "" || f.Len() >= 16384 {
		return
	}
	if st != f.current {
		if f.current != (style{}) {
			f.WriteString("§r")
		}
		f.WriteString(st.color)
		for i, b := range st.format {
			if b {
				f.WriteString("§" + string("klo"[i]))
			}
		}
		f.current = st
	}
	f.WriteString(clipped(s, max(0, 16384-f.Len())))
}
func (f *formatter) render(v any, st style, d int) {
	if d >= maxDepth || f.budget <= 0 || f.Len() >= 16384 {
		return
	}
	f.budget--
	switch v := v.(type) {
	case string:
		f.write(v, st)
	case int8, int16, int32, int64, float32, float64:
		f.write(fmt.Sprint(v), st)
	case []any:
		for _, part := range v {
			if f.budget <= 0 || f.Len() >= 16384 {
				break
			}
			f.render(part, st, d+1)
		}
	case map[string]any:
		if name, ok := v["color"].(string); ok {
			if name == "reset" {
				st = style{}
			}
			for i, s := range colors {
				if s == name {
					st.color = "§" + string("0123456789abcdef"[i])
				}
			}
			if len(name) == 7 && name[0] == '#' {
				if rgb, err := strconv.ParseUint(name[1:], 16, 24); err == nil {
					st.color = "§" + string("0123456789abcdef"[closest(int32(rgb), chatRGB)])
				}
			}
		}
		for i, k := range []string{"obfuscated", "bold", "italic"} {
			switch flag := v[k].(type) {
			case bool:
				st.format[i] = flag
			case int8:
				st.format[i] = flag != 0
			case int32:
				st.format[i] = flag != 0
			}
		}
		if key, ok := v["translate"].(string); ok {
			pattern := f.ctx.Translations[clipped(key, 512)]
			if pattern == "" {
				pattern = commonText[key]
			}
			if pattern == "" {
				pattern, _ = v["fallback"].(string)
			}
			if pattern == "" {
				pattern = key
			}
			args, _ := v["with"].([]any)
			f.translate(clipped(pattern, 16384), args, st, d+1)
		} else if s, ok := v["text"]; ok {
			f.render(s, st, d+1)
		} else if key, ok := v["keybind"].(string); ok {
			f.write(key, st)
		}
		f.render(v["extra"], st, d+1)
	}
}
func (f *formatter) translate(s string, args []any, st style, d int) {
	next := 0
	for len(s) > 0 && f.budget > 0 && f.Len() < 16384 {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			f.write(s, st)
			return
		}
		f.budget--
		f.write(s[:i], st)
		s = s[i+1:]
		if strings.HasPrefix(s, "%") {
			f.write("%", st)
			s = s[1:]
			continue
		}
		n := 0
		for n < len(s) && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		idx := next
		if n > 0 && n < len(s) && s[n] == '$' {
			idx, _ = strconv.Atoi(s[:n])
			idx--
			s = s[n+1:]
		} else if strings.HasPrefix(s, "s") {
			next++
		}
		if strings.HasPrefix(s, "s") {
			if idx >= 0 && idx < len(args) {
				f.render(args[idx], st, d)
			}
			s = s[1:]
		} else {
			f.write("%", st)
		}
	}
}

// Text accepts decoded Java text (a string, compound or list). The session table overrides
// common English labels. Unmapped keys use the Java fallback, then the key itself.
func (c Context) Text(v any) string {
	if c.Render != nil {
		return c.Render(v)
	}
	f := formatter{ctx: c, budget: 4096}
	f.render(v, style{}, 0)
	return f.String()
}
