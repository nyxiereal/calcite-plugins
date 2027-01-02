//go:build linux

package inventory

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (b *bot) apply(pk packet.Packet) {
	switch v := pk.(type) {
	case *packet.ContainerClose:
		b.cursor = p.ItemInstance{}
	case *packet.InventoryContent:
		if v.WindowID == 0 {
			copy(b.slots[:], v.Content)
		}
	case *packet.InventorySlot:
		if v.WindowID == 0 && v.Slot < 36 {
			b.slots[v.Slot] = v.NewItem
		}
		if v.WindowID == p.WindowIDUI && v.Slot == 0 {
			b.cursor = v.NewItem
		}
	case *packet.ItemStackResponse:
		for _, response := range v.Responses {
			for _, container := range response.ContainerInfo {
				for _, s := range container.SlotInfo {
					var dst *p.ItemInstance
					switch container.Container.ContainerID {
					case p.ContainerCursor:
						dst = &b.cursor
					case p.ContainerInventory, p.ContainerCombinedHotBarAndInventory, p.ContainerHotBar:
						dst = &b.slots[s.Slot]
					default:
						continue
					}
					dst.StackNetworkID = s.StackNetworkID
					dst.Stack.Count = uint16(s.Count)
				}
			}
		}
	case *packet.CraftingData:
		for _, r := range v.ShapedRecipes {
			if r.Width == 1 && len(r.Input) == 2 && r.Output[0].NetworkID == itemID("stick") && ingredientName(r.Input[0]) == "minecraft:birch_planks" && ingredientName(r.Input[1]) == "minecraft:oak_planks" {
				b.sticks = r.RecipeNetworkID
			}
		}
		for _, r := range v.ShapelessRecipes {
			if b.book != nil && r.Block == "crafting_table" && len(r.Input) == 2 && len(r.Output) == 1 {
				b.book[r.Output[0].NetworkID] = r.RecipeNetworkID
			}
			if len(r.Output) == 1 && r.Output[0].NetworkID == itemID("oak_planks") && ingredientName(r.Input[0]) == "minecraft:oak_log" {
				b.recipe = r.RecipeNetworkID
			}
		}
	}
}

func ingredientName(in p.ItemDescriptorCount) string {
	d, _ := in.Descriptor.(*p.DefaultItemDescriptor)
	if d == nil {
		return ""
	}
	return d.Name
}

func itemID(name string) int32 {
	id, _ := items.JavaID("minecraft:" + name)
	item, _ := (items.Context{}).Bedrock(items.Stack{ID: id, Count: 1}, 1)
	return item.Stack.NetworkID
}
func (b *bot) waitSlot(n byte, name string, count uint16) {
	b.Helper()
	b.until(fmt.Sprintf("slot %d: %s x%d", n, name, count), func(pk packet.Packet) bool {
		b.apply(pk)
		s := b.slots[n].Stack
		return s.NetworkID == itemID(name) && s.Count == count
	})
}
func (b *bot) ref(slot int) p.StackRequestSlotInfo {
	if slot < 0 {
		return p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerCursor}, StackNetworkID: b.cursor.StackNetworkID}
	}
	return p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerCombinedHotBarAndInventory}, Slot: byte(slot), StackNetworkID: b.slots[slot].StackNetworkID}
}

func (b *bot) act(success bool, actions ...p.StackRequestAction) {
	b.Helper()
	b.request -= 2
	b.send(&packet.ItemStackRequest{Requests: []p.ItemStackRequest{{RequestID: b.request, Actions: actions}}})
	b.response(success)
}
func (b *bot) response(success bool) {
	b.Helper()
	b.until("stack response", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.ItemStackResponse)
		if !ok {
			return false
		}
		for _, r := range v.Responses {
			if r.RequestID == b.request {
				if (r.Status == p.ItemStackResponseStatusOK) != success {
					b.Fatalf("request %d returned %d", b.request, r.Status)
				}
				return true
			}
		}
		return false
	})
}

