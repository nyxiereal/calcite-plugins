//go:build linux

package plugins

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (s *server) block(b *bot, pos p.BlockPos, name string) {
	b.t.Helper()
	s.confirm(b, fmt.Sprintf("block %d %d %d %s", pos[0], pos[1], pos[2], name))
}

func (b *bot) dig(pos p.BlockPos) {
	b.write(&packet.PlayerAction{ActionType: p.PlayerActionStartBreak, BlockPosition: pos, BlockFace: 2, EntityRuntimeID: 1})
}

func TestTimberline(t *testing.T) {
	s := start(t)
	b := join(t, "Logger")
	s.tp(b, .5, -60, .5, 0, 20)
	s.equip(b, "diamond_pickaxe", 1)
	s.command("setblock 0 -60 3 stone")
	b.stand(5)
	target := p.BlockPos{0, -60, 3}
	b.stage = "dig"
	start := time.Now()
	b.dig(target)
	air := world.NetworkID(0)
	until(b, func(pk packet.Packet) bool {
		switch u := pk.(type) {
		case *packet.UpdateBlock:
			return u.Position == target && u.Layer == 0 && u.NewBlockRuntimeID == air
		case *packet.UpdateSubChunkBlocks:
			for _, change := range u.Blocks {
				if change.BlockPos == target && change.BlockRuntimeID == air {
					return true
				}
			}
		}
		return false
	})
	elapsed := time.Since(start)
	t.Log("mined stone in", elapsed)
	// A diamond pickaxe takes six ticks to break stone. Allow for tick boundaries and network delay.
	if elapsed < 200*time.Millisecond || elapsed > time.Second {
		t.Errorf("unexpected mining time %v", elapsed)
	}
	s.block(b, target, "air")
	s.checkpoint(b, "dig")
	s.command("fill -1 -57 2 1 -56 4 oak_leaves[distance=1]")
	s.command("fill 0 -60 3 0 -57 3 oak_log")
	s.equip(b, "diamond_axe", 1)
	b.pitch = 15
	b.stage = "preview"
	b.stand(12, packet.InputFlagSneaking)
	var previews int
	s.command("say preview-end")
	until(b, func(pk packet.Packet) bool {
		switch m := pk.(type) {
		case *packet.AddActor:
			if m.EntityType == "minecraft:falling_block" {
				previews++
			}
		case *packet.Text:
			return strings.Contains(m.Message, "preview-end")
		}
		return false
	})
	t.Log("Bedrock actors for tree preview", previews)
	if previews == 0 {
		t.Error("missing block display preview")
	}
	b.dig(target)
	b.stand(22, packet.InputFlagSneaking)
	for y := int32(-60); y <= -57; y++ {
		s.block(b, p.BlockPos{0, y, 3}, "air")
	}
	s.checkpoint(b, "timber")
}

func TestTouchstoneBridge(t *testing.T) {
	s := start(t)
	b := join(t, "Builder")
	s.command("setblock 0 -59 0 stone")
	s.tp(b, .5, -58, 1.15, 180, 85)
	s.equip(b, "cobblestone", 12)
	b.stage = "bridge"
	b.stand(5, packet.InputFlagSneaking)
	for z := int32(0); z < 4; z++ {
		b.write(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickBlock, Position: b.pos, BlockPosition: p.BlockPos{0, -59, z}, BlockFace: 3, ClickedPosition: mgl32.Vec3{.5, .5, 1}, HeldItem: b.hand, TriggerType: p.TriggerTypePlayerInput, ClientPrediction: p.ClientPredictionSuccess}})
		b.stand(5, packet.InputFlagSneaking)
		b.held("cobblestone", 11-z)
		s.block(b, p.BlockPos{0, -59, z + 1}, "cobblestone")
		ticks(16, func(i int) {
			b.pos[2] += .0625
			b.write(b.sample(packet.InputFlagSneaking, packet.InputFlagDown))
		})
		b.stand(2, packet.InputFlagSneaking)
	}
	s.at(b)
	s.checkpoint(b, "bridge")
}
