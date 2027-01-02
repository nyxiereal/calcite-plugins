//go:build linux

package inventory

import (
	"fmt"
	"slices"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestContainers(t *testing.T) {
	b := start(t)
	b.command("tp @a 12.5 -60 0.5 0 0")
	b.until("teleport", func(pk packet.Packet) bool { v, ok := pk.(*packet.MovePlayer); return ok && v.Position[0] == 12.5 })
	b.command("item replace entity @a hotbar.7 with map")
	b.waitSlot(7, "map", 1)
	b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickAir, HotBarSlot: 7, HeldItem: b.slots[7], Position: b.GameData().PlayerPosition}})
	b.waitSlot(7, "filled_map", 1)
	for n, tc := range []struct {
		name string
		kind byte
	}{
		{"barrel", p.ContainerTypeContainer}, {"shulker_box", p.ContainerTypeContainer}, {"furnace", p.ContainerTypeFurnace}, {"smoker", p.ContainerTypeSmoker}, {"blast_furnace", p.ContainerTypeBlastFurnace},
		{"crafting_table", p.ContainerTypeWorkbench}, {"anvil", p.ContainerTypeAnvil}, {"enchanting_table", p.ContainerTypeEnchantment}, {"brewing_stand", p.ContainerTypeBrewingStand},
		{"hopper", p.ContainerTypeHopper}, {"dispenser", p.ContainerTypeDispenser}, {"dropper", p.ContainerTypeDropper},
		{"grindstone", p.ContainerTypeGrindstone}, {"loom", p.ContainerTypeLoom}, {"cartography_table", p.ContainerTypeCartography}, {"smithing_table", p.ContainerTypeSmithingTable}, {"stonecutter", p.ContainerTypeStonecutter},
		{"crafter", p.ContainerTypeCrafter}, {"beacon", p.ContainerTypeBeacon},
		{`lectern[has_book=true]{Book:{id:"minecraft:written_book",count:1,components:{"minecraft:written_book_content":{title:"t",author:"a",pages:["one","two","three"]}}}}`, p.ContainerTypeLectern},
		{"chest[type=left,facing=north]", p.ContainerTypeContainer},
	} {
		x := int32(12 + n%2)
		pos := p.BlockPos{x, -60, 2}
		b.command("setblock %d -60 2 %s", x, tc.name)
		b.until(tc.name+" block", func(pk packet.Packet) bool {
			switch v := pk.(type) {
			case *packet.UpdateBlock:
				return v.Layer == 0 && v.Position == pos
			case *packet.UpdateSubChunkBlocks:
				// Another block in the section, such as the grass below, changed in the same tick.
				return slices.ContainsFunc(v.Blocks, func(c p.BlockChangeEntry) bool { return c.BlockPos == pos })
			}
			return false
		})
		if tc.name == "chest[type=left,facing=north]" {
			b.command("setblock %d -60 2 chest[type=right,facing=north]", x+1)
			b.until("second chest", func(pk packet.Packet) bool {
				v, ok := pk.(*packet.UpdateBlock)
				return ok && v.Layer == 0 && v.Position == (p.BlockPos{x + 1, -60, 2})
			})
		}
		b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickBlock, BlockPosition: pos, BlockFace: 2, ClickedPosition: [3]float32{.5, .5, 0}}})
		var window byte
		pages := int32(0)
		b.until(tc.name+" screen", func(pk packet.Packet) bool {
			b.apply(pk)
			if v, ok := pk.(*packet.BlockActorData); ok && v.Position == pos && tc.kind == p.ContainerTypeLectern {
				pages, _ = v.NBTData["totalPages"].(int32)
			}
			v, ok := pk.(*packet.ContainerOpen)
			if !ok {
				return false
			}
			if tc.kind == p.ContainerTypeLectern && pages != 3 {
				b.Fatalf("the book opened with %d pages", pages)
			}
			if v.ContainerType != tc.kind || v.ContainerPosition != pos {
				b.Fatalf("%s opened as %+v", tc.name, v)
			}
			window = v.WindowID
			return true
		})
		if tc.name == "chest[type=left,facing=north]" {
			b.until("double chest slots", func(pk packet.Packet) bool {
				v, ok := pk.(*packet.InventoryContent)
				return ok && v.WindowID == uint32(window) && len(v.Content) == 54
			})
		}
		switch tc.kind {
		case p.ContainerTypeFurnace:
			b.command("item replace entity @a hotbar.6 with iron_ingot 60")
			b.waitSlot(6, "iron_ingot", 60)
			b.command("item replace block %d -60 2 container.2 with iron_ingot 20", x)
			var src p.StackRequestSlotInfo
			b.until("smelted ingots", func(pk packet.Packet) bool {
				b.apply(pk)
				v, ok := pk.(*packet.InventorySlot)
				if !ok || v.WindowID != uint32(window) || v.Slot != 2 || v.NewItem.Stack.Count != 20 {
					return false
				}
				src = p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerFurnaceResult}, Slot: 2, StackNetworkID: v.NewItem.StackNetworkID}
				return true
			})
			first, second := &p.PlaceStackRequestAction{}, &p.PlaceStackRequestAction{}
			first.Source, first.Destination, first.Count = src, b.ref(6), 4
			second.Source, second.Destination, second.Count = src, b.ref(8), 16
			second.Source.StackNetworkID = b.request - 2
			b.act(true, first, second)
			b.verify("items entity @p hotbar.6 iron_ingot[count=64] if items entity @p hotbar.8 iron_ingot[count=16] unless items block 12 -60 2 container.2 iron_ingot")
		case p.ContainerTypeCartography:
			a := &p.PlaceStackRequestAction{}
			a.Source, a.Destination, a.Count = b.ref(7), p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerCartographyInput}, Slot: 12}, 1
			b.act(true, a)
			b.input("paper", "paper", 1, p.ContainerCartographyAdditional, 13)
			b.act(true, &p.CraftRecipeOptionalStackRequestAction{}, b.takeOutput(5, 1))
			b.verify("items entity @p hotbar.5 filled_map[map_id=1] unless items entity @p hotbar.1 paper")
		case p.ContainerTypeGrindstone:
			b.input("iron_sword[enchantments={sharpness:1}]", "iron_sword", 0, p.ContainerGrindstoneInput, 16)
			b.act(true, &p.CraftGrindstoneRecipeStackRequestAction{NumberOfCrafts: 1}, b.takeOutput(2, 1))
			b.verify("items entity @p hotbar.2 iron_sword unless items entity @p hotbar.0 iron_sword")
		case p.ContainerTypeAnvil:
			b.command("xp add @a 10 levels")
			b.input("diamond", "diamond", 0, p.ContainerAnvilInput, 1)
			b.request -= 2
			b.send(&packet.ItemStackRequest{Requests: []p.ItemStackRequest{{RequestID: b.request, FilterStrings: []string{"Named"}, Actions: []p.StackRequestAction{&p.CraftRecipeOptionalStackRequestAction{FilterStringIndex: 0}, b.takeOutput(3, 1)}}}})
			b.response(true)
			b.verify("items entity @p hotbar.3 diamond[custom_name] unless items entity @p hotbar.0 diamond")
		case p.ContainerTypeLoom:
			b.input("white_banner", "white_banner", 0, p.ContainerLoomInput, 9)
			b.input("red_dye", "red_dye", 1, p.ContainerLoomDye, 10)
			b.act(true, &p.CraftLoomRecipeStackRequestAction{Pattern: "bs", TimesCrafted: 1}, b.takeOutput(4, 1))
			b.verify("items entity @p hotbar.4 white_banner[banner_patterns] unless items entity @p hotbar.1 red_dye")
		}
		if tc.kind == p.ContainerTypeLectern {
			readPage := func(n int32) {
				b.until("lectern page", func(pk packet.Packet) bool {
					v, ok := pk.(*packet.BlockActorData)
					return ok && v.Position == pos && v.NBTData["page"] == n && v.NBTData["totalPages"] == int32(3) && v.NBTData["book"] != nil
				})
			}
			readPage(0)
			next := &packet.LecternUpdate{Position: pos, Page: 1, PageCount: 2}
			b.send(next)
			readPage(1)
			b.verify("block 13 -60 2 lectern{Page:2}")
			b.send(next)
		} else {
			b.send(&packet.ContainerClose{WindowID: window, ContainerType: tc.kind})
		}
		b.until(tc.name+" close", func(pk packet.Packet) bool { v, ok := pk.(*packet.ContainerClose); return ok && v.WindowID == window })
	}
}