func (b *bot) move(from, to int, n byte) {
	b.Helper()
	a := &p.TakeStackRequestAction{}
	a.Source, a.Destination, a.Count = b.ref(from), b.ref(to), n

	b.act(true, a)
}
func (b *bot) verify(cond string) {
	b.Helper()
	b.send(&packet.Text{TextType: packet.TextTypeChat, Message: "barrier"})
	b.wait("barrier")
	b.command("execute if " + cond + " run say inventory-confirmed")
	b.wait("inventory-confirmed")
}
func TestInventory(t *testing.T) {
	b := start(t)
	b.command("item replace entity @a hotbar.0 with stone 16")
	b.waitSlot(0, "stone", 16)
	b.command("item replace entity @a hotbar.1 with dirt 3")
	b.waitSlot(1, "dirt", 3)
	old := b.ref(0)
	b.move(0, -1, 8)
	b.move(-1, 2, 5)
	b.move(-1, 0, 3)
	b.act(true, &p.SwapStackRequestAction{Source: b.ref(1), Destination: b.ref(2)})
	b.act(true, &p.DropStackRequestAction{Source: b.ref(1), Count: 2})
	b.act(false, &p.DropStackRequestAction{Source: old, Count: 1})
	b.verify("items entity @p hotbar.0 stone[count=11] if items entity @p hotbar.1 stone[count=3] if items entity @p hotbar.2 dirt[count=3]")
}

func (b *bot) takeOutput(to int, count byte) *p.TakeStackRequestAction {
	a := &p.TakeStackRequestAction{}
	a.Source = p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerCreatedOutput}, Slot: 50}
	a.Destination, a.Count = b.ref(to), count
	return a
}

// consume names the ingredients of a craft, as the client always does.
func (b *bot) consume(slot int, count byte) *p.ConsumeStackRequestAction {
	a := &p.ConsumeStackRequestAction{}
	a.Source, a.Count = b.ref(slot), count
	return a
}

func TestCraft(t *testing.T) {
	b := start(t)
	b.command("recipe give @a minecraft:oak_planks")
	b.command("item replace entity @a hotbar.0 with oak_log 1")
	b.waitSlot(0, "oak_log", 1)
	if b.recipe == 0 {
		b.until("oak planks recipe", func(pk packet.Packet) bool { b.apply(pk); return b.recipe != 0 })
	}
	b.send(&packet.Interact{ActionType: packet.InteractActionOpenInventory, TargetEntityRuntimeID: 1})
	b.until("open inventory", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.ContainerOpen)
		return ok && v.ContainerType == 255
	})
	b.act(true, &p.AutoCraftRecipeStackRequestAction{RecipeNetworkID: b.recipe, NumberOfCrafts: 1}, b.consume(0, 1), b.takeOutput(1, 4))
	b.waitSlot(1, "oak_planks", 4)
	b.verify("items entity @p hotbar.1 oak_planks[count=4] unless items entity @p hotbar.* oak_log")
	b.command("recipe give @a minecraft:diamond_pickaxe")
	b.until("new pickaxe recipe", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.CraftingData)
		if !ok {
			return false
		}
		for _, r := range v.ShapelessRecipes {
			if r.RecipeNetworkID == b.recipe {
				b.Fatal("resent planks recipe")
			}
		}
		for _, r := range v.ShapedRecipes {
			if len(r.Output) > 0 && r.Output[0].NetworkID == itemID("diamond_pickaxe") {
				return true
			}
		}
		return false
	})
	b.until("incremental recipe unlock", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.UnlockedRecipes)
		return ok && v.UnlockType == packet.UnlockedRecipesTypeNewlyUnlocked
	})
	b.command("recipe take @a minecraft:diamond_pickaxe")
	b.until("recipe removal", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.UnlockedRecipes)
		return ok && v.UnlockType == packet.UnlockedRecipesTypeRemoveUnlocked
	})
	b.closeInventory()
}

