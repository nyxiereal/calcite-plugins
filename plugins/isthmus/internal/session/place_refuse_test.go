package session

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func placing(t *testing.T) (*blockActions, *[]packet.Packet, func(tick uint64, y int32, predicted bool)) {
	a := testBlocks()
	a.ready = true
	a.java = new(java.Client)
	a.pos.Pos = model.Vec3{X: .5, Y: 2, Z: .5}
	a.inventory.own = a.inventory.makeMenu(playerLayout, 0)
	a.inventory.set(&a.inventory.player[36], testStack("stone", 64), 0)
	rules := bedrockRules{t: t}
	var sent []packet.Packet
	a.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
	return a, &sent, func(tick uint64, y int32, predicted bool) {
		a.clientTick = tick
		u := p.UseItemTransactionData{
			ActionType: p.UseItemActionClickBlock, TriggerType: p.TriggerTypeSimulationTick, BlockPosition: p.BlockPos{0, y, 0}, BlockFace: 1,
			HeldItem: a.inventory.player[36].view, ClickedPosition: mgl32.Vec3{.5, 1, .5},
		}
		if predicted {
			u.ClientPrediction = p.ClientPredictionSuccess
		}
		a.use(u, model.Rotation{})
	}
}

// A player who jumps and holds the button clicks the same spot each tick until the block fits.
func TestHeldClickPlacesOnceItFits(t *testing.T) {
	a, sent, click := placing(t)
	click(10, 0, false)
	if a.seq != 0 || len(*sent) != 0 {
		t.Fatal("sent Java a click that the client knows can't place", a.seq, *sent)
	}
	click(11, 0, true)
	dest := model.BlockPos{Y: 1}
	if a.seq != 1 || a.predictions[dest] != 1 || len(a.spent) != 1 {
		t.Fatal("lost the click that placed the block", a.seq, a.predictions)
	}
	// The next block goes on one that Java has yet to confirm.
	click(13, 1, true)
	if len(a.bridges) != 1 {
		t.Fatal("lost the second block of a pillar")
	}
	a.terrain.set(model.BlockChange{Pos: dest, State: 1}, 0)
	delete(a.predictions, dest)
	a.ack(1)
	a.continueBridge()
	if len(a.bridges) != 0 || a.seq != 2 || a.predictions[model.BlockPos{Y: 2}] != 2 {
		t.Fatal("did not continue the pillar", a.seq, a.predictions)
	}
}

func TestRefusedBlockComesBack(t *testing.T) {
	a, sent, click := placing(t)
	count := func() (blocks, items int) {
		for _, pk := range *sent {
			switch v := pk.(type) {
			case *packet.UpdateBlock:
				if v.Layer == 0 && v.Position == (p.BlockPos{0, 1, 0}) && v.NewBlockRuntimeID == world.NetworkID(0) {
					blocks++
				}
			case *packet.InventorySlot:
				if v.Slot == 0 && v.NewItem.Stack.Count == 64 {
					items++
				}
			}
		}
		*sent = nil
		return
	}
	// Java acknowledges the click but changes neither the block nor the stack.
	click(1, 0, true)
	a.ack(a.seq)
	for range spentGrace {
		a.clock++
		a.returnSpent()
	}
	if blocks, items := count(); blocks != 1 || items != 1 {
		t.Fatal("after a refusal by Java", blocks, items)
	}
	// An accepted click leaves the count to Java.
	click(10, 0, true)
	a.inventory.set(&a.inventory.player[36], testStack("stone", 63), 0)
	a.ack(a.seq)
	a.clock += spentGrace
	a.returnSpent()
	if _, items := count(); items != 0 || len(a.spent) != 0 {
		t.Fatal("repeated an accepted stack", items)
	}
	a.inventory.set(&a.inventory.player[36], testStack("stone", 64), 0)
	// Clicks the bridge refuses itself.
	a.budget = 0
	click(20, 0, true)
	if blocks, items := count(); blocks != 1 || items != 1 {
		t.Fatal("after running out of budget", blocks, items)
	}
}

// Java repeats the blocks around a click. That answer can reach the client after it has placed something there.
func TestUnchangedBlocksStayQuiet(t *testing.T) {
	d := driveSession(t, new(java.Client))
	var sent []packet.Packet
	d.writePacket = func(pk packet.Packet) error { d.rules.check(pk); sent = append(sent, pk); return nil }
	d.join()
	d.spawn()
	at := cellAt(vector(d.pos.Pos))
	state, ok := d.block(at)
	if !ok {
		t.Fatal("no terrain at spawn")
	}
	updates := func(state uint32) int {
		sent = nil
		d.handle(java.Blocks{Changes: []model.BlockChange{{Pos: at, State: state}}})
		n := 0
		for _, pk := range sent {
			if u, ok := pk.(*packet.UpdateBlock); ok && u.Layer == 0 && u.Position == bedPos(at) {
				n++
			}
		}
		return n
	}
	if updates(state) != 0 || updates(state+1) != 1 || updates(state+1) != 0 {
		t.Fatal("wrong block updates")
	}
}
