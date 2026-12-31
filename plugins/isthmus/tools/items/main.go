// Command items joins the pinned Java reports, Geyser mappings and world palette.
package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items/data"
)

const maxFallbacks = 0

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("run tools/items/generate.sh")
	}
	read := func(name string, v any) {
		b, err := os.ReadFile(filepath.Join(os.Args[1], name))
		check(err)
		check(json.Unmarshal(b, v))
	}
	var regs map[string]struct {
		Entries map[string]struct {
			ID int `json:"protocol_id"`
		}
	}
	read("generated/reports/registries.json", &regs)
	names := func(key string) []string {
		m := regs["minecraft:"+key].Entries
		out := make([]string, len(m))
		for name, e := range m {
			if e.ID < 0 || e.ID >= len(m) || out[e.ID] != "" {
				log.Fatal(key, name)
			}
			out[e.ID] = name
		}
		return out
	}
	var defaults []struct {
		Key        string
		ID         int
		Components map[string][]byte
	}
	read("item_data_components.json", &defaults)
	var maps map[string]struct {
		Bedrock                                 string `json:"bedrock_identifier"`
		Meta                                    uint32 `json:"bedrock_data"`
		FirstBlockRuntimeID, LastBlockRuntimeID int
		Block                                   bool `json:"is_block"`
	}
	read("items.json", &maps)
	var states []data.Entry
	read("runtime_item_states.26_70.json", &states)
	indexes := map[string]int{}
	ids := map[int16]bool{}
	for i, e := range states {
		if _, ok := indexes[e.Name]; ok || ids[e.ID] || e.ID == 0 {
			log.Fatal(e.Name)
		}
		indexes[e.Name] = i
		ids[e.ID] = true
	}
	var creative catalogue
	read("creative_items.26_70.json", &creative)
	groups, variants, display := creative.variants(indexes)
	if len(variants) != 2015 || len(groups) != 124 {
		log.Fatal("wrong creative catalogue")
	}
	var blocks map[string]struct {
		States []struct {
			ID      int
			Default bool
		}
	}
	read("generated/reports/blocks.json", &blocks)
	def := map[int]int{}
	for _, block := range blocks {
		for _, s := range block.States {
			if s.Default {
				def[block.States[0].ID] = s.ID
			}
		}
	}
	file, err := os.Open("internal/world/states.bin.gz")
	check(err)
	defer file.Close()
	reader, err := gzip.NewReader(file)
	check(err)
	palette, err := io.ReadAll(reader)
	check(err)
	check(reader.Close())
	const offset = 25047 * 4
	java := names("item")
	if len(java) != 1686 || len(defaults) != len(java) || len(states) != 2109 || len(palette) != offset+37840*3 || len(names("data_component_type")) != 123 {
		log.Fatal("unexpected protocol version")
	}
	var items []data.Mapping
	fallbacks := 0
	for id, name := range java {
		m := maps[name]
		i, ok := indexes[m.Bedrock]
		if !ok {
			log.Printf("missing %s", name)
			fallbacks++
		}
		d := defaults[id]
		maxStack := d.Components["minecraft:max_stack_size"]
		if d.ID != id || d.Key != name || len(maxStack) != 2 || maxStack[0] != 1 || maxStack[1] == 0 {
			log.Fatal("default mismatch ", name)
		}
		item := data.Mapping{Name: name, Index: i, Meta: m.Meta, Max: int32(maxStack[1])}
		if v, ok := display[m.Bedrock]; ok && m.Block {
			item.RID, item.Hash = v.RID, v.Hash
			// Legacy block metadata is obsolete for variants with their own ID.
			if m.Bedrock != "minecraft:bed" && m.Bedrock != "minecraft:banner" {
				item.Meta = v.Meta
			}
		} else if m.Block && name != "minecraft:structure_void" && name != "minecraft:structure_block" {
			state, ok := def[m.FirstBlockRuntimeID]
			if !ok || state > m.LastBlockRuntimeID {
				log.Fatal("block mismatch ", name)
			}
			item.RID = binary.LittleEndian.Uint16(palette[offset+state*3:])
			item.Hash = binary.LittleEndian.Uint32(palette[4*int(item.RID):])
			if item.RID == 1826 || item.Hash == 0 {
				fallbacks++
				log.Print(name)
			}
		}
		items = append(items, item)
	}
	// An exact Java name wins over Bedrock aliases such as debug_stick
	// and knowledge_book. Beds and banners use metadata to pick a colour.
	hidden := 0
	for i, v := range variants {
		name := states[v.Index].Name
		// Extended mundane and decay have no Java match. The second map
		// and three stew flavours are duplicates once represented in Java.
		if (name == "minecraft:potion" || name == "minecraft:splash_potion" || name == "minecraft:lingering_potion") && (v.Meta == 2 || v.Meta == 36) ||
			name == "minecraft:arrow" && v.Meta == 37 ||
			name == "minecraft:empty_map" && v.Meta == 2 ||
			name == "minecraft:suspicious_stew" && (v.Meta == 6 || v.Meta == 10 || v.Meta == 11) {
			hidden++
			continue
		}
		for id, m := range items {
			if m.Index != v.Index {
				continue
			}
			if name == m.Name {
				variants[i].Java = int32(id)
				break
			}
			if name == "minecraft:banner" || name == "minecraft:bed" {
				if m.Meta != v.Meta {
					continue
				}
			}
			variants[i].Java = int32(id)
		}
		if variants[i].Java == 0 {
			log.Fatal("no Java preset for ", name)
		}
	}
	brew := brewing(java, names("potion"))
	fmt.Printf("%d Java, %d Bedrock, %d creative (%d unavailable or duplicate), %d brewing, %d fallbacks (limit %d)\n", len(items), len(states), len(variants)-hidden, hidden, len(brew), fallbacks, maxFallbacks)
	if hidden != 11 {
		log.Fatal("unexpected unavailable creative count")
	}
	if fallbacks > maxFallbacks {
		log.Fatal("too many missing mappings")
	}
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	check(json.NewEncoder(w).Encode(data.Table{Items: items, Registry: states, Components: names("data_component_type"), Blocks: names("block"), Menus: names("menu"), Potions: names("potion"), Effects: names("mob_effect"), Brewing: brew, Groups: groups, Creative: variants}))
	check(w.Close())
	check(os.WriteFile("internal/items/table.json.gz", out.Bytes(), 0644))
}