func TestTrade(t *testing.T) {
	b := start(t)
	b.command("item replace entity @a hotbar.1 with emerald 1")
	b.waitSlot(1, "emerald", 1)
	b.command(`execute at @p run summon minecraft:villager ~ ~ ~2 {NoAI:1b,CustomName:"Trader",PersistenceRequired:1b,VillagerData:{profession:"minecraft:farmer",type:"minecraft:plains",level:1},Offers:{Recipes:[{buy:{id:"minecraft:emerald",count:1},sell:{id:"minecraft:bread",count:6},maxUses:12,xp:1}]}}`)
	var id uint64
	b.until("villager", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.AddActor)
		if ok && v.EntityMetadata[p.EntityDataKeyName] == "Trader" { // a village may have its own
			id = v.EntityRuntimeID
			return true
		}
		return false
	})
	b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemOnEntityTransactionData{ActionType: p.UseItemOnEntityActionInteract, TargetEntityRuntimeID: id}})
	var win byte
	b.until("offers", func(pk packet.Packet) bool {
		b.apply(pk)
		if v, ok := pk.(*packet.UpdateTrade); ok && v.VillagerUniqueID == int64(id) && len(v.SerialisedOffers) > 0 {
			win = v.WindowID
			return true
		}
		return false
	})
	b.act(true, &p.CraftRecipeStackRequestAction{RecipeNetworkID: 1, NumberOfCrafts: 1}, b.takeOutput(2, 6))
	b.waitSlot(2, "bread", 6)
	b.send(&packet.ContainerClose{WindowID: win, ContainerType: p.ContainerTypeTrade})
	b.verify("items entity @p hotbar.2 bread[count=6] unless items entity @p hotbar.* emerald")
}

func TestBundle(t *testing.T) {
	b := start(t)
	b.command("item replace entity @a hotbar.0 with bundle 1")
	b.waitSlot(0, "bundle", 1)
	b.command("item replace entity @a hotbar.1 with stone 6")
	b.waitSlot(1, "stone", 6)
	ref := p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerDynamic, DynamicContainerID: p.Option(uint32(b.slots[0].StackNetworkID))}}
	put := &p.PlaceStackRequestAction{}
	put.Count, put.Source, put.Destination = 6, b.ref(1), ref
	b.act(true, put)
	var contents *packet.InventoryContent
	b.until("filled bundle", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.InventoryContent)
		if ok && v.Container.ContainerID == p.ContainerDynamic && len(v.Content) == 64 && v.Content[0].Stack.Count == 6 {
			contents = v
			return true
		}
		return false
	})
	get := &p.TakeStackRequestAction{}
	get.Count, get.Source, get.Destination = 6, p.StackRequestSlotInfo{Container: contents.Container, StackNetworkID: contents.Content[0].StackNetworkID}, b.ref(2)
	b.act(true, get)
	b.verify("items entity @p hotbar.0 bundle if items entity @p hotbar.2 stone[count=6] unless items entity @p hotbar.1 stone")
	b.command("item replace entity @a hotbar.1 with blue_bundle 1")
	b.waitSlot(1, "blue_bundle", 1)
	b.move(0, -1, 1)
	ref.Container.DynamicContainerID = p.Option(uint32(b.cursor.StackNetworkID))
	put.Count, put.Source, put.Destination = 1, b.ref(1), ref
	b.act(true, put)
	b.until("nested bundle", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.InventoryContent)
		return ok && v.Container.ContainerID == p.ContainerDynamic && len(v.Content) == 64 && v.Content[0].Stack.NetworkID == itemID("blue_bundle")
	})
	b.move(-1, 0, 1)
	b.verify("items entity @p hotbar.0 bundle[bundle_contents] unless items entity @p hotbar.1 blue_bundle")
}

