package session

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Java can send the preview a tick after a book placement, trade or button.
type pendingCraft struct {
	output, dest int
	count        int32
	expected     p.ItemType
	sell         items.Stack
	destID       int32
	request      int32
	quick        bool
	ttl          int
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
	i.products = make(map[uint32]p.ItemType)
	// Removing a recipe locks it. The client keeps its definition until a full reload.
	known := func(id uint32, key string, output []p.ItemStack) bool {
		old, ok := i.recipeIDs[id]
		if key != "" && old == "" {
			add.Recipes = append(add.Recipes, key)
		}
		i.recipeIDs[id] = key
		if len(output) > 0 {
			i.products[id] = output[0].ItemType
		}
		return ok
	}
	d.ShapedRecipes = slices.DeleteFunc(d.ShapedRecipes, func(r p.ShapedRecipe) bool {
		return known(r.RecipeNetworkID, r.RecipeID, r.Output)
	})
	furnace := false
	d.ShapelessRecipes = slices.DeleteFunc(d.ShapelessRecipes, func(r p.ShapelessRecipe) bool {
		furnace = furnace || r.Block == "furnace"
		key := r.RecipeID
		if r.Block == "stonecutter" {
			key = ""
		}
		return known(r.RecipeNetworkID, key, r.Output)
	})
	d.SmithingTransformRecipes = slices.DeleteFunc(d.SmithingTransformRecipes, func(r p.SmithingTransformRecipe) bool {
		return known(r.RecipeNetworkID, "", []p.ItemStack{r.Result})
	})
	d.SmithingTrimRecipes = slices.DeleteFunc(d.SmithingTrimRecipes, func(r p.SmithingTrimRecipe) bool {
		return known(r.RecipeNetworkID, "", nil)
	})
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
	c := pendingCraft{dest: -1, ttl: 20, request: r.id}
	output, hasOutput := m.layout.Java(items.Slot{Container: p.ContainerCreatedOutput, Index: 50})
	c.output = output
	var id uint32
	auto := false
	switch a := req.Actions[0].(type) {
	case *p.CraftRecipeStackRequestAction:
		id = a.RecipeNetworkID
		if id == 0 {
			return false
		}
		c.quick = a.NumberOfCrafts > 1
	case *p.AutoCraftRecipeStackRequestAction:
		id = a.RecipeNetworkID
		if id == 0 {
			return false
		}
		c.quick = a.NumberOfCrafts > 1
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
			ref, known := r.available.Lookup(id)
			if !known {
				return false
			}
			c.expected = r.products[id]
			switch ref.Station {
			case "stonecutter":
				if kind != p.ContainerTypeStonecutter || ref.Button < 0 || r.slots[0].ID != ref.StoneInput {
					return false
				}
				r.command = func() error { return r.java.ContainerButton(m.id, ref.Button) }
			case "smithing_table":
				if kind != p.ContainerTypeSmithingTable {
					return false
				}
			case "crafting_table":
				if kind != 255 && kind != p.ContainerTypeWorkbench {
					return false
				}
				if auto {
					r.command = func() error { return r.java.PlaceRecipe(m.id, ref.DisplayID, c.quick) }
				}
			default:
				if !auto || holders[kind] != ref.Station {
					return false
				}
				r.command = func() error { return r.java.PlaceRecipe(m.id, ref.DisplayID, c.quick) }
			}
		}
	}
	used := map[int]int32{}
	for _, action := range req.Actions[1:] {
		var src, dest p.StackRequestSlotInfo
		var count byte
		switch a := action.(type) {
		case *p.ConsumeStackRequestAction:
			n := r.resolve(a.Source)
			if n < 0 || a.Count == 0 {
				return false
			}
			used[n] += int32(a.Count)
			if used[n] > r.slots[n].Count {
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
		if src.Container.ContainerID != p.ContainerCreatedOutput || src.Slot != 50 || count == 0 || c.dest >= 0 {
			return false
		}
		if kind == p.ContainerTypeEnchantment {
			continue
		}
		c.dest = r.resolve(dest)
		if !hasOutput || c.dest < 0 || c.dest == output {
			return false
		}
		c.destID = m.slots[c.dest].view.StackNetworkID
		c.count = int32(count)
	}
	if c.dest < 0 {
		return r.command != nil
	}
	if m.slots[output].stack.Count == 0 || r.command != nil && !c.matches(m.slots[output]) {
		r.wait = &c
		return true
	}
	if kind == p.ContainerTypeStonecutter {
		r.command = nil
	}
	return r.finishCraft(c)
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
	if c.quick {
		if c.dest == r.clickPlan.cursor() || r.slots[r.clickPlan.cursor()].Count != 0 {
			return false
		}
		return r.click(c.output, 0, quickMove)
	}
	return c.count == out.Count && r.move(c.output, c.dest, out.Count)
}

func (i *inventory) preview(m *inventoryMenu, n int) {
	c := m.pending
	if c == nil || m != i.menu || n != c.output || m.slots[n].stack.Count == 0 || !c.matches(m.slots[n]) {
		return
	}
	m.pending = nil
	r := i.plan(c.request)
	reply := p.ItemStackResponse{RequestID: c.request, Status: p.ItemStackResponseStatusError}
	if m.slots[c.dest].view.StackNetworkID == c.destID && r.finishCraft(*c) && r.commit(&reply) {
		reply.Status = p.ItemStackResponseStatusOK
	}
	i.send(&packet.ItemStackResponse{Responses: []p.ItemStackResponse{reply}})
	i.sync()
}

func (i *inventory) cancelCraft() {
	if c := i.menu.pending; c != nil {
		i.menu.pending = nil
		i.send(&packet.ItemStackResponse{Responses: []p.ItemStackResponse{{RequestID: c.request, Status: p.ItemStackResponseStatusError}}})
	}
}
