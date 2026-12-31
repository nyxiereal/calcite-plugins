package items

import (
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items/data"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// RecipeBook belongs to one Java session. Apply packets without their IDs.
// Updates are atomic, so a failed decode leaves the previous book intact.
type RecipeBook struct {
	properties map[string][]int32
	cuts       []display
	entries    map[int32]display
}
type display struct {
	id, kind, width, height int32
	inputs                  []ingredient
	result, station         ingredient
	ticks                   int32
	experience              float32
	size                    int
}
type ingredient struct {
	choices           []Stack
	tag               string
	trim, empty, wild bool
}

// RecipeRef links a displayed recipe to its server action. A selectable
// stonecutter recipe has a button number relative to the current input and
// may have no display in the Java recipe book.
type RecipeRef struct {
	DisplayID          int32
	Station            string
	StoneInput, Button int32
	CookingTicks       int32
	Experience         float32
}
type Recipes struct {
	Data             *packet.CraftingData
	refs             map[uint32]RecipeRef
	Skipped, Limited int
}

func (s Recipes) Lookup(id uint32) (RecipeRef, bool) { ref, ok := s.refs[id]; return ref, ok }
func (b *RecipeBook) Allows(property string, id int32) bool {
	_, ok := slices.BinarySearch(b.properties[property], id)
	return ok
}

func (r *reader) ingredient(h holderSet) ingredient {
	x := ingredient{tag: h.tag}
	for _, id := range h.ids {
		r.check(id > 0 && int(id) < len(table.Items))
		x.choices = append(x.choices, Stack{ID: id, Count: 1})
	}
	return x
}

func (r *reader) slot(d int) ingredient {
	if d >= maxDepth || !r.spend(1) {
		r.err = ErrInvalid
		return ingredient{}
	}
	switch r.id() {
	case 0:
		return ingredient{empty: true}
	case 1:
		return ingredient{wild: true}
	case 2:
		x := r.slot(d + 1)
		x.wild = true
		return x
	case 3:
		x := r.slot(d + 1)
		r.check(ComponentName(r.id()) != "")
		return x
	case 4:
		return r.ingredient(holderSet{ids: []int32{r.id()}})
	case 5:
		stack := r.stack(d+1, template, false).Stack
		stack.ownData()
		return ingredient{choices: []Stack{stack}}
	case 6:
		return r.ingredient(r.holders())
	case 7:
		r.slot(d + 1)
		x := r.slot(d + 1)
		x.wild = true
		return x
	case 8:
		r.slot(d + 1)
		r.slot(d + 1)
		r.holder(nil, "pattern", d+1)
		return ingredient{trim: true}
	case 9:
		x := r.slot(d + 1)
		r.slot(d + 1)
		return x
	case 10:
		var x ingredient
		for range r.count(maxCollection) {
			part := r.slot(d + 1)
			if !r.spend(len(part.choices)) || len(x.choices)+len(part.choices) > maxCollection {
				r.err = ErrInvalid
				break
			}
			x.choices = append(x.choices, part.choices...)
		}
		return x
	default:
		r.err = ErrInvalid
		return ingredient{}
	}
}
func (r *reader) display() display {
	before := len(r.b)
	v := display{id: r.id(), kind: r.id()}
	r.check(v.id < (1<<20)-1)
	switch v.kind {
	case 0, 1:
		if v.kind == 1 {
			v.width = r.id()
			v.height = r.id()
			r.check(v.width >= 1 && v.width <= 3 && v.height >= 1 && v.height <= 3)
		}
		n := r.count(9)
		r.check(n > 0 && (v.kind == 0 || int(v.width*v.height) == n))
		for range n {
			v.inputs = append(v.inputs, r.slot(0))
		}
	case 2:
		v.inputs = []ingredient{r.slot(0)}
		r.slot(0)
	case 3:
		v.inputs = []ingredient{r.slot(0)}
	case 4:
		v.inputs = []ingredient{r.slot(0), r.slot(0), r.slot(0)}
	default:
		r.err = ErrInvalid
	}
	v.result = r.slot(0)
	v.station = r.slot(0)
	if v.kind == 2 {
		v.ticks = r.id()
		v.experience = r.float()
	}
	r.id()
	r.id() // Optional group, then recipe book category.
	if r.flag() {
		for range r.count(64) {
			r.holders()
		}
	}
	r.u8()
	v.size = before - len(r.b)
	return v
}
func recipeReader(data []byte) *reader {
	r := &reader{}
	if len(data) > maxBytes {
		r.err = ErrInvalid
	} else {
		r.b = data
	}
	return r
}
func (b *RecipeBook) Update(data []byte) error {
	r := recipeReader(data)
	sets := map[string][]int32{}
	for range r.count(256) {
		key := r.str()
		if _, ok := sets[key]; ok {
			return ErrInvalid
		}
		var ids []int32
		for range r.count(maxCollection) {
			id := r.id()
			r.check(int(id) < len(table.Items))
			ids = append(ids, id)
		}
		slices.Sort(ids)
		sets[key] = slices.Compact(ids)
	}
	var cuts []display
	for range r.count(maxCollection) {
		input := r.ingredient(r.holders())
		cuts = append(cuts, display{id: -1, kind: 3, inputs: []ingredient{input}, result: r.slot(0)})
	}
	if r.err != nil || len(r.b) > 0 {
		return ErrInvalid
	}
	b.properties, b.cuts = sets, cuts
	return nil
}
func (b *RecipeBook) Add(data []byte) error {
	r := recipeReader(data)
	next := map[int32]display{}
	for range r.count(maxCollection) {
		v := r.display()
		if _, dup := next[v.id]; dup || r.err != nil {
			return ErrInvalid
		}
		next[v.id] = v
	}
	replace := r.flag()
	if r.err != nil || len(r.b) > 0 {
		return ErrInvalid
	}
	if !replace {
		for id, old := range b.entries {
			if _, ok := next[id]; !ok {
				next[id] = old
			}
		}
	}
	size := 0
	for _, v := range next {
		size += v.size
	}
	if size > maxBytes || len(next) > maxCollection {
		return ErrInvalid
	}
	b.entries = next
	return nil
}
func (b *RecipeBook) Remove(data []byte) error {
	r := recipeReader(data)
	var ids []int32
	for range r.count(maxCollection) {
		ids = append(ids, r.id())
	}
	if r.err != nil || len(r.b) > 0 {
		return ErrInvalid
	}
	for _, id := range ids {
		delete(b.entries, id)
	}
	return nil
}

func (v *view) choices(input ingredient) []Stack {
	if input.tag == "" {
		return input.choices
	}
	ids := v.ItemTags[input.tag]
	v.budget -= len(ids) * 8
	if v.budget < 0 {
		return nil
	}
	if len(ids) > maxCollection {
		return nil
	}
	choices := make([]Stack, 0, len(ids))
	for _, id := range ids {
		if id > 0 && int(id) < len(table.Items) {
			choices = append(choices, Stack{ID: id, Count: 1})
		}
	}
	return choices
}
func (c Context) descriptor(in Stack, wild bool) p.ItemDescriptorCount {
	if in.Count == 0 {
		return p.ItemDescriptorCount{Descriptor: &p.InvalidItemDescriptor{}}
	}
	m := table.Items[in.ID]
	meta := int32(m.Meta)
	if wild {
		meta = 32767
	}
	return p.ItemDescriptorCount{Descriptor: &p.DefaultItemDescriptor{Name: table.Registry[m.Index].Name, MetadataValue: meta}, Count: in.Count}
}

// CraftingData builds a complete replacement. Network IDs reserve the low
// bits for ingredient variants, keeping unrelated entries stable on unlock.
func (b *RecipeBook) CraftingData(c Context) (Recipes, error) {
	out := Recipes{Data: &packet.CraftingData{ClearRecipes: true}, refs: map[uint32]RecipeRef{}}
	b.brewing(out.Data)
	ids := make([]int32, 0, len(b.entries))
	for id := range b.entries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	v := view{Context: c, budget: maxBytes}
	type cutKey struct{ input, output, count int32 }
	cutIDs := map[cutKey]int32{}
	for _, id := range ids {
		x := b.entries[id]
		if x.kind == 3 && len(b.cuts) > 0 {
			if len(x.result.choices) == 1 {
				result := x.result.choices[0]
				for _, s := range v.choices(x.inputs[0]) {
					cutIDs[cutKey{s.ID, result.ID, result.Count}] = id
				}
			}
			continue
		}
		if err := out.add(b, &v, x, uint32(id+1)<<10, RecipeRef{DisplayID: id, Button: -1, CookingTicks: x.ticks, Experience: x.experience}); err != nil {
			return Recipes{}, err
		}
	}
	buttons := map[int32]int32{}
	for i, x := range b.cuts {
		choices := v.choices(x.inputs[0])
		if len(choices) == 0 || len(x.result.choices) != 1 {
			for _, choice := range choices {
				buttons[choice.ID]++
			}
			out.Skipped++
			continue
		}
		result := x.result.choices[0]
		for _, s := range choices {
			key := cutKey{s.ID, result.ID, result.Count}
			id, ok := cutIDs[key]
			if !ok {
				id = -1
			}
			ref := RecipeRef{DisplayID: id, Station: "stonecutter", StoneInput: s.ID, Button: buttons[s.ID]}
			buttons[s.ID]++
			x.inputs = []ingredient{{choices: []Stack{s}}}
			netID := uint32(1<<30) | uint32(i)<<11 | uint32(s.ID)
			if err := out.add(b, &v, x, netID, ref); err != nil {
				return Recipes{}, err
			}
		}
	}
	if v.budget < 0 {
		return Recipes{}, ErrInvalid
	}
	return out, nil
}

func (s *Recipes) add(book *RecipeBook, v *view, d display, base uint32, ref RecipeRef) error {
	if ref.Station == "" {
		if len(d.station.choices) != 1 {
			s.Skipped++
			return nil
		}
		ref.Station = short(JavaName(d.station.choices[0].ID))
	}
	if d.kind != 2 {
		ref.Station = []string{"crafting_table", "crafting_table", "", "stonecutter", "smithing_table"}[d.kind]
	}
	trim := d.kind == 4 && d.result.trim
	var output p.ItemStack
	before := v.budget
	if !trim {
		if len(d.result.choices) != 1 {
			s.Skipped++
			return nil
		}
		result := d.result.choices[0]
		for _, a := range result.Added {
			v.budget -= len(a.Data)
		}
		if v.budget < 0 {
			return ErrInvalid
		}
		parsed, err := v.parse(result)
		if err != nil {
			return err
		}
		output = v.item(parsed, 0)
	}
	if v.budget < 0 {
		return ErrInvalid
	}
	cost := before - v.budget
	var options [][]Stack
	total := 1
	for j, slot := range d.inputs {
		choices := v.choices(slot)
		var property string
		switch d.kind {
		case 2:
			property = "minecraft:" + ref.Station + "_input"
		case 4:
			property = [...]string{"minecraft:smithing_template", "minecraft:smithing_base", "minecraft:smithing_addition"}[j]
		}
		if _, ok := book.properties[property]; ok && property != "" {
			eligible := make([]Stack, 0, len(choices))
			for _, in := range choices {
				if book.Allows(property, in.ID) {
					eligible = append(eligible, in)
				}
			}
			choices = eligible
		}
		if slot.empty {
			choices = []Stack{{}}
		}
		if len(choices) == 0 {
			s.Skipped++
			return nil
		}
		options = append(options, choices)
		total = min(1025, total*len(choices))
	}
	// A grid of planks can have billions of combinations. In that case
	// show one uniform choice per variant and leave mixed grids to Java.
	limited := total > 1024
	if limited {
		total = 0
		for _, choices := range options {
			total = max(total, len(choices))
		}
		total = min(total, 1024)
		s.Limited++
	}
	v.budget -= (total - 1) * cost
	if v.budget < 0 || len(s.refs)+total > 16384 {
		return ErrInvalid
	}
	for i := range total {
		id := base + uint32(i)
		if _, dup := s.refs[id]; dup {
			return ErrInvalid
		}
		inputs := make([]p.ItemDescriptorCount, len(options))
		n := i
		for j, choices := range options {
			inputs[j] = v.descriptor(choices[n%len(choices)], d.inputs[j].wild)
			if !limited {
				n /= len(choices)
			}
		}
		key := fmt.Sprintf("isthmus:%d", id)
		var uid uuid.UUID
		binary.BigEndian.PutUint32(uid[12:], id)
		uid[6] = 0x40
		uid[8] = 0x80
		data := s.Data
		switch d.kind {
		case 1:
			data.ShapedRecipes = append(data.ShapedRecipes, p.ShapedRecipe{RecipeID: key, Width: d.width, Height: d.height, Input: inputs, Output: []p.ItemStack{output}, UUID: uid, Block: ref.Station, AssumeSymmetry: true, RecipeNetworkID: id})
		case 4:
			if trim {
				data.SmithingTrimRecipes = append(data.SmithingTrimRecipes, p.SmithingTrimRecipe{RecipeID: key, RecipeNetworkID: id, Template: inputs[0], Base: inputs[1], Addition: inputs[2], Block: ref.Station})
			} else {
				data.SmithingTransformRecipes = append(data.SmithingTransformRecipes, p.SmithingTransformRecipe{RecipeID: key, RecipeNetworkID: id, Template: inputs[0], Base: inputs[1], Addition: inputs[2], Block: ref.Station, Result: output})
			}
		default:
			// Protocol 2259 has no dedicated furnace vector. Keep its time and
			// experience on RecipeRef, and name the cooking station on the recipe.
			data.ShapelessRecipes = append(data.ShapelessRecipes, p.ShapelessRecipe{RecipeID: key, Input: inputs, Output: []p.ItemStack{output}, UUID: uid, Block: ref.Station, RecipeNetworkID: id})
		}
		s.refs[id] = ref
	}
	return nil
}

func (b *RecipeBook) brewing(outData *packet.CraftingData) {
	seen := map[p.PotionContainerChangeRecipe]bool{}
	for _, mix := range table.Brewing {
		if !b.Allows("minecraft:brewing_input", int32(mix[0])) || !b.Allows("minecraft:brewing_reagent", int32(mix[2])) {
			continue
		}
		in, reagent, out := table.Items[mix[0]], table.Items[mix[2]], table.Items[mix[3]]
		network := func(m data.Mapping) int32 { return int32(table.Registry[m.Index].ID) }
		if in.Index != out.Index {
			recipe := p.PotionContainerChangeRecipe{InputItemID: network(in), ReagentItemID: network(reagent), OutputItemID: network(out)}
			if !seen[recipe] {
				seen[recipe] = true
				outData.PotionContainerChangeRecipes = append(outData.PotionContainerChangeRecipes, recipe)
			}
			continue
		}
		outData.PotionRecipes = append(outData.PotionRecipes, p.PotionRecipe{InputPotionID: network(in), InputPotionMetadata: int32(potionMeta[mix[1]]), ReagentItemID: network(reagent), ReagentItemMetadata: int32(reagent.Meta), OutputPotionID: network(out), OutputPotionMetadata: int32(potionMeta[mix[4]])})
	}
}