func TestLegacy(t *testing.T) {
	b := start(t)
	b.command("item replace entity @a hotbar.0 with stone 5")
	b.waitSlot(0, "stone", 5)
	left, right := b.slots[0], b.slots[0]
	left.Stack.Count = 3
	right.Stack.Count = 2
	b.send(&packet.InventoryTransaction{TransactionData: &p.NormalTransactionData{}, Actions: []p.InventoryAction{
		{WindowID: p.Option(int8(0)), InventorySlot: 0, OldItem: b.slots[0], NewItem: left},
		{WindowID: p.Option(int8(0)), InventorySlot: 1, NewItem: right},
	}})
	b.waitSlot(1, "stone", 2)
	b.verify("items entity @p hotbar.0 stone[count=3] if items entity @p hotbar.1 stone[count=2]")
	b.command("item replace entity @a hotbar.3 with stone 16")
	b.waitSlot(3, "stone", 16)
	stack := b.slots[3]
	drop := stack
	drop.Stack.Count, drop.StackNetworkID = 1, 0
	for range 4 {
		old := stack
		stack.Stack.Count--
		b.check(b.WritePacket(&packet.InventoryTransaction{TransactionData: &p.NormalTransactionData{}, Actions: []p.InventoryAction{
			{SourceType: p.InventoryActionSourceWorld, SourceFlags: p.Option(uint32(0)), NewItem: drop},
			{WindowID: p.Option(int8(0)), InventorySlot: 3, OldItem: old, NewItem: stack},
		}}))
	}
	b.check(b.Flush())
	b.waitSlot(3, "stone", 12)
	b.verify("items entity @p hotbar.3 stone[count=12]")
}

func TestChestCursor(t *testing.T) {
	b := start(t)
	b.command("tp @a 12.5 -60 0.5 0 0")
	b.until("teleport", func(pk packet.Packet) bool { v, ok := pk.(*packet.MovePlayer); return ok && v.Position[0] == 12.5 })
	b.command("setblock 12 -60 2 chest")
	b.until("chest", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.UpdateBlock)
		return ok && v.Position == (p.BlockPos{12, -60, 2})
	})
	b.command("item replace block 12 -60 2 container.0 with gold_ingot 12")
	b.command("say placed")
	b.wait("placed")
	b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickBlock, BlockPosition: p.BlockPos{12, -60, 2}, BlockFace: 2, ClickedPosition: [3]float32{.5, .5, 0}}})
	var window byte
	var ref p.StackRequestSlotInfo
	b.until("chest items", func(pk packet.Packet) bool {
		b.apply(pk)
		switch v := pk.(type) {
		case *packet.ContainerOpen:
			window = v.WindowID
		case *packet.InventoryContent:
			if window > 0 && v.WindowID == uint32(window) && len(v.Content) == 27 && v.Content[0].Stack.Count == 12 {
				ref = p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerLevelEntity}, StackNetworkID: v.Content[0].StackNetworkID}
				return true
			}
		}
		return false
	})
	take := &p.TakeStackRequestAction{}
	take.Source, take.Destination, take.Count = ref, b.ref(-1), 6
	b.act(true, take)
	b.send(&packet.ContainerClose{WindowID: window, ContainerType: p.ContainerTypeContainer})
	b.waitSlot(0, "gold_ingot", 6)
	b.verify("items block 12 -60 2 container.0 gold_ingot[count=6] if items entity @p hotbar.0 gold_ingot[count=6]")
}