func TestHorse(t *testing.T) {
	b := start(t)
	b.command("item replace entity @a hotbar.1 with saddle")
	b.waitSlot(1, "saddle", 1)
	b.command("execute at @p run summon minecraft:horse ~ ~ ~2 {Tame:1b,NoAI:1b}")
	var id uint64
	b.until("horse", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.AddActor)
		if ok && v.EntityType == "minecraft:horse" {
			id = v.EntityRuntimeID
			return true
		}
		return false
	})
	b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemOnEntityTransactionData{ActionType: p.UseItemOnEntityActionInteract, TargetEntityRuntimeID: id}})
	b.until("mounted", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.SetActorLink)
		return ok && v.EntityLink.RiddenEntityUniqueID == int64(id) && v.EntityLink.RiderEntityUniqueID == 1
	})
	b.send(&packet.Interact{ActionType: packet.InteractActionOpenInventory, TargetEntityRuntimeID: 1})
	var win byte
	b.until("mount inventory", func(pk packet.Packet) bool {
		b.apply(pk)
		switch v := pk.(type) {
		case *packet.UpdateEquip:
			if v.EntityUniqueID != int64(id) || v.Size != 2 || len(v.SerialisedInventoryData) == 0 {
				t.Fatal(v)
			}
			win = v.WindowID
		case *packet.ContainerOpen:
			if v.ContainerType != p.ContainerTypeHorse || v.WindowID != win {
				t.Fatal(v)
			}
		case *packet.InventoryContent:
			return win != 0 && v.WindowID == uint32(win) && len(v.Content) == 2
		}
		return false
	})
	a := &p.PlaceStackRequestAction{}
	a.Source, a.Destination, a.Count = b.ref(1), p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: p.ContainerHorseEquip}}, 1
	b.act(true, a)
	b.verify("items entity @e[type=horse,limit=1] saddle saddle unless items entity @p hotbar.1 saddle")
	b.command("kill @e[type=horse]")
	b.until("horse inventory closed", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.ContainerClose)
		return ok && v.ServerSide && v.WindowID == win
	})
}

