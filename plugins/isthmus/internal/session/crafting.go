package session

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Java can send the preview a tick after a book placement, trade or button.
type pendingCraft struct {
	output       int
	destinations []craftDestination
	expected     p.ItemType
	sell         items.Stack
	request      int32
	times        int32
	ttl          int
	consumed     map[int]int32
	use          map[int]int32       // what one craft takes from each input slot
	filled       map[int]items.Stack // the slots this craft uses, as they are once the grid is filled
}
type craftDestination struct {
	slot      int
	id, count int32
}

// Bedrock's built-in map extending, cloning, upgrading and locking recipes.
var cartographyRecipes = []p.MultiRecipe{
	{UUID: uuid.MustParse("8b36268c-1829-483c-a0f1-993b7156a8f2"), RecipeNetworkID: 1},
	{UUID: uuid.MustParse("442d85ed-8272-4543-a6f1-418f90ded05d"), RecipeNetworkID: 2},
	{UUID: uuid.MustParse("98c84b38-1085-46bd-b1ce-dd38c159e6cc"), RecipeNetworkID: 3},
	{UUID: uuid.MustParse("602234e4-cac1-4353-8bb7-b1ebff70024b"), RecipeNetworkID: 4},
}

func (i *inventory) crafting() {
	on(i.session, func(e java.RecipeUpdate) {
		if err := e.Apply(&i.recipes); err != nil {
			i.err = err
			return
		}
		i.recipeDirty = true
		if e.Operation == java.RecipeProperties {
			i.recipeReload = true
		}
	})
	on(i.session, func(java.Reconfiguring) {
		i.recipes = items.RecipeBook{}
		i.available = items.Recipes{}
		i.recipeDirty, i.recipeReload = false, false
		i.recipeIDs = nil
		i.grids = nil
		i.products = nil
	})
	on(i.session, func(e java.GhostRecipe) {
		if e.ContainerID == i.menu.id {
			i.cancelCraft()
			i.sync()
		}
	})
	on(i.session, func(tick) {
		if i.recipeDirty {
			i.send(i.recipePackets()...)
		}
		if m := i.menu; i.ready && !i.blocked() && !m.gridAt.IsZero() && !time.Now().Before(m.gridAt) {
			m.gridAt = time.Time{}
			i.gridRecipe(true)
		}
		if m := i.menu; i.ready && !i.blocked() && !m.quiet.IsZero() && m.pending == nil && time.Now().After(m.quiet) {
			m.quiet = time.Time{}
			for n := range m.slots {
				if m.gridSlot(n) {
					i.sendSlot(m, n)
				}
			}
		}
		if c := i.menu.pending; c != nil {
			c.ttl--
			if c.ttl <= 0 {
				i.cancelCraft()
				i.sync()
			}
		}
	})
	on(i.session, func(e *packet.FilterText) {
		if e.FromServer || i.menu.layout.ContainerType != p.ContainerTypeAnvil || !validRename(e.Text) {
			return
		}
		i.forward(i.java.RenameItem(e.Text))
		i.send(&packet.FilterText{Text: e.Text, FromServer: true})
	})
}

