package java

import (
	"bytes"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func TestInventory(t *testing.T) {
	s, _ := testSession()
	check := func(id int32, data packet, want Event) { t.Helper(); expectPacket(t, s, id, data, want) }
	check(61, packet{1, 2, 8, 0, 1, 'X'}, OpenScreen{1, 2, "X"})
	check(43, packet{1, 2, 0, 0, 0, 3}, MountScreen{1, 2, 3})
	check(18, packet{1}, ContainerClose{1})
	stone := items.Stack{ID: 1, Count: 2}
	check(19, packet{1, 2, 1, 2, 1, 0, 0, 0}, ContainerContent{1, 2, []items.Stack{stone}, items.Stack{}})
	check(20, packet{1, 0, 2, 255, 255}, ContainerData{1, 2, -1})
	check(21, packet{1, 2, 0, 3, 2, 1, 0, 0}, ContainerSlot{1, 2, 3, stone})
	check(99, packet{2, 1, 0, 0}, CursorItem{stone})
	check(111, packet{5, 2, 1, 0, 0}, PlayerInventory{5, stone})
	check(108, packet{3}, HeldSlot{3})
	check(60, packet{1}, OpenBook{1})
	check(62, packet{0, 0, 0, 0, 0, 0, 0, 0, 1}, OpenSignEditor{Front: true})
	check(23, packet{1, 'x', 9}, Cooldown{"x", 9})
	offers := append(packet{1, 1, 1, 2, 0, 2, 1, 0, 0, 0, 0}, make(packet, 24)...)
	check(54, append(offers, 1, 2, 1, 0), MerchantOffers{1, []Trade{{Buy: stone, Sell: stone}}, 1, 2, true, false})
	for id, op := range map[int32]RecipeOperation{76: RecipeAdd, 77: RecipeRemove, 137: RecipeProperties} {
		data := packet{0, 0}
		if id == 77 {
			data = packet{0}
		}
		check(id, data, RecipeUpdate{op, data})
	}
	check(78, packet{1, 1, 0, 0, 0, 0, 0, 0}, RecipeSettings{Crafting: BookTab{true, true}})
	check(65, packet{1, 3, 4, 1, 4, 1, 4, 1}, GhostRecipe{1, packet{3, 4, 1, 4, 1, 4, 1}})
}

func TestContainerSends(t *testing.T) {
	c, out := testSession()
	requireOK(t, c.ContainerClick(Click{ContainerID: 1, StateID: 2, Slot: 3, Button: 1, Input: 2, Changed: []SlotChange{{4, items.HashedStack{ID: 1, Count: 3}}}}))
	requireOK(t, c.HeldSlot(5))
	requireOK(t, c.ContainerButton(1, 2))
	requireOK(t, c.ContainerClose(1))
	requireOK(t, c.CreativeSlot(8, items.Stack{ID: 1, Count: 2}))
	requireOK(t, c.SlotState(1, 2, true))
	requireOK(t, c.RenameItem("X"))
	requireOK(t, c.SetBeacon(3, -1))
	requireOK(t, c.SelectTrade(5))
	requireOK(t, c.SelectBundleItem(1, 2))
	requireOK(t, c.SignUpdate(model.BlockPos{}, true, [4]string{"X"}))
	title := "Y"
	requireOK(t, c.EditBook(1, []string{"X"}, &title))
	requireOK(t, c.PlaceRecipe(1, 2, true))
	requireOK(t, c.RecipeSettings(2, true, false))
	requireOK(t, c.SeenRecipe(1))
	checkWrites(t, out, packet{18, 1, 2, 0, 3, 1, 2, 1, 0, 4, 1, 1, 3, 0, 0, 0}, packet{54, 0, 5}, packet{17, 1, 2}, packet{19, 1}, packet{57, 0, 8, 2, 1, 0, 0}, packet{20, 2, 1, 1}, packet{49, 1, 'X'}, packet{53, 1, 3, 0}, packet{52, 5}, packet{3, 1, 2}, packet{62, 0, 0, 0, 0, 0, 0, 0, 0, 1, 'X', 0, 0, 0, 1}, packet{24, 1, 1, 1, 'X', 1, 1, 'Y'}, packet{39, 1, 2, 1}, packet{47, 2, 1, 0}, packet{48, 1})
}

func TestFullBookBox(t *testing.T) {
	box, _ := items.JavaID("minecraft:shulker_box")
	book, _ := items.JavaID("minecraft:written_book")
	// 27 books, each containing 100 plain text pages of 800 bytes.
	component := packet{78, 27}
	page := bytes.Repeat([]byte{'a'}, 800)
	for range 27 {
		component = append(component, 1)
		component.vi(book)
		component = append(component, 1, 1, 0, 58, 1, 't', 0, 1, 'a', 0, 100)
		for range 100 {
			component = append(component, 8, 3, 32)
			component = append(component, page...)
			component = append(component, 0)
		}
		component = append(component, 1)
	}
	check := func(stack items.Stack) {
		t.Helper()
		if stack.ID != box || !stack.PreviewOnly() || len(stack.Added) != 1 || !bytes.Equal(stack.Added[0].Data, component[1:]) {
			t.Fatalf("lost box or components for item %d", stack.ID)
		}
	}
	s, _ := testSession()
	equipment := packet{2, 128, 1}
	equipment.vi(box)
	equipment = append(equipment, 1, 0)
	equipment = append(equipment, component...)
	equipment = append(equipment, 1, 1, 1, 0, 0)
	requireOK(t, s.handle(105, &reader{b: equipment}))
	clear(equipment)
	slots := (<-s.events).(Equipment).Slots
	if len(slots) != 2 || slots[1].Stack.ID != 1 {
		t.Fatal("lost the following equipment slot")
	}
	check(slots[0].Stack)
	cost := packet{1, 1}
	cost.vi(box)
	cost = append(cost, 1, 1)
	cost = append(cost, component...)
	cost = append(cost, 1, 1, 0, 0, 0, 0)
	cost = append(cost, make([]byte, 24)...)
	requireOK(t, s.handle(54, &reader{b: append(cost, 1, 0, 0, 0)}))
	check((<-s.events).(MerchantOffers).Offers[0].Buy)
}