func TestTemporaryChest(t *testing.T) {
	b := start(t)
	b.command("execute at @p run summon minecraft:chest_minecart ~ ~ ~2")
	var id uint64
	b.until("chest minecart", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.AddActor)
		if ok && v.EntityType == "minecraft:chest_minecart" {
			id = v.EntityRuntimeID
			return true
		}
		return false
	})
	b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemOnEntityTransactionData{ActionType: p.UseItemOnEntityActionInteract, TargetEntityRuntimeID: id}})
	var win byte
	var pos p.BlockPos
	chest, _ := world.DefaultState("minecraft:chest")
	replied := false
	b.until("temporary chest", func(pk packet.Packet) bool {
		switch v := pk.(type) {
		case *packet.UpdateBlock:
			if v.NewBlockRuntimeID == world.NetworkID(chest) {
				pos = v.Position
			}
		case *packet.NetworkStackLatency:
			if v.Timestamp >= 0 {
				return false
			}
			if !v.NeedsResponse || pos == (p.BlockPos{}) {
				t.Fatal("latency before fake chest")
			}
			b.send(&packet.NetworkStackLatency{Timestamp: v.Timestamp * 1_000_000, NeedsResponse: true})
			replied = true
		case *packet.ContainerOpen:
			if !replied {
				t.Fatal("open before latency reply")
			}
			if pos == (p.BlockPos{}) || pos != v.ContainerPosition || v.ContainerType != p.ContainerTypeContainer {
				t.Fatal(v, pos)
			}
			win = v.WindowID
			return true
		}
		return false
	})
	b.verify(fmt.Sprintf("block %d %d %d air", pos[0], pos[1], pos[2]))
	b.send(&packet.ContainerClose{WindowID: win, ContainerType: p.ContainerTypeContainer})
	b.until("restore air", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.UpdateBlock)
		return ok && v.Position == pos && v.Layer == 0 && v.NewBlockRuntimeID == world.NetworkID(0)
	})
}

func (b *bot) input(stack, name string, n byte, container, slot byte) {
	b.Helper()
	b.command("item replace entity @a hotbar.%d with %s", n, stack)
	b.waitSlot(n, name, 1)
	a := &p.PlaceStackRequestAction{}
	a.Source, a.Destination, a.Count = b.ref(int(n)), p.StackRequestSlotInfo{Container: p.FullContainerName{ContainerID: container}, Slot: slot}, 1
	b.act(true, a)
}
