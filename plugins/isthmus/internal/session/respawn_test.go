package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestRespawnAction(t *testing.T) {
	rules := bedrockRules{t: t}
	var got []packet.Packet
	s := session{writePacket: func(pk packet.Packet) error { rules.check(pk); got = append(got, pk); return nil }}
	s.send(&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: []protocol.Attribute{attr("movement", .1, 1024, .1), healthAttribute(18, 20, true)}},
		&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: []protocol.Attribute{healthAttribute(6, 20, true)}},
		&packet.UpdateAttributes{EntityRuntimeID: 9, Attributes: []protocol.Attribute{healthAttribute(9, 20, true)}},
		&packet.SetActorData{EntityRuntimeID: self, EntityMetadata: protocol.EntityMetadata{protocol.EntityDataKeyWidth: float32(.9), protocol.EntityDataKeyHeight: float32(2.7)}},
		&packet.Respawn{EntityRuntimeID: self, State: packet.RespawnStateReadyToSpawn})
	got = nil
	for range 2 {
		s.restorePlayer(&packet.PlayerAction{ActionType: protocol.PlayerActionRespawn})
	}
	if len(got) != 3 || got[0].(*packet.ActorEvent).EventType != packet.ActorEventSpawnAlive || got[2].(*packet.SetActorData).EntityMetadata[protocol.EntityDataKeyHeight] != float32(2.7) {
		t.Fatal(got)
	}
	attrs := got[1].(*packet.UpdateAttributes).Attributes
	if len(attrs) != 2 || attrs[0].Value+attrs[1].Value != 6.1 {
		t.Fatal(attrs)
	}
	s.send(&packet.ChangeDimension{})
	got = nil
	s.receive(&packet.PlayerAction{ActionType: protocol.PlayerActionDimensionChangeDone}, nil)
	if len(got) != 2 || got[0].(*packet.PlayStatus).Status != packet.PlayStatusPlayerSpawn {
		t.Fatal(got)
	}
}

func TestRespawnInPlace(t *testing.T) {
	for _, cached := range []bool{false, true} {
		d := driveSession(t, &java.Client{})
		d.join()
		d.spawn()
		d.handle(java.Death{EntityID: d.joined.EntityID})
		var sent []packet.Packet
		d.writePacket = func(pk packet.Packet) error { d.rules.check(pk); sent = append(sent, pk); return nil }
		d.handle(java.Respawn{Dimension: testDimension})
		pos := java.Position{Pos: model.Vec3{X: .5, Y: 64, Z: .5}}
		if !cached {
			pos.Pos.X += 16
		}
		d.handle(pos)
		if !cached {
			if d.ready {
				t.Fatal("spawned without the destination chunk")
			}
			d.handle(java.Chunk{Column: &model.Column{Pos: chunkOf(pos.Pos), Sections: make([]model.Section, 24)}})
		}
		if d.err != nil || !d.ready || d.dead {
			t.Fatal(d.err, d.ready, d.dead)
		}
		var ready, moved int
		for _, pk := range sent {
			switch p := pk.(type) {
			case *packet.ChangeDimension, *packet.PlayStatus:
				t.Fatalf("unexpected %T", pk)
			case *packet.LevelChunk:
				if cached {
					t.Fatal("resent cached terrain")
				}
			case *packet.Respawn:
				if p.State != packet.RespawnStateReadyToSpawn || p.Position != eyes(pos.Pos) {
					t.Fatal(p)
				}
				ready++
			case *packet.MovePlayer:
				if p.EntityRuntimeID == self {
					if p.Mode != packet.MoveModeReset || ready != 1 {
						t.Fatal(p, ready)
					}
					moved++
				}
			}
		}
		if ready != 1 || moved != 1 {
			t.Fatal(ready, moved)
		}
		sent = nil
		pos.Pos.X++
		d.handle(pos)
		if len(sent) != 1 || sent[0].(*packet.MovePlayer).Mode != packet.MoveModeTeleport {
			t.Fatal("subsequent teleport suppressed", sent)
		}
	}
}
