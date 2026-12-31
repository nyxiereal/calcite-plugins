package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestSleep(t *testing.T) {
	s := start(t)
	b := join(t, "Sleeper")
	join(t, "Awake")
	for _, line := range []string{"difficulty peaceful", "time set midnight", "setblock 1 -60 0 red_bed[facing=east,part=foot] strict", "setblock 2 -60 0 red_bed[facing=east,part=head] strict", "tp .Sleeper 0.5 -60 0.5"} {
		s.command(line)
	}
	pos := until(b, func(m *packet.MovePlayer) bool {
		return m.EntityRuntimeID == 1 && m.Position[0] == .5 && m.Position[2] == .5
	}).Position
	in := input(pos, 1)
	in.InputData.Set(packet.InputFlagHandledTeleport)
	b.write(in)
	for i := range 5 {
		<-time.After(50 * time.Millisecond)
		b.write(input(pos, uint64(i+2)))
	}
	b.write(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickBlock, Position: pos, BlockPosition: p.BlockPos{1, -60, 0}, BlockFace: 1, ClickedPosition: mgl32.Vec3{.5, .5625, .5}, TriggerType: p.TriggerTypePlayerInput, ClientPrediction: p.ClientPredictionSuccess}})
	until(b, func(pk packet.Packet) bool {
		switch v := pk.(type) {
		case *packet.Text:
			if strings.Contains(v.Message, "Respawn point set") || strings.Contains(v.Message, "tile.bed.respawnSet") {
				t.Fatal("server duplicated the client bed message")
			}
		case *packet.MovePlayer:
			if v.EntityRuntimeID == 1 {
				t.Fatalf("forwarded bed move %v", v.Position)
			}
		case *packet.SetActorData:
			if v.EntityRuntimeID == 1 && v.EntityMetadata[p.EntityDataKeyPlayerFlags] == byte(2) {
				if v.EntityMetadata[p.EntityDataKeyBedPosition] != (p.BlockPos{2, -60, 0}) {
					t.Fatal(v.EntityMetadata)
				}
				return true
			}
		}
		return false
	})
	b.write(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: p.PlayerActionStopSleeping})
	until(b, func(v *packet.SetActorData) bool {
		return v.EntityRuntimeID == 1 && v.EntityMetadata[p.EntityDataKeyPlayerFlags] == byte(0)
	})
}