// Bedrock 26.71 can crash on the next click if its active recipe list was cleared.
func (i *inventory) recipePackets() []packet.Packet {
	full := i.recipeReload || i.recipeIDs == nil
	if full && (i.closing != nil || i.menu != &i.own || i.own.opened || i.own.pending != nil || i.cursor.stack.Count != 0) {
		return nil
	}
	if full {
		for _, slot := range i.player[1:5] {
			if slot.stack.Count != 0 {
				return nil
			}
		}
	}
	i.recipeDirty, i.recipeReload = false, false
	data, err := i.recipes.CraftingData(i.ctx)
	if err != nil {
		i.available = items.Recipes{}
		i.products = nil
		if i.recipeIDs != nil {
			return nil
		}
		data.Data = &packet.CraftingData{}
	}
	d := data.Data
	d.ClearRecipes = full
	add := &packet.UnlockedRecipes{UnlockType: packet.UnlockedRecipesTypeNewlyUnlocked}
	remove := &packet.UnlockedRecipes{UnlockType: packet.UnlockedRecipesTypeRemoveUnlocked}
	if full {
		d.MultiRecipes = cartographyRecipes
		i.recipeIDs = make(map[uint32]string)
		add.UnlockType = packet.UnlockedRecipesTypeInitiallyUnlocked
	} else {
		d.PotionRecipes = nil
		d.PotionContainerChangeRecipes = nil
		for id, key := range i.recipeIDs {
			if _, ok := data.Lookup(id); !ok && key != "" {
				remove.Recipes = append(remove.Recipes, key)
				i.recipeIDs[id] = ""
			}
		}
	}
	i.products = make(map[uint32]craftRecipe)
	// Removing a recipe locks it. The client keeps its definition until a full reload.
	known := func(id uint32, key string, output []p.ItemStack, width int32, inputs []p.ItemDescriptorCount) bool {
		old, ok := i.recipeIDs[id]
		if key != "" && old == "" {
			add.Recipes = append(add.Recipes, key)
		}
		i.recipeIDs[id] = key
		if len(output) > 0 {
			i.products[id] = craftRecipe{output: output[0].ItemType, width: int(width), inputs: inputs}
		}
		return ok
	}
	d.ShapedRecipes = slices.DeleteFunc(d.ShapedRecipes, func(r p.ShapedRecipe) bool {
		return known(r.RecipeNetworkID, r.RecipeID, r.Output, r.Width, r.Input)
	})
	furnace := false
	d.ShapelessRecipes = slices.DeleteFunc(d.ShapelessRecipes, func(r p.ShapelessRecipe) bool {
		furnace = furnace || r.Block == "furnace"
		key := r.RecipeID
		if r.Block == "stonecutter" {
			key = ""
		}
		return known(r.RecipeNetworkID, key, r.Output, 0, r.Input)
	})
	d.SmithingTransformRecipes = slices.DeleteFunc(d.SmithingTransformRecipes, func(r p.SmithingTransformRecipe) bool {
		return known(r.RecipeNetworkID, "", []p.ItemStack{r.Result}, 0, nil)
	})
	d.SmithingTrimRecipes = slices.DeleteFunc(d.SmithingTrimRecipes, func(r p.SmithingTrimRecipe) bool {
		return known(r.RecipeNetworkID, "", nil, 0, nil)
	})
	i.indexRecipes(d)
	data.Data = nil
	i.available = data
	if full && !furnace {
		// 26.20+ requires a shapeless furnace entry even for an empty Java book.
		// Java display IDs start at 1024. This fallback never enters the click lookup.
		id, _ := items.JavaID("minecraft:stone")
		stone, err := i.ctx.Bedrock(items.Stack{ID: id, Count: 1}, 1)
		if err != nil {
			i.err = err
			return nil
		}
		d.ShapelessRecipes = append(d.ShapelessRecipes, p.ShapelessRecipe{
			RecipeID: "isthmus:furnace", RecipeNetworkID: 1023, Block: "furnace",
			Input:  []p.ItemDescriptorCount{{Descriptor: &p.DefaultItemDescriptor{Name: "minecraft:cobblestone"}, Count: 1}},
			Output: []p.ItemStack{stone.Stack},
		})
	}
	var out []packet.Packet
	if full || len(d.ShapedRecipes)+len(d.ShapelessRecipes)+len(d.SmithingTransformRecipes)+len(d.SmithingTrimRecipes) > 0 {
		out = append(out, d)
	}
	if len(remove.Recipes) > 0 {
		out = append(out, remove)
	}
	if len(add.Recipes) > 0 {
		out = append(out, add)
	}
	return out
}

func validRename(s string) bool {
	return len(s) <= 200 && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 50 && strings.IndexFunc(s, func(r rune) bool { return r == '§' || unicode.IsControl(r) }) < 0
}

