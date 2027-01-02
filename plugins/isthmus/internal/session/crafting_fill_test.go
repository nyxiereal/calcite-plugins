package session

import (
	"slices"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func ingredient(name string) p.ItemDescriptorCount {
	if name == "" {
		return p.ItemDescriptorCount{Descriptor: &p.InvalidItemDescriptor{}}
	}
	return p.ItemDescriptorCount{Descriptor: &p.DefaultItemDescriptor{Name: "minecraft:" + name, MetadataValue: 32767}, Count: 1}
}

func menuOf(t *testing.T, kind byte) items.Layout {
	for id := range int32(26) {
		if l, ok := items.Menu(id); ok && l.ContainerType == kind {
			return l
		}
	}
	t.Fatal("no menu", kind)
	return items.Layout{}
}

func sum(slots []items.Stack, name string) (n int32) {
	for _, s := range slots {
		if s.Count > 0 && items.JavaName(s.ID) == "minecraft:"+name {
			n += s.Count
		}
	}
	return
}

// The client says which slots a craft takes from, and can mix kinds that Java's recipe book won't.
func TestFillGridTakesNamedItems(t *testing.T) {
	type stock struct {
		name        string
		count, used int32
	}
	ingots := make([]stock, 12)
	for n := range ingots {
		ingots[n] = stock{"iron_ingot", 50, 50}
	}
	ingots[11].used = 26
	for _, tc := range []struct {
		name   string
		recipe craftRecipe
		times  int32
		stocks []stock
	}{
		{"mixed planks", craftRecipe{width: 1, inputs: []p.ItemDescriptorCount{ingredient("birch_planks"), ingredient("oak_planks")}}, 16,
			[]stock{{"oak_planks", 10, 10}, {"birch_planks", 30, 16}, {"oak_planks", 40, 6}}},
		{"one of a stack", craftRecipe{inputs: []p.ItemDescriptorCount{ingredient("oak_log")}}, 16, []stock{{"oak_log", 64, 16}}},
		{"hollow shape", craftRecipe{width: 3, inputs: []p.ItemDescriptorCount{
			ingredient("spruce_planks"), ingredient("spruce_planks"), ingredient("spruce_planks"), ingredient("spruce_planks"), ingredient(""),
			ingredient("spruce_planks"), ingredient("spruce_planks"), ingredient("spruce_planks"), ingredient("spruce_planks")}}, 8, []stock{{"spruce_planks", 64, 64}}},
		{"twelve stacks", craftRecipe{width: 3, inputs: slices.Repeat([]p.ItemDescriptorCount{ingredient("iron_ingot")}, 9)}, 64, ingots},
	} {
		i := testInventory()
		m := i.makeMenu(menuOf(t, p.ContainerTypeWorkbench), 1)
		i.menu = &m
		used := make(map[int]int32)
		for n, s := range tc.stocks {
			i.set(m.slots[10+n], testStack(s.name, s.count), 0)
			used[10+n] = s.used
		}
		// A leftover from the player must not end up in the recipe.
		i.set(m.slots[9], testStack("dirt", 3), 0)
		r := i.plan(-2)
		slots := slices.Clone(r.slots)
		use, ok := r.fillGrid(tc.recipe, tc.times, used, map[int]bool{})
		if !ok {
			t.Fatal(tc.name, "refused")
		}
		for _, k := range r.clicks {
			replay(t, slots, k, map[int32]int32{})
		}
		if !slices.EqualFunc(slots, r.slots, equalStack) {
			t.Fatal(tc.name, "prediction differs from Java")
		}
		for n, s := range tc.stocks {
			if got := slots[10+n].Count; got != s.count-s.used {
				t.Fatalf("%s: slot %d holds %d, want %d", tc.name, n, got, s.count-s.used)
			}
		}
		for n, in := range tc.recipe.inputs {
			cell := tc.recipe.cells(3)[n]
			if got := slots[cell].Count; got != tc.times*in.Count || use[cell] != in.Count {
				t.Fatalf("%s: cell %d holds %d and uses %d", tc.name, cell, got, use[cell])
			}
		}
		if slots[len(slots)-1].Count != 0 || sum(slots, "dirt") != 3 {
			t.Fatal(tc.name, "lost a leftover")
		}
		if len(r.clicks) > maxClicks/2 {
			t.Fatal(tc.name, "needs too many clicks", len(r.clicks))
		}
		wrong := i.plan(-3)
		used[10]--
		if _, ok := wrong.fillGrid(tc.recipe, tc.times, used, map[int]bool{}); ok {
			t.Fatal(tc.name, "accepted too few ingredients")
		}
	}
}

func TestTakeCraftPredictsGrid(t *testing.T) {
	i := testInventory()
	i.set(&i.player[0], testStack("oak_planks", 4), 0)
	i.set(&i.player[1], testStack("oak_log", 2), 0)
	r := i.plan(-2)
	c := pendingCraft{times: 2, use: map[int]int32{1: 1}, destinations: []craftDestination{{slot: 36, count: 8}}}
	if !r.finishCraft(c) || r.slots[36].Count != 8 || r.slots[1].Count != 0 || r.slots[0].Count != 0 {
		t.Fatal("wrong result", r.slots[36], r.slots[1], r.slots[0])
	}
	first, last := r.clicks[0], r.clicks[1]
	if len(first.Changed) != 2 || first.Changed[0].Stack.Count != 4 || first.Changed[1].Stack.Count != 1 {
		t.Fatal("first craft leaves another result and a log", first.Changed)
	}
	if last.Changed[0].Stack.Count != 0 || last.Changed[1].Stack.Count != 0 || last.Carried.Count != 8 {
		t.Fatal("last craft empties the grid", last)
	}
}

// A furnace changes its slots while the client's request is on its way.
func TestFurnaceChangedMeanwhile(t *testing.T) {
	i := testInventory()
	layout := menuOf(t, p.ContainerTypeFurnace)
	m := i.makeMenu(layout, 1)
	i.menu = &m
	n, _ := layout.Java(items.Slot{Container: p.ContainerFurnaceResult, Index: 2})
	in, _ := layout.Java(items.Slot{Container: p.ContainerFurnaceIngredient})
	i.set(m.slots[n], testStack("glass", 20), 0)
	i.set(m.slots[in], testStack("sand", 30), 0)
	output, input := slotRef(p.ContainerFurnaceResult, 2, m.slots[n].view.StackNetworkID), slotRef(p.ContainerFurnaceIngredient, 0, m.slots[in].view.StackNetworkID)
	i.set(m.slots[n], testStack("glass", 21), 0)
	i.set(m.slots[in], testStack("sand", 29), 0)
	empty := slotRef(p.ContainerHotBar, 2, 0)
	r := i.plan(-2)
	if !r.transfer(output, empty, 20, 0) || r.slots[n].Count != 0 || sum(r.slots, "glass") != 21 {
		t.Fatal("refused the output of a working furnace")
	}
	r = i.plan(-4)
	if !r.transfer(input, empty, 30, 0) || r.slots[in].Count != 0 || sum(r.slots, "sand") != 29 {
		t.Fatal("refused the input of a working furnace")
	}
	i.set(m.slots[n], testStack("stone", 1), 0)
	if i.plan(-6).resolve(output) >= 0 {
		t.Fatal("accepted another item")
	}
}

func TestWindowBurstRefreshesOnce(t *testing.T) {
	i, sent := windowTest(t)
	for n := range int32(40) {
		stacks := make([]items.Stack, playerLayout.Len())
		stacks[9] = testStack("stone", n+1)
		i.dispatch(java.ContainerContent{Items: stacks})
	}
	i.refreshAt = i.refreshAt.Add(-refreshQuiet)
	i.refresh()
	i.refresh()
	windows := 0
	for _, pk := range *sent {
		if v, ok := pk.(*packet.InventoryContent); ok && v.WindowID == p.WindowIDInventory {
			windows++
			if v.Content[9].Stack.Count != 40 {
				t.Fatal("stale window", v.Content[9])
			}
		}
	}
	if windows != 1 {
		t.Fatal("sent the window", windows, "times")
	}
}

// A request that arrives while Java is still sending windows waits for the last one.
func TestRequestWaitsForWindow(t *testing.T) {
	i, sent := windowTest(t)
	i.budget = clickBudget
	stacks := make([]items.Stack, playerLayout.Len())
	stacks[36] = testStack("stone", 8)
	i.dispatch(java.ContainerContent{Items: stacks})
	i.requests([]p.ItemStackRequest{{RequestID: -3, Actions: []p.StackRequestAction{&p.DropStackRequestAction{Source: slotRef(p.ContainerHotBar, 0, i.player[36].view.StackNetworkID), Count: 1}}}})
	if answered := len(*sent); len(i.deferred) != 1 || answered != 0 {
		t.Fatal("planned from a window that Java is still changing")
	}
	i.refreshAt = i.refreshAt.Add(-refreshQuiet)
	i.refresh()
	for _, pk := range *sent {
		if v, ok := pk.(*packet.ItemStackResponse); ok && v.Responses[0].RequestID == -3 && len(i.deferred) == 0 {
			return
		}
	}
	t.Fatal("never answered", *sent)
}