func TestCreativeAndEquipment(t *testing.T) {
	b := start(t)
	var helmet, shield uint32
	b.until("creative presets", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.CreativeContent)
		if !ok {
			return false
		}
		for _, entry := range v.Items {
			switch entry.Item.NetworkID {
			case itemID("diamond_helmet"):
				helmet = entry.CreativeItemNetworkID
			case itemID("shield"):
				shield = entry.CreativeItemNetworkID
			}
		}
		if helmet == 0 || shield == 0 {
			t.Fatal("missing trusted presets")
		}
		t.Log("advertised presets", len(v.Items))
		return true
	})
	create := func(success bool, id uint32, n int) {
		b.act(success, &p.CraftCreativeStackRequestAction{CreativeItemNetworkID: id, NumberOfCrafts: 1}, b.takeOutput(n, 64))
	}
	create(false, helmet, 0)
	b.verify("entity @a unless items entity @p hotbar.* diamond_helmet")
	b.command("gamemode creative @a")
	b.until("creative mode", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.SetPlayerGameType)
		return ok && v.GameType == packet.GameTypeCreative
	})
	create(true, helmet, 0)
	create(true, shield, 1)
	b.verify("items entity @p hotbar.0 diamond_helmet[count=1] if items entity @p hotbar.1 shield[count=1]")
	b.command("gamemode survival @a")
	b.until("survival mode", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.SetPlayerGameType)
		return ok && v.GameType == packet.GameTypeSurvival
	})
	equip := func(n int, container, index byte) {
		a := &p.PlaceStackRequestAction{}
		a.Source, a.Destination, a.Count = b.ref(n), p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: container}, Slot: index}, 1
		b.act(true, a)
	}
	equip(0, p.ContainerArmor, 0)
	equip(1, p.ContainerOffhand, 1)
	b.verify("items entity @p armor.head diamond_helmet if items entity @p weapon.offhand shield")
}

func TestQuickCraft(t *testing.T) {
	b := start(t)
	b.command("recipe give @a minecraft:oak_planks")
	b.command("item replace entity @a hotbar.0 with oak_log 8")
	b.waitSlot(0, "oak_log", 8)
	if b.recipe == 0 {
		b.until("oak planks recipe", func(pk packet.Packet) bool { b.apply(pk); return b.recipe != 0 })
	}
	b.act(true, &p.AutoCraftRecipeStackRequestAction{RecipeNetworkID: b.recipe, NumberOfCrafts: 3}, b.consume(0, 3), b.takeOutput(8, 12))
	b.until("shift-click result", func(pk packet.Packet) bool {
		b.apply(pk)
		for _, s := range b.slots {
			if s.Stack.NetworkID == itemID("oak_planks") && s.Stack.Count == 12 {
				return true
			}
		}
		return false
	})
	b.verify("items entity @p hotbar.* oak_planks[count=12] if items entity @p hotbar.0 oak_log[count=5]")
}

// Bedrock can make one craft from two kinds of planks, and puts the result where an ingredient was.
func TestCraftStackFromMixedPlanks(t *testing.T) {
	b := start(t)
	b.command("recipe give @a minecraft:stick")
	b.command("item replace entity @a hotbar.0 with oak_planks 10")
	b.waitSlot(0, "oak_planks", 10)
	b.command("item replace entity @a hotbar.1 with birch_planks 30")
	b.waitSlot(1, "birch_planks", 30)
	b.command("item replace entity @a hotbar.2 with oak_planks 40")
	b.waitSlot(2, "oak_planks", 40)
	if b.sticks == 0 {
		b.until("mixed stick recipe", func(pk packet.Packet) bool { b.apply(pk); return b.sticks != 0 })
	}
	take := b.takeOutput(0, 64)
	take.Destination.StackNetworkID = b.request - 2
	b.act(true, &p.AutoCraftRecipeStackRequestAction{RecipeNetworkID: b.sticks, NumberOfCrafts: 16}, b.consume(1, 16), b.consume(0, 10), b.consume(2, 6), take)
	b.verify("items entity @p hotbar.0 stick[count=64] if items entity @p hotbar.1 birch_planks[count=14] if items entity @p hotbar.2 oak_planks[count=34]")
}