func (r *inventoryRequest) craft(req p.ItemStackRequest) bool {
	m := r.menu
	kind := m.layout.ContainerType
	c := pendingCraft{times: 1, ttl: 20, request: r.id}
	output, hasOutput := m.layout.Java(items.Slot{Container: p.ContainerCreatedOutput, Index: 50})
	c.output = output
	var id uint32
	var button int32
	auto, fill := false, false
	switch a := req.Actions[0].(type) {
	case *p.CraftRecipeStackRequestAction:
		id = a.RecipeNetworkID
		if id == 0 {
			return false
		}
		c.times = max(1, int32(a.NumberOfCrafts))
	case *p.AutoCraftRecipeStackRequestAction:
		id = a.RecipeNetworkID
		if id == 0 {
			return false
		}
		c.times = max(1, int32(a.NumberOfCrafts))
		auto = true
	case *p.CraftGrindstoneRecipeStackRequestAction:
		if kind != p.ContainerTypeGrindstone {
			return false
		}
	case *p.CraftNonImplementedStackRequestAction:
		if !hasOutput {
			return false
		}
	case *p.CraftLoomRecipeStackRequestAction:
		if kind != p.ContainerTypeLoom {
			return false
		}
		pattern, ok := r.inventory.ctx.BannerPatternID(a.Pattern)
		if !ok {
			return false
		}
		button := slices.Index(r.joined.Registries.Tags["minecraft:banner_pattern"]["minecraft:no_item_required"], pattern)
		if r.slots[2].Count > 0 {
			button = 0
		}
		if button < 0 {
			return false
		}
		r.command = func() error { return r.java.ContainerButton(m.id, int32(button)) }
	case *p.CraftRecipeOptionalStackRequestAction:
		if kind == p.ContainerTypeCartography || kind == p.ContainerTypeAnvil && len(req.FilterStrings) == 0 {
			break
		}
		n := a.FilterStringIndex
		if kind != p.ContainerTypeAnvil || n < 0 || int(n) >= len(req.FilterStrings) {
			return false
		}
		text := req.FilterStrings[n]
		if !validRename(text) {
			return false
		}
		r.command = func() error { return r.java.RenameItem(text) }
	case *p.BeaconPaymentStackRequestAction:
		if kind != p.ContainerTypeBeacon || r.slots[0].Count == 0 {
			return false
		}
		valid := func(id int32) bool {
			switch id {
			case 0, 1, 3, 5, 8, 10, 11:
				return true
			}
			return false
		}
		primary, secondary := a.PrimaryEffect, a.SecondaryEffect
		if primary == 0 || !valid(primary) || !valid(secondary) {
			return false
		}
		r.command = func() error { return r.java.SetBeacon(primary-1, secondary-1) }
	default:
		return false
	}
	if c.times > 64 {
		return false
	}
	if id != 0 {
		switch kind {
		case p.ContainerTypeEnchantment:
			if id < enchantBase || id >= enchantBase+3 || m.data[id-enchantBase] <= 0 {
				return false
			}
			r.command = func() error { return r.java.ContainerButton(m.id, int32(id-enchantBase)) }
		case p.ContainerTypeTrade:
			if id > uint32(len(m.trades)) {
				return false
			}
			trade := m.trades[id-1]
			if trade.Exhausted || trade.Uses >= trade.MaxUses {
				return false
			}
			c.sell = trade.Sell
			r.command = func() error { return r.java.SelectTrade(int32(id - 1)) }
		default:
			if id > previewBase {
				if auto || id != r.gridRecipe(false) {
					return false
				}
				break
			}
			ref, known := r.available.Lookup(id)
			if !known {
				return false
			}
			c.expected = r.products[id].output
			switch ref.Station {
			case "stonecutter":
				if kind != p.ContainerTypeStonecutter || ref.Button < 0 || r.slots[0].ID != ref.StoneInput {
					return false
				}
				button = ref.Button
				r.command = func() error { m.cut = button; return r.java.ContainerButton(m.id, button) }
			case "smithing_table":
				if kind != p.ContainerTypeSmithingTable {
					return false
				}
			case "crafting_table":
				if kind != 255 && kind != p.ContainerTypeWorkbench {
					return false
				}
				fill = auto
			default:
				if !auto || holders[kind] != ref.Station {
					return false
				}
				r.command = func() error { return r.java.PlaceRecipe(m.id, ref.DisplayID, false) }
			}
		}
	}
	c.consumed = make(map[int]int32)
	r.consuming = c.consumed
	for _, action := range req.Actions[1:] {
		var src, dest p.StackRequestSlotInfo
		var count byte
		switch a := action.(type) {
		case *p.DestroyStackRequestAction:
			if kind != p.ContainerTypeBeacon || len(req.Actions) != 2 || a.Count != 1 || r.resolve(a.Source) != 0 {
				return false
			}
			// SetBeacon consumes the payment on Java.
			continue
		case *p.ConsumeStackRequestAction:
			n := r.resolve(a.Source)
			if n < 0 || a.Count == 0 {
				return false
			}
			c.consumed[n] += int32(a.Count)
			if c.consumed[n] > r.slots[n].Count {
				return false
			}
			continue
		case *p.CreateStackRequestAction:
			if a.ResultsSlot > 8 {
				return false
			}
			continue
		case *p.CraftResultsDeprecatedStackRequestAction:
			continue
		case *p.TakeStackRequestAction:
			src, dest, count = a.Source, a.Destination, a.Count
		case *p.PlaceStackRequestAction:
			src, dest, count = a.Source, a.Destination, a.Count
		default:
			return false
		}
		if (src.Container.ContainerID != p.ContainerCreatedOutput && !(kind == p.ContainerTypeCartography && src.Container.ContainerID == p.ContainerCartographyResultPreview)) || src.Slot != 50 || count == 0 {
			return false
		}
		if kind == p.ContainerTypeEnchantment {
			continue
		}
		n := r.resolve(dest)
		if !hasOutput || n < 0 || n == output {
			return false
		}
		c.destinations = append(c.destinations, craftDestination{slot: n, id: m.slots[n].view.StackNetworkID, count: int32(count)})
	}
	if len(c.destinations) == 0 {
		return r.command != nil
	}
	if fill {
		before := slices.Clone(r.slots)
		busy := make(map[int]bool, len(c.destinations)+len(c.consumed))
		for _, d := range c.destinations {
			busy[d.slot] = true
		}
		for n := range c.consumed {
			busy[n] = true
		}
		var ok bool
		if c.use, ok = r.fillGrid(r.products[id], c.times, c.consumed, busy); !ok {
			return false
		}
		c.filled = make(map[int]items.Stack)
		for n, s := range r.slots {
			if !equalStack(before[n], s) {
				c.filled[n] = s
			}
		}
		// Java may still be answering the craft before this one. Its older view of these slots doesn't count.
		for _, d := range c.destinations {
			c.filled[d.slot] = r.slots[d.slot]
		}
		r.wait = &c
		return true
	}
	c.use = perCraft(c.consumed, c.times)
	if m.slots[output].stack.Count == 0 || r.command != nil && !c.matches(m.slots[output]) {
		r.wait = &c
		return true
	}
	// Right before it takes everything, the client selects the first recipe again for the input it is about to empty.
	if kind == p.ContainerTypeStonecutter && m.cut == button {
		r.command = nil
	}
	return r.finishCraft(c)
}

