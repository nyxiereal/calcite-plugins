package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestDimensionPlaceholders(t *testing.T) {
	var sent []packet.Packet
	rules := bedrockRules{t: t}
	s := session{started: true, spawned: true, writePacket: func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }}
	s.pos.Pos = model.Vec3{X: -160, Z: 224}
	s.enterWorld()
	for _, want := range []int32{1, 0} {
		if change := sent[0].(*packet.ChangeDimension); change.Dimension != want {
			t.Fatal(change)
		}
		if !sent[1].(*packet.StopSound).StopAll {
			t.Fatal("portal sound")
		}
		seen := map[protocol.ChunkPos]bool{}
		for _, pk := range sent[2:51] {
			col := pk.(*packet.LevelChunk)
			p := col.Position
			if col.Dimension != want || col.SubChunkCount != [3]uint32{24, 8, 16}[want] || seen[p] || p[0] < -13 || p[0] > -7 || p[1] < 11 || p[1] > 17 {
				t.Fatal("invalid placeholder", col)
			}
			seen[p] = true
		}
		if ack := sent[51].(*packet.PlayerAction); ack.EntityRuntimeID != self || ack.ActionType != protocol.PlayerActionDimensionChangeDone {
			t.Fatal(ack)
		}
		sent = sent[52:]
	}
	if _, ok := sent[1].(*packet.NetworkChunkPublisherUpdate); !ok || s.ready {
		t.Fatal("spawned before real terrain")
	}
}
