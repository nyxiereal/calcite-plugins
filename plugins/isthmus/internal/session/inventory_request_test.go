package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func testInventory() *inventory {
	s := &session{}
	i := &inventory{session: s}
	s.inventory = i
	i.own = i.makeMenu(items.Player(), 0)
	i.menu = &i.own
	return i
}
func slotRef(c, n byte, id int32) p.StackRequestSlotInfo {
	return p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: c}, Slot: n, StackNetworkID: id}
}
func TestInventoryReference(t *testing.T) {
	i := testInventory()
	i.set(&i.player[36], testStack("stone", 12), -12)
	good := slotRef(p.ContainerHotBar, 0, i.player[36].view.StackNetworkID)
	req := i.plan(-14)
	for _, ref := range []p.StackRequestSlotInfo{good, slotRef(p.ContainerCombinedHotBarAndInventory, 0, -12)} {
		if req.resolve(ref) != 36 {
			t.Fatal(ref)
		}
	}
	for _, ref := range []p.StackRequestSlotInfo{slotRef(p.ContainerHotBar, 0, -15), slotRef(p.ContainerHotBar, 0, 0), slotRef(p.ContainerHotBar, 255, 0), slotRef(p.ContainerCursor, 1, 0)} {
		if req.resolve(ref) >= 0 {
			t.Fatal(ref)
		}
	}
	if !req.transfer(good, slotRef(p.ContainerCursor, 0, 0), 6, 0) || req.resolve(slotRef(p.ContainerCursor, 0, -14)) != 46 {
		t.Fatal("request did not see its preceding transfer")
	}
	if req.transfer(good, slotRef(p.ContainerHotBar, 1, 0), 7, 0) || i.player[36].stack.Count != 12 || i.cursor.stack.Count != 0 {
		t.Fatal("rejected plan changed inventory")
	}
	i.set(&i.player[36], testStack("stone", 9), 0)
	if i.plan(-16).resolve(good) >= 0 {
		t.Fatal("stale reference after correction")
	}
}

func TestInventoryCreative(t *testing.T) {
	i := testInventory()
	i.creative = map[uint32]bool{}
	for _, entry := range i.ctx.CreativeContent().Items {
		id := entry.CreativeItemNetworkID
		i.creative[id] = true
		create := &p.CraftCreativeStackRequestAction{CreativeItemNetworkID: id}
		take := &p.TakeStackRequestAction{}
		take.Source = slotRef(p.ContainerCreatedOutput, 50, 0)
		take.Destination = slotRef(p.ContainerHotBar, 2, 0)
		take.Count = 255
		req := p.ItemStackRequest{RequestID: -2, Actions: []p.StackRequestAction{create, take}}
		i.joined.GameMode = 0
		if i.plan(-2).apply(req) {
			t.Fatal("survival accepted creative", id)
		}
		i.joined.GameMode = 1
		plan := i.plan(-2)
		if !plan.apply(req) {
			t.Fatal(id)
		}
		s := plan.creativeStack
		view, err := i.ctx.Bedrock(s, 1)
		if err != nil || s.Count != s.MaxCount() || view.Stack.ItemType != entry.Item.ItemType || view.Stack.BlockRuntimeID != entry.Item.BlockRuntimeID || plan.creativeSlot != 38 {
			t.Errorf("diff id %d %s %v %v %v", id, items.JavaName(s.ID), entry.Item.ItemType, view.Stack.ItemType, err)
		}
	}
	if len(i.creative) < 1500 {
		t.Fatal(len(i.creative))
	}
	t.Log("verified available presets", len(i.creative))
}

func TestInventoryLayouts(t *testing.T) {
	i := testInventory()
	for id := int32(0); id <= 25; id++ {
		l, ok := items.Menu(id)
		if !ok {
			t.Fatal(id)
		}
		m := i.makeMenu(l, 1)
		m.window = 2
		if l.ContainerType != p.ContainerTypeTrade && holders[l.ContainerType] == "" {
			t.Fatal(id)
		}
		for n, slot := range m.slots {
			win, index, ok := m.address(n)
			if !ok {
				t.Fatal(id, n)
			}
			if win == p.WindowIDInventory && slot != &i.player[playerIndex(int32(index))] {
				t.Fatal(id, n)
			}
			if win == p.WindowIDUI && index == 0 && slot != &i.cursor {
				t.Fatal(id, n)
			}
		}
	}
}

