package world

import (
	"math"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestMapping(t *testing.T) {
	if len(StartGameBlocks()) != 125 || len(biomeIDs) != 68 {
		t.Fatal("unexpected Bedrock definitions")
	}
	for id, want := range map[uint32]Material{
		0: Air, 19479: Air, 89: Liquid, 105: Liquid, 19248: Liquid, 2370: Liquid, 19480: Liquid,
		1: Solid, 16002: Solid, 16003: Solid, math.MaxUint32: Solid,
	} {
		if got := Collision(id); got != want {
			t.Errorf("collision for %d = %d, want %d", id, got, want)
		}
	}
	for id, wet := range map[uint32]bool{89: false, 16002: true, 16003: false, 5543: true, 5544: false, 6891: true, 6892: false, 19248: true, 2370: true, 19480: true} {
		if lookup(id).wet() != wet {
			t.Errorf("waterlogged flag for %d", id)
		}
	}
	if DimensionID(model.Dimension{Name: "custom:sky"}) != 0 || DimensionID(model.Dimension{Name: "minecraft:the_nether"}) != 1 || DimensionID(model.Dimension{Name: "minecraft:the_end"}) != 2 {
		t.Fatal("wrong dimension IDs")
	}
}

func TestUpdates(t *testing.T) {
	pos := model.BlockPos{X: -5, Y: -33, Z: 17}
	changes := []model.BlockChange{
		{Pos: pos, State: 16002},
		{Pos: pos, State: 1},
		{Pos: model.BlockPos{Y: 320}, State: 1},
		{Pos: model.BlockPos{Y: -65}, State: 1},
		{Pos: model.BlockPos{X: 16, Y: 319}, State: math.MaxUint32},
	}
	for _, m := range []networkMode{true, false} {
		result := m.sectionUpdates(changes, overworld)
		if len(result) != 2 {
			t.Fatalf("got %d packets", len(result))
		}
		a, b := result[0].(*packet.UpdateSubChunkBlocks), result[1].(*packet.UpdateSubChunkBlocks)
		if a.Position != (protocol.BlockPos{-16, -48, 16}) || b.Position != (protocol.BlockPos{16, 304, 0}) || len(a.Blocks) != 2 || len(a.Extra) != 2 || len(b.Blocks) != 1 {
			t.Fatal("wrong batch boundaries")
		}
		for i, c := range changes {
			pair := m.blockUpdate(c, overworld)
			if i == 2 || i == 3 {
				if len(pair) != 0 {
					t.Fatal("update outside Bedrock range")
				}
				continue
			}
			batch, j := a, i
			if i == 4 {
				batch, j = b, 0
			}
			for layer, entry := range []protocol.BlockChangeEntry{batch.Blocks[j], batch.Extra[j]} {
				single := pair[layer].(*packet.UpdateBlock)
				if single.Position != (protocol.BlockPos{c.Pos.X, c.Pos.Y, c.Pos.Z}) || single.Layer != uint32(layer) || single.Position != entry.BlockPos || single.NewBlockRuntimeID != entry.BlockRuntimeID || entry.Flags != packet.BlockUpdateNetwork {
					t.Fatalf("invalid update %d layer %d", i, layer)
				}
			}
		}
		if a.Extra[0].BlockRuntimeID != m.id(14898) || a.Extra[1].BlockRuntimeID != m.id(19888) || a.Blocks[1].BlockRuntimeID != m.id(3524) || b.Blocks[0].BlockRuntimeID != m.id(1826) {
			t.Fatal("incorrect water, air, stone or fallback ID")
		}
	}
	if len(SectionUpdates(make([]model.BlockChange, 4097), overworld)) != 2 {
		t.Fatal("oversized update batch")
	}
}

func TestPotRefresh(t *testing.T) {
	for _, name := range []string{"flower_pot", "potted_oak_sapling"} {
		change := model.BlockChange{Pos: model.BlockPos{X: 3, Y: -11, Z: -2}, State: testState(name)}
		for _, updates := range [][]packet.Packet{BlockUpdate(change, overworld), SectionUpdates([]model.BlockChange{change}, overworld)} {
			refresh := updates[len(updates)-2].(*packet.UpdateBlock)
			actor := updates[len(updates)-1].(*packet.BlockActorData)
			if actor.NBTData["id"] != "FlowerPot" || refresh.Position != actor.Position || refresh.NewBlockRuntimeID != NetworkID(change.State) || refresh.Flags != packet.BlockUpdateNeighbours|packet.BlockUpdateNetwork|packet.BlockUpdatePriority {
				t.Fatal(refresh, actor)
			}
		}
	}
}