func brewing(items, potions []string) [][5]int {
	ids := map[string]int{}
	for i, n := range items {
		ids[n] = i
	}
	potion := map[string]int{}
	for i, n := range potions {
		potion[n] = i
	}
	z, err := zip.OpenReader(filepath.Join(os.Args[1], "versions/26.4.1/server-26.4.1.jar"))
	check(err)
	defer z.Close()
	var mixes [][5]int
	for _, f := range z.File {
		if !strings.HasPrefix(f.Name, "data/minecraft/recipe/brewing/") || !strings.HasSuffix(f.Name, ".json") {
			continue
		}
		var recipe struct {
			Input struct {
				Item     string
				Contents struct{ Potions string } `json:"potion_contents"`
			}
			Reagent struct{ Item string }
			Output  struct {
				ID         string
				Components map[string]struct{ Potion string }
			}
		}
		r, err := f.Open()
		check(err)
		check(json.NewDecoder(r).Decode(&recipe))
		check(r.Close())
		in, ok := potion[recipe.Input.Contents.Potions]
		out, found := potion[recipe.Output.Components["minecraft:potion_contents"].Potion]
		mix := [5]int{ids[recipe.Input.Item], in, ids[recipe.Reagent.Item], ids[recipe.Output.ID], out}
		if !ok || !found || mix[0] == 0 || mix[2] == 0 || mix[3] == 0 {
			log.Fatal(f.Name)
		}
		mixes = append(mixes, mix)
	}
	if len(mixes) != 292 {
		log.Fatal("incomplete brewing data")
	}
	return mixes
}