func TestInventoryRejectPartialOutput(t *testing.T) {
	i := testInventory()
	i.set(&i.player[0], testStack("oak_planks", 4), 0)
	for n := int32(1); n <= 4; n++ {
		if i.plan(-2).move(0, 36, n) != (n == 4) || i.plan(-2).drop(0, n) {
			t.Fatal(n)
		}
	}
	i.set(&i.player[36], testStack("diamond", 2), 0)
	src := slotRef(p.ContainerHotBar, 0, i.player[36].view.StackNetworkID)
	consume := &p.ConsumeStackRequestAction{}
	consume.Count, consume.Source = 1, src
	for _, a := range []p.StackRequestAction{consume, &p.CreateStackRequestAction{}, &p.DestroyStackRequestAction{Source: src, Count: 1}} {
		if i.plan(-2).apply(p.ItemStackRequest{RequestID: -2, Actions: []p.StackRequestAction{a}}) {
			t.Fatalf("accepted %T in survival", a)
		}
	}
}

func TestInventoryOversize(t *testing.T) {
	i := testInventory()
	box := testStack("shulker_box", 1)
	box.Added = []items.Component{{Type: 1, Data: make([]byte, 2<<20)}}
	if !box.PreviewOnly() || !i.set(&i.player[36], box, 0) || i.err != nil || i.player[36].view.Stack.Count != 1 || !equalStack(i.player[36].stack, box) {
		t.Fatal("oversized stack did not retain its Java data")
	}
	r := i.plan(-1)
	if !r.move(36, 37, 1) || len(r.clicks[1].Changed) != 0 {
		t.Fatal("predicted oversized stack")
	}
	r.creativeStack = box
	i.budget = 64
	if r.commit(&p.ItemStackResponse{}) {
		t.Fatal("copied oversized stack")
	}
}

func TestDamageResponse(t *testing.T) {
	var reply p.ItemStackResponse
	appendResponse(&reply, items.Slot{Container: p.ContainerHotBar, Index: 3}, p.ItemInstance{Stack: p.ItemStack{NBTData: map[string]any{"Damage": int32(900)}}})
	if reply.ContainerInfo[0].SlotInfo[0].DurabilityCorrection != 900 {
		t.Fatal(reply)
	}
}

func TestTradePreviewComponents(t *testing.T) {
	a := testStack("enchanted_book", 1)
	a.Added = []items.Component{{Type: 1, Data: []byte{1}}}
	b := a
	b.Added = []items.Component{{Type: 1, Data: []byte{2}}}
	c := pendingCraft{sell: b}
	if c.matches(&inventorySlot{stack: a}) || !c.matches(&inventorySlot{stack: b}) {
		t.Fatal("trade result ignored components")
	}
}

func TestCraftDestinations(t *testing.T) {
	i := testInventory()
	planks := testStack("oak_planks", 4)
	i.set(&i.player[0], planks, 0)
	i.set(&i.player[36], testStack("oak_planks", 62), 0)
	r := i.plan(-2)
	c := pendingCraft{times: 2, destinations: []craftDestination{{slot: 36, id: i.player[36].view.StackNetworkID, count: 2}, {slot: 37, count: 6}}}
	if !r.finishCraft(c) || r.slots[36].Count != 64 || r.slots[37].Count != 6 || r.slots[46].Count != 0 {
		t.Fatal("split result")
	}
	clicks := 0
	for _, click := range r.clicks {
		if click.Slot == 0 {
			clicks++
		}
		if click.Input != pickup {
			t.Fatal("unbounded crafting click")
		}
	}
	if clicks != 2 {
		t.Fatal(clicks)
	}
}

func TestCartographyInputs(t *testing.T) {
	i := testInventory()
	data := i.recipePackets()[0].(*packet.CraftingData)
	if len(data.MultiRecipes) != 4 {
		t.Fatal(data.MultiRecipes)
	}
	for id := int32(0); id < 26; id++ {
		l, ok := items.Menu(id)
		if !ok || l.ContainerType != p.ContainerTypeCartography {
			continue
		}
		c := clickPlan{layout: l, slots: make([]items.Stack, l.Len()+1)}
		for _, name := range []string{"map", "paper", "compass", "glass_pane", "filled_map"} {
			s := testStack(name, 1)
			if c.accepts(0, s) != (name == "filled_map") || c.accepts(1, s) != (name == "map" || name == "paper" || name == "glass_pane") {
				t.Fatal(name)
			}
		}
		return
	}
	t.Fatal("missing cartography layout")
}