// The client selects the first recipe again right before it takes a whole stack of another one.
func TestCutWholeStack(t *testing.T) {
	b := start(t)
	b.command("tp @a 12.5 -60 0.5 0 0")
	b.until("teleport", func(pk packet.Packet) bool { v, ok := pk.(*packet.MovePlayer); return ok && v.Position[0] == 12.5 })
	pos := p.BlockPos{12, -60, 2}
	b.command("setblock 12 -60 2 stonecutter")
	b.until("stonecutter", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.UpdateBlock)
		return ok && v.Layer == 0 && v.Position == pos
	})
	b.command("item replace entity @a hotbar.1 with polished_deepslate 64")
	b.waitSlot(1, "polished_deepslate", 64)
	b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickBlock, BlockPosition: pos, BlockFace: 2, ClickedPosition: [3]float32{.5, .5, 0}}})
	var window byte
	b.until("stonecutter screen", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.ContainerOpen)
		if ok {
			window = v.WindowID
		}
		return ok
	})
	a := &p.PlaceStackRequestAction{}
	a.Source, a.Destination, a.Count = b.ref(1), p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerStonecutterInput}, Slot: 3}, 64
	b.act(true, a)
	for index, recipe := range b.cutting {
		if int32(recipe.Output[0].NetworkID) != itemID("deepslate_bricks") {
			continue
		}
		b.send(&packet.ServerboundStonecutterSetRecipe{ContainerID: window, RecipeIndex: int32(index)})
		b.until("bricks", func(pk packet.Packet) bool {
			b.apply(pk)
			v, ok := pk.(*packet.InventorySlot)
			return ok && v.Slot == 50 && v.NewItem.Stack.NetworkID == itemID("deepslate_bricks")
		})
		b.send(&packet.ServerboundStonecutterSetRecipe{ContainerID: window})
		b.act(true, &p.CraftRecipeStackRequestAction{RecipeNetworkID: recipe.RecipeNetworkID, NumberOfCrafts: 64}, b.takeOutput(8, 64))
		b.verify("items entity @p hotbar.8 deepslate_bricks[count=64]")
		return
	}
	t.Fatal("no recipe for bricks")
}

// A client on a slow link asks for the next craft before it hears about the last one, and names its items by request.
func TestCraftAhead(t *testing.T) {
	b := start(t)
	b.command("recipe give @a minecraft:oak_planks")
	b.command("item replace entity @a hotbar.0 with oak_log 8")
	b.waitSlot(0, "oak_log", 8)
	if b.recipe == 0 {
		b.until("oak planks recipe", func(pk packet.Packet) bool { b.apply(pk); return b.recipe != 0 })
	}
	slot := func(n byte, id int32) p.StackRequestSlotInfo {
		return p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerCombinedHotBarAndInventory}, Slot: n, StackNetworkID: id}
	}
	logs, planks := b.ref(0).StackNetworkID, int32(0)
	var ids []int32
	for range 3 {
		b.request -= 2
		id := b.request
		consume, place := &p.ConsumeStackRequestAction{}, &p.PlaceStackRequestAction{}
		consume.Count, consume.Source = 1, slot(0, logs)
		place.Count, place.Source, place.Destination = 4, p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerCreatedOutput}, Slot: 50, StackNetworkID: id}, slot(8, planks)
		b.send(&packet.ItemStackRequest{Requests: []p.ItemStackRequest{{RequestID: id, Actions: []p.StackRequestAction{&p.AutoCraftRecipeStackRequestAction{RecipeNetworkID: b.recipe, NumberOfCrafts: 1}, consume, place}}}})
		ids, logs, planks = append(ids, id), id, id
	}
	for _, id := range ids {
		b.until("craft response", func(pk packet.Packet) bool {
			b.apply(pk)
			v, ok := pk.(*packet.ItemStackResponse)
			if !ok {
				return false
			}
			for _, r := range v.Responses {
				if r.RequestID == id {
					if r.Status != p.ItemStackResponseStatusOK {
						b.Fatalf("request %d was refused", id)
					}
					return true
				}
			}
			return false
		})
	}
	b.verify("items entity @p hotbar.8 oak_planks[count=12] if items entity @p hotbar.0 oak_log[count=5]")
}