// perCraft says what each craft takes, or nil if the client's numbers don't divide evenly.
func perCraft(consumed map[int]int32, times int32) map[int]int32 {
	use := make(map[int]int32, len(consumed))
	for n, count := range consumed {
		if count%times != 0 {
			return nil
		}
		use[n] = count / times
	}
	return use
}

// gridFilled says whether Java has worked through the clicks that filled the grid.
func (c pendingCraft) gridFilled(m *inventoryMenu) bool {
	for n, s := range c.filled {
		if m.gridSlot(n) && n != c.output && !equalStack(m.slots[n].stack, s) {
			return false
		}
	}
	return true
}

func (c pendingCraft) matches(slot *inventorySlot) bool {
	if c.sell.Count != 0 {
		return equalStack(slot.stack, c.sell)
	}
	return c.expected.NetworkID == 0 || slot.view.Stack.ItemType == c.expected
}

func (r *inventoryRequest) finishCraft(c pendingCraft) bool {
	out := r.slots[c.output]
	if out.Count == 0 || !c.matches(r.menu.slots[c.output]) {
		return false
	}
	for n, s := range c.filled {
		r.slots[n] = s
	}
	r.touched = c.filled
	var total int32
	for _, d := range c.destinations {
		_, touched := c.filled[d.slot]
		if !touched && d.id != r.menu.slots[d.slot].view.StackNetworkID {
			return false
		}
		total += d.count
	}
	if total != out.Count*c.times {
		return false
	}
	r.consumed = c.consumed
	// QUICK_MOVE repeats until Java runs out of ingredients. A pickup takes one result.
	next := 0
	cursor := r.clickPlan.cursor()
	for left := c.times; left > 0; left-- {
		d := &c.destinations[next]
		// Collect results on the cursor and put them down once. Two clicks per result would exceed the limit for a
		// full stack.
		if n := min(d.count/out.Count, left); n > 1 && d.slot != cursor && r.slots[cursor].Count == 0 && n*out.Count <= out.MaxCount() {
			for range n {
				if !r.takeCraft(&c, out) {
					return false
				}
			}
			if !r.place(d.slot, n*out.Count) {
				return false
			}
			d.count -= n * out.Count
			if d.count == 0 {
				next++
			}
			left -= n - 1
			continue
		}
		if d.count >= out.Count {
			ok := false
			if d.slot == cursor {
				ok = r.takeCraft(&c, out)
			} else if r.slots[cursor].Count == 0 {
				ok = r.takeCraft(&c, out) && r.place(d.slot, out.Count)
			} else {
				r.slots[c.output] = out
				ok = r.move(c.output, d.slot, out.Count)
			}
			if !ok {
				return false
			}
			d.count -= out.Count
			if d.count == 0 {
				next++
			}
			continue
		}
		if r.slots[cursor].Count != 0 || !r.takeCraft(&c, out) {
			return false
		}
		for left := out.Count; left > 0; {
			d = &c.destinations[next]
			part := min(left, d.count)
			if d.slot == r.clickPlan.cursor() || !r.place(d.slot, part) {
				return false
			}
			left -= part
			d.count -= part
			if d.count == 0 {
				next++
			}
		}
	}
	return true
}

