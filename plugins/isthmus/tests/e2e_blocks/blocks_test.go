//go:build linux

package blocks

import (
	"fmt"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (b *bot) block(pos p.BlockPos, ok func(uint32) bool) {
	b.Helper()
	b.until(fmt.Sprintf("block at %v", pos), func(pk packet.Packet) bool {
		switch u := pk.(type) {
		case *packet.UpdateBlock:
			return u.Position == pos && u.Layer == 0 && ok(u.NewBlockRuntimeID)
		case *packet.UpdateSubChunkBlocks:
			for _, c := range u.Blocks {
				if c.BlockPos == pos && ok(c.BlockRuntimeID) {
					return true
				}
			}
		}
		return false
	})
}

func (b *bot) equip(item string, count int) {
	b.Helper()
	b.command("item replace entity @a weapon.mainhand with %s %d", item, count)
	id, _ := items.JavaID("minecraft:" + item)
	var expected p.ItemInstance
	if item != "air" {
		var err error
		expected, err = (items.Context{}).Bedrock(items.Stack{ID: id, Count: int32(count)}, 1)
		b.check(err)
	}
	b.until("equip "+item, func(pk packet.Packet) bool {
		var v p.ItemInstance
		switch u := pk.(type) {
		case *packet.InventoryContent:
			if u.WindowID != 0 || len(u.Content) == 0 {
				return false
			}
			v = u.Content[0]
		case *packet.InventorySlot:
			if u.WindowID != 0 || u.Slot != 0 {
				return false
			}
			v = u.NewItem
		default:
			return false
		}
		if v.Stack.NetworkID != expected.Stack.NetworkID || v.Stack.Count != expected.Stack.Count {
			return false
		}
		b.hand = v
		return true
	})
}

func (b *bot) verify(cond string) {
	b.Helper()
	b.command("execute if " + cond + " run say blocks-confirmed")
	b.wait("blocks-confirmed")
}

func join(t *testing.T, port int) (*bot, mgl32.Vec3) {
	t.Helper()
	t.Parallel()
	b := start(t, port)
	b.command("tp @a 12.5 -60 0.5 0 0")
	var eye mgl32.Vec3
	b.until("teleport", func(pk packet.Packet) bool {
		m, ok := pk.(*packet.MovePlayer)
		if ok && m.Position[0] == 12.5 {
			eye = m.Position
			return true
		}
		return false
	})
	return b, eye
}

func TestMining(t *testing.T) {
	b, eye := join(t, 27750)
	pos := p.BlockPos{12, -59, 3}
	air := world.NetworkID(0)
	for n, pair := range []struct {
		tool, block string
		ticks       int
	}{{"diamond_pickaxe", "stone", 6}, {"diamond_axe", "oak_log", 8}, {"diamond_shovel", "dirt", 2}, {"diamond_hoe", "hay_block", 2}, {"shears", "white_wool", 5}, {"diamond_sword", "cobweb", 8}} {
		t.Log(pair)
		b.equip(pair.tool, 1)
		b.command("setblock 12 -59 3 " + pair.block)
		b.block(pos, func(id uint32) bool { return id != air })
		start := time.Now()
		if n == 0 {
			b.send(&packet.PlayerAuthInput{Tick: 1, Position: eye, InputData: p.NewInputFlagsFromIDs(packet.InputFlagCount, []int32{packet.InputFlagPerformBlockActions}), BlockActions: p.Option([]p.PlayerBlockAction{{Action: p.PlayerActionStartBreak, BlockPos: pos, Face: 2}})})
		} else {
			b.send(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: p.PlayerActionStartBreak, BlockPosition: pos, BlockFace: 2})
		}
		b.block(pos, func(id uint32) bool { return id == air })
		elapsed := time.Since(start)
		t.Logf("%s took %s", pair.block, elapsed)
		if elapsed < time.Duration(pair.ticks-1)*50*time.Millisecond-15*time.Millisecond || elapsed > time.Duration(pair.ticks+5)*50*time.Millisecond {
			t.Errorf("%s took %s for %d ticks", pair.block, elapsed, pair.ticks)
		}
		b.verify("block 12 -59 3 air")
	}

	t.Log("cancel a prediction, switch targets and switch tools")
	b.command("setblock 12 -59 3 stone")
	b.block(pos, func(id uint32) bool { return id == world.NetworkID(1) })
	startDig := func(at p.BlockPos) {
		b.send(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: p.PlayerActionStartBreak, BlockPosition: at, BlockFace: 2})
	}
	startDig(pos)
	b.send(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: p.PlayerActionPredictDestroyBlock, BlockPosition: pos, BlockFace: 2})
	b.send(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: p.PlayerActionAbortBreak, BlockPosition: pos, BlockFace: -1})
	b.block(pos, func(id uint32) bool { return id == world.NetworkID(1) })
	other := p.BlockPos{13, -59, 3}
	b.command("setblock 13 -59 3 stone")
	b.block(other, func(id uint32) bool { return id == world.NetworkID(1) })
	startDig(pos)
	startDig(other)
	b.equip("diamond_pickaxe", 1)
	b.block(other, func(id uint32) bool { return id == air })
	b.verify("block 13 -59 3 air if block 12 -59 3 stone")
	t.Log("continue into the next stone before the sixth tick")
	b.command("setblock 13 -59 3 stone")
	b.block(other, func(id uint32) bool { return id == world.NetworkID(1) })
	startDig(pos)
	b.until("first chip", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.LevelEvent)
		return ok && v.EventType == packet.LevelEventParticlesCrackBlockNorth && uint32(v.EventData) == world.NetworkID(1)
	})
	<-time.After(210 * time.Millisecond)
	b.send(&packet.PlayerAuthInput{Tick: 2, Position: eye, InputData: p.NewInputFlagsFromIDs(packet.InputFlagCount, []int32{packet.InputFlagPerformBlockActions}), BlockActions: p.Option([]p.PlayerBlockAction{{Action: p.PlayerActionPredictDestroyBlock, BlockPos: pos, Face: 2}, {Action: p.PlayerActionContinueDestroyBlock, BlockPos: other, Face: 2}})})
	b.block(pos, func(id uint32) bool { return id == air })
	b.block(other, func(id uint32) bool { return id == air })
	b.verify("block 12 -59 3 air if block 13 -59 3 air")
	t.Log("instant survival break")
	b.command("setblock 12 -60 3 torch")
	torch := p.BlockPos{12, -60, 3}
	b.block(torch, func(id uint32) bool { return id != air })
	startDig(torch)
	b.block(torch, func(id uint32) bool { return id == air })
	b.verify("block 12 -60 3 air")
}