func TestManualCraft(t *testing.T) {
	b := start(t)
	b.command("recipe give @a minecraft:oak_planks")
	b.command("item replace entity @a hotbar.0 with oak_log 1")
	b.waitSlot(0, "oak_log", 1)
	if b.recipe == 0 {
		b.until("oak planks recipe", func(pk packet.Packet) bool { b.apply(pk); return b.recipe != 0 })
	}
	a := &p.PlaceStackRequestAction{}
	a.Source, a.Destination, a.Count = b.ref(0), p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerCraftingInput}, Slot: 28}, 1
	b.act(true, a)
	b.until("crafting preview", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.InventorySlot)
		return ok && v.WindowID == p.WindowIDUI && v.Slot == 50 && v.NewItem.Stack.Count == 4
	})
	consume := &p.ConsumeStackRequestAction{}
	consume.Count, consume.Source = 1, a.Destination
	consume.Source.StackNetworkID = b.request
	b.act(true, &p.CraftRecipeStackRequestAction{RecipeNetworkID: b.recipe, NumberOfCrafts: 1}, consume, &p.CreateStackRequestAction{}, b.takeOutput(1, 4))
	b.verify("items entity @p hotbar.1 oak_planks[count=4] unless items entity @p hotbar.* oak_log")
}

func TestPickBlock(t *testing.T) {
	b := start(t)
	b.command("tp @a 12.5 -60 0.5 0 0")
	b.until("teleport", func(pk packet.Packet) bool { v, ok := pk.(*packet.MovePlayer); return ok && v.Position[0] == 12.5 })
	// Two changes in one section exercise the batched update path.
	b.command("fill 12 -60 2 13 -60 2 diamond_block")
	pos := p.BlockPos{12, -60, 2}
	b.until("diamond block", func(pk packet.Packet) bool {
		switch v := pk.(type) {
		case *packet.UpdateBlock:
			return v.Layer == 0 && v.Position == pos
		case *packet.UpdateSubChunkBlocks:
			for _, change := range v.Blocks {
				if change.BlockPos == pos {
					return true
				}
			}
		}
		return false
	})
	b.command("gamemode creative @a")
	b.until("creative mode", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetPlayerGameType)
		return ok && v.GameType == packet.GameTypeCreative
	})
	b.send(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: 2, InventorySlot: 2})
	b.send(&packet.BlockPickRequest{Position: pos, HotBarSlot: 2})
	b.waitSlot(2, "diamond_block", 1)
	b.verify("items entity @p weapon.mainhand diamond_block if items entity @p hotbar.2 diamond_block")
	b.send(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: 0})
	b.verify("entity @a unless items entity @p weapon.mainhand diamond_block")
}

func TestInFlight(t *testing.T) {
	b := start(t)
	b.command("item replace entity @a hotbar.0 with iron_ingot 16")
	b.waitSlot(0, "iron_ingot", 16)
	take := &p.TakeStackRequestAction{}
	take.Source, take.Destination, take.Count = b.ref(0), b.ref(-1), 8
	place := &p.PlaceStackRequestAction{}
	place.Source, place.Destination, place.Count = b.ref(-1), b.ref(1), 8
	place.Source.StackNetworkID = -2
	b.send(&packet.ItemStackRequest{Requests: []p.ItemStackRequest{
		{RequestID: -2, Actions: []p.StackRequestAction{take}},
		{RequestID: -4, Actions: []p.StackRequestAction{place}},
	}})
	b.until("both responses", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.ItemStackResponse)
		if !ok {
			return false
		}
		if len(v.Responses) != 2 || v.Responses[0].Status != p.ItemStackResponseStatusOK || v.Responses[1].Status != p.ItemStackResponseStatusOK {
			t.Fatal(v)
		}
		return true
	})
	b.verify("items entity @p hotbar.0 iron_ingot[count=8] if items entity @p hotbar.1 iron_ingot[count=8]")
	// A bound helmet stays equipped even if a client predicts the pickup.
	b.command("item replace entity @a armor.head with diamond_helmet[enchantments={binding_curse:1}]")
	var src p.StackRequestSlotInfo
	b.until("bound helmet", func(pk packet.Packet) bool {
		b.apply(pk)
		var item p.ItemInstance
		switch v := pk.(type) {
		case *packet.InventoryContent:
			if v.WindowID == p.WindowIDArmour {
				item = v.Content[0]
			}
		case *packet.InventorySlot:
			if v.WindowID == p.WindowIDArmour && v.Slot == 0 {
				item = v.NewItem
			}
		}
		if item.Stack.NetworkID != itemID("diamond_helmet") {
			return false
		}
		src = p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerArmor}, StackNetworkID: item.StackNetworkID}
		return true
	})
	b.request = -4
	take.Source, take.Destination, take.Count = src, b.ref(-1), 1
	b.act(true, take)
	b.until("Java cursor correction", func(pk packet.Packet) bool {
		b.apply(pk)
		return b.cursor.Stack.Count == 0
	})
	b.verify("items entity @p armor.head diamond_helmet")
}