func (i *inventory) preview(m *inventoryMenu, n int) {
	m.scheduleGrid(n)
	c := m.pending
	if c == nil || m != i.menu || n != c.output || m.slots[n].stack.Count == 0 || !c.matches(m.slots[n]) || !c.gridFilled(m) {
		return
	}
	m.pending = nil
	r := i.plan(c.request)
	reply := p.ItemStackResponse{RequestID: c.request, Status: p.ItemStackResponseStatusError}
	if r.finishCraft(*c) && r.commit(&reply) {
		reply.Status = p.ItemStackResponseStatusOK
	}
	i.send(&packet.ItemStackResponse{Responses: []p.ItemStackResponse{reply}})
	if !m.quiet.IsZero() {
		m.quiet = time.Now().Add(250 * time.Millisecond)
	}
	i.sync()
	i.resume()
}

// resume handles what the client asked for while the last recipe was waiting for Java.
func (i *inventory) resume() {
	batch := i.deferred
	i.deferred = nil
	for n, req := range batch {
		if i.menu.pending != nil || i.refreshing() {
			i.deferred = append(i.deferred, batch[n:]...)
			return
		}
		i.requests([]p.ItemStackRequest{req})
	}
}

func (i *inventory) cancelCraft() {
	if c := i.menu.pending; c != nil {
		i.menu.pending = nil
		i.menu.quiet = time.Time{}
		failed := []p.ItemStackResponse{{RequestID: c.request, Status: p.ItemStackResponseStatusError}}
		for _, req := range i.deferred {
			failed = append(failed, p.ItemStackResponse{RequestID: req.RequestID, Status: p.ItemStackResponseStatusError})
		}
		i.deferred = nil
		i.send(&packet.ItemStackResponse{Responses: failed})
	}
}