func TestBlockActions(t *testing.T) {
	b, eye := join(t, 27752)
	pos := p.BlockPos{12, -59, 3}
	air := world.NetworkID(0)
	t.Log("place on all faces")
	b.command("gamemode creative @a")
	b.equip("cobblestone", 16)
	b.command("setblock 12 -59 3 stone")
	b.block(pos, func(id uint32) bool { return id == world.NetworkID(1) })
	for face, d := range []p.BlockPos{{0, -1, 0}, {0, 1, 0}, {0, 0, -1}, {0, 0, 1}, {-1, 0, 0}, {1, 0, 0}} {
		dest := pos
		for i := range d {
			dest[i] += d[i]
		}
		b.use(pos, int32(face))
		b.block(dest, func(id uint32) bool { return id == uint32(b.hand.Stack.BlockRuntimeID) })
		b.verify(fmt.Sprintf("block %d %d %d cobblestone", dest[0], dest[1], dest[2]))
	}
	t.Log("bridge from a predicted block")
	b.use(p.BlockPos{13, -59, 3}, 5)
	next := p.UseItemTransactionData{BlockPosition: p.BlockPos{14, -59, 3}, BlockFace: 5, ClickedPosition: mgl32.Vec3{1, .5, .5}, HeldItem: b.hand, TriggerType: p.TriggerTypeSimulationTick, ClientPrediction: p.ClientPredictionSuccess, BlockRuntimeID: uint32(b.hand.Stack.BlockRuntimeID)}
	b.send(&packet.PlayerAuthInput{Tick: 2, Position: eye, InputData: p.NewInputFlagsFromIDs(packet.InputFlagCount, []int32{packet.InputFlagPerformItemInteraction}), ItemInteractionData: p.Option(next)})
	b.send(&packet.InventoryTransaction{TransactionData: &next})
	b.block(p.BlockPos{15, -59, 3}, func(id uint32) bool { return id == uint32(b.hand.Stack.BlockRuntimeID) })
	b.verify("block 14 -59 3 cobblestone if block 15 -59 3 cobblestone")
	b.command("fill 11 -60 2 15 -58 4 air")
	b.block(pos, func(id uint32) bool { return id == air })
	t.Log("door")
	b.equip("oak_door", 1)
	door := p.BlockPos{12, -60, 3}
	b.use(p.BlockPos{12, -61, 3}, 1)
	var closed uint32
	b.block(door, func(id uint32) bool { closed = id; return id != air })
	b.use(door, 2)
	b.use(door, 2)
	b.until("door sound", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.LevelSoundEvent)
		return ok && v.SoundType == packet.SoundEventDoorOpen
	})
	b.block(door, func(id uint32) bool { return id != closed && id != air })
	b.verify("block 12 -60 3 oak_door[open=true]")
	t.Log("chest")
	chest := p.BlockPos{10, -60, 2}
	b.command("setblock 10 -60 2 chest")
	b.block(chest, func(id uint32) bool { return id != air })
	for range 2 {
		b.use(chest, 1)
		var opened *packet.ContainerOpen
		b.until("chest", func(pk packet.Packet) bool {
			w, ok := pk.(*packet.ContainerOpen)
			if !ok || w.ContainerPosition != chest {
				return false
			}
			opened = w
			return true
		})
		b.send(&packet.ContainerClose{WindowID: opened.WindowID, ContainerType: opened.ContainerType})
		b.until("chest close", func(pk packet.Packet) bool { _, ok := pk.(*packet.ContainerClose); return ok })
	}
	t.Log("sneak and place with the offhand")
	b.command("item replace entity @a weapon.offhand with gold_block")
	var off p.ItemInstance
	b.until("offhand", func(pk packet.Packet) bool {
		switch u := pk.(type) {
		case *packet.InventoryContent:
			if u.WindowID == p.WindowIDOffHand && len(u.Content) > 0 {
				off = u.Content[0]
			}
		case *packet.InventorySlot:
			if u.WindowID == p.WindowIDOffHand {
				off = u.NewItem
			}
		}
		return off.Stack.Count > 0
	})
	click := p.UseItemTransactionData{Hand: p.HandSlotOffHand, BlockPosition: chest, BlockFace: 2, ClickedPosition: mgl32.Vec3{.5, .5, 0}, HeldItem: off, TriggerType: p.TriggerTypePlayerInput, ClientPrediction: p.ClientPredictionSuccess}
	b.send(&packet.PlayerAuthInput{Tick: 3, Position: eye, InputData: p.NewInputFlagsFromIDs(packet.InputFlagCount, []int32{packet.InputFlagStartSneaking, packet.InputFlagPerformItemInteraction}), ItemInteractionData: p.Option(click)})
	b.block(p.BlockPos{10, -60, 1}, func(id uint32) bool { return id == uint32(off.Stack.BlockRuntimeID) })
	b.verify("block 10 -60 1 gold_block")
	b.send(&packet.PlayerAuthInput{Tick: 4, Position: eye, InputData: p.NewInputFlagsFromIDs(packet.InputFlagCount, []int32{packet.InputFlagStopSneaking})})
	t.Log("sign")
	b.equip("oak_sign", 1)
	sign := p.BlockPos{14, -60, 2}
	b.use(p.BlockPos{14, -61, 2}, 1)
	edit := func(side, text string) {
		t.Helper()
		b.until("sign editor "+side, func(pk packet.Packet) bool {
			w, ok := pk.(*packet.OpenSign)
			if !ok || w.Position != sign {
				return false
			}
			if w.FrontSide != (side == "FrontText") {
				t.Fatalf("expected editor for %s", side)
			}
			return true
		})
		b.send(&packet.BlockActorData{Position: sign, NBTData: map[string]any{"id": "Sign", side: map[string]any{"Text": text + "\nsecond"}}})
		b.until("Java sign edit", func(pk packet.Packet) bool {
			u, ok := pk.(*packet.BlockActorData)
			if !ok || u.Position != sign {
				return false
			}
			v, _ := u.NBTData[side].(map[string]any)
			return v["Text"] == text+"\nsecond"
		})
	}
	edit("FrontText", "Isthmus")
	b.equip("stick", 1)
	b.command("tp @a 14.5 -60 4.5 180 0")
	b.until("move behind sign", func(pk packet.Packet) bool { u, ok := pk.(*packet.MovePlayer); return ok && u.Position[2] == 4.5 })
	b.use(sign, 3)
	edit("BackText", "reverse")
	b.command("data get block 14 -60 2")
	b.wait("reverse")
	b.command("data get block 14 -60 2")
	b.wait("Isthmus")
}