func TestCreativeOnJoin(t *testing.T) {
	b := start(t)
	b.command("item replace entity @a hotbar.0 with stone 1")
	lists := 0
	b.until("first inventory after login", func(pk packet.Packet) bool {
		if v, ok := pk.(*packet.CreativeContent); ok {
			if len(v.Items) == 0 {
				t.Fatal("empty creative list")
			}
			lists++
		}
		b.apply(pk)
		return b.slots[0].Stack.NetworkID == itemID("stone")
	})
	if lists != 1 {
		t.Fatalf("received %d creative lists during login", lists)
	}
}

func TestGridRecipes(t *testing.T) {
	for _, tc := range []struct {
		inputs        [2]string
		output, check string
		count         byte
	}{
		{[2]string{"iron_sword[damage=100]", "iron_sword[damage=100]"}, "iron_sword", "iron_sword", 1},
		{[2]string{"leather_helmet", "red_dye"}, "leather_helmet", "leather_helmet[dyed_color]", 1},
		{[2]string{"shield", "white_banner"}, "shield", "shield[base_color]", 1},
		{[2]string{"filled_map[map_id=42]", "map"}, "filled_map", "filled_map[map_id=42,count=2]", 2},
		{[2]string{"paper", "gunpowder"}, "firework_rocket", "firework_rocket[count=3]", 3},
	} {
		t.Run(tc.output, func(t *testing.T) {
			b := start(t)
			b.book = make(map[int32]uint32)
			for n, input := range tc.inputs {
				b.command("item replace entity @a hotbar.%d with %s", n, input)
				name, _, _ := strings.Cut(input, "[")
				b.waitSlot(byte(n), name, 1)
				a := &p.PlaceStackRequestAction{}
				a.Source, a.Destination, a.Count = b.ref(n), p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerCraftingInput}, Slot: byte(28 + n)}, 1
				b.act(true, a)
			}
			var id uint32
			preview := false
			b.until("Java preview recipe", func(pk packet.Packet) bool {
				b.apply(pk)
				if slot, ok := pk.(*packet.InventorySlot); ok && slot.WindowID == p.WindowIDUI && slot.Slot == 50 && slot.NewItem.Stack.Count > 0 {
					preview = true
					t.Log("preview", slot.NewItem.Stack.ItemType, "book", b.book[itemID(tc.output)])
				}
				if known := b.book[itemID(tc.output)]; preview && known != 0 {
					id = known
					return true
				}
				v, ok := pk.(*packet.CraftingData)
				if !ok || v.ClearRecipes {
					return false
				}
				for _, r := range v.ShapedRecipes {
					if len(r.Output) == 1 && r.Output[0].NetworkID == itemID(tc.output) && r.Output[0].Count == uint16(tc.count) && r.Width == 2 && r.Height == 1 {
						id = r.RecipeNetworkID
						return true
					}
				}
				return false
			})
			b.act(true, &p.CraftRecipeStackRequestAction{RecipeNetworkID: id, NumberOfCrafts: 1}, b.takeOutput(2, tc.count))
			b.verify("items entity @p hotbar.2 " + tc.check + " unless items entity @p hotbar.0 * unless items entity @p hotbar.1 *")
		})
	}
}