func TestHeldItemsAndProtection(t *testing.T) {
	b, eye := join(t, 27754)
	t.Log("food")
	b.command("gamemode survival @a")
	b.equip("golden_apple", 2)
	// Switching to the bow midway through a server title must leave the title alone.
	b.command("title @a times 5 100 10")
	b.command(`title @a title "Announcement"`)
	b.until("server title", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetTitle)
		return ok && v.ActionType == packet.TitleActionSetTitle && v.Text == "Announcement"
	})
	b.titleVisible = true
	b.use(p.BlockPos{}, -1)
	b.until("apple consumed", func(pk packet.Packet) bool {
		u, ok := pk.(*packet.InventorySlot)
		return ok && u.WindowID == 0 && u.Slot == 0 && u.NewItem.Stack.NetworkID == b.hand.Stack.NetworkID && u.NewItem.Stack.Count == 1
	})
	t.Log("bow")
	b.command("give @a arrow 2")
	b.equip("bow", 1)
	b.use(p.BlockPos{}, -1)
	clock := time.NewTicker(time.Second / 20)
	defer clock.Stop()
	for n := range 23 {
		<-clock.C
		b.send(&packet.PlayerAuthInput{Tick: uint64(5 + n), Position: eye})
	}
	b.send(&packet.InventoryTransaction{TransactionData: &p.ReleaseItemTransactionData{HeldItem: b.hand}})
	b.until("arrow fired", func(pk packet.Packet) bool {
		u, ok := pk.(*packet.AddActor)
		return ok && u.EntityType == "minecraft:arrow"
	})
	b.verify("entity @e[type=arrow]")
	b.command("title @a clear")
	b.titleVisible = false
	b.until("server title cleared", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetTitle)
		if ok && v.ActionType != packet.TitleActionClear {
			t.Fatalf("indicator interrupted server title: %v", v)
		}
		return ok
	})
	t.Log("shield, touch swing and automatic reblock")
	b.equip("shield", 1)
	sneak := func(tick uint64, flags ...int32) {
		b.send(&packet.PlayerAuthInput{Tick: tick, Position: eye, InputMode: packet.InputModeTouch, InputData: p.NewInputFlagsFromIDs(packet.InputFlagCount, flags)})
	}
	blocking := func(want bool) {
		b.until(fmt.Sprintf("blocking %t", want), func(pk packet.Packet) bool {
			v, ok := pk.(*packet.SetActorData)
			if !ok || v.EntityRuntimeID != 1 || v.EntityMetadata[p.EntityDataKeyFlagsTwo] == nil {
				return false
			}
			return v.EntityMetadata.Flag(p.EntityDataKeyFlagsTwo, p.EntityDataFlagBlocking-64) == want
		})
	}
	sneak(29, packet.InputFlagStartSneaking)
	blocking(true)
	sneak(30, packet.InputFlagMissedSwing)
	blocking(false)
	blocking(true)
	sneak(31, packet.InputFlagStopSneaking)
	blocking(false)
	t.Log("protected break")
	b.command("setworldspawn 12 -60 0")
	b.command("gamemode creative @a")
	b.command("setblock 12 -59 2 stone")
	protected := p.BlockPos{12, -59, 2}
	stone := func(id uint32) bool { return id == world.NetworkID(1) }
	b.block(protected, stone)
	b.send(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: p.PlayerActionCreativePlayerDestroyBlock, BlockPosition: protected, BlockFace: 2})
	b.block(protected, stone)
	b.verify("block 12 -59 2 stone")

	t.Log("sticky piston")
	base := p.BlockPos{10, -60, -2}
	b.command("setblock 10 -60 -2 sticky_piston[facing=east]")
	b.command("setblock 11 -60 -2 stone")
	b.block(p.BlockPos{11, -60, -2}, stone)
	b.command("setblock 9 -60 -2 redstone_block")
	b.until("piston extending", func(pk packet.Packet) bool {
		u, ok := pk.(*packet.BlockActorData)
		if !ok || u.Position != base || u.NBTData["State"] != byte(1) {
			return false
		}
		if fmt.Sprint(u.NBTData["AttachedBlocks"]) != "[11 -60 -2]" {
			t.Fatalf("unexpected piston attachments: %v", u.NBTData)
		}
		return true
	})
	b.block(p.BlockPos{12, -60, -2}, stone)
	b.verify("block 12 -60 -2 stone")
	b.command("setblock 9 -60 -2 air")
	b.until("piston retracting", func(pk packet.Packet) bool {
		u, ok := pk.(*packet.BlockActorData)
		return ok && u.Position == base && u.NBTData["State"] == byte(3)
	})
	b.block(p.BlockPos{11, -60, -2}, stone)
	b.verify("block 11 -60 -2 stone")
}

func (b *bot) use(pos p.BlockPos, face int32) {
	b.Helper()
	u := &p.UseItemTransactionData{BlockPosition: pos, BlockFace: face, ClickedPosition: mgl32.Vec3{.5, .5, .5}, HeldItem: b.hand, TriggerType: p.TriggerTypePlayerInput, ClientPrediction: p.ClientPredictionSuccess}
	if face < 0 {
		u.ActionType = p.UseItemActionClickAir
	} else {
		u.ClickedPosition[[6]int{1, 1, 2, 2, 0, 0}[face]] = float32(face % 2)
	}
	b.send(&packet.InventoryTransaction{TransactionData: u})
}
