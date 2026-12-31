package session

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestSkinRelist(t *testing.T) {
	for _, listed := range []bool{false, true} {
		rules := bedrockRules{t: t}
		var got []protocol.PlayerListEntry
		id := uuid.New()
		s := &session{writePacket: func(pk packet.Packet) error {
			rules.check(pk)
			got = append(got, pk.(*packet.PlayerList).Entries...)
			return nil
		}}
		p := players{session: s, profiles: map[uuid.UUID]java.PlayerInfo{id: {UUID: id, Name: "Test", Listed: listed}}, ids: map[uuid.UUID]int64{id: 54}, pending: map[uuid.UUID]time.Time{}, looks: map[uuid.UUID]protocol.Skin{}}
		p.changeSkin(wornSkin{id, defaultSkin})
		p.flushSkins(time.Now())
		if len(got) != 0 {
			t.Fatal("skin sent too early")
		}
		p.flushSkins(time.Now().Add(time.Second))
		if len(got) == 0 || got[0].Username != "Test" || got[0].EntityUniqueID != 54 || got[0].UUID != id || got[0].Skin.SkinID != defaultSkin.SkinID || rules.listed[id] != listed {
			t.Fatal("wrong skin or listing state")
		}
		p.changeSkin(wornSkin{id, defaultSkin})
		p.remove(id)
		got = nil
		p.flushSkins(time.Now().Add(time.Second))
		if len(got) != 0 {
			t.Fatal("relisted departed player")
		}
	}
}
func TestRemotePose(t *testing.T) {
	rules := bedrockRules{t: t}
	var got []*packet.MovePlayer
	s := &session{writePacket: func(pk packet.Packet) error { rules.check(pk); got = append(got, pk.(*packet.MovePlayer)); return nil }}
	p := players{session: s, visible: map[int32]*remotePlayer{3: {}}}
	m := java.PlayerMove{EntityID: 3, HeadYaw: 30, Teleport: true}
	m.Rotation.Pitch = 40
	p.move(m)
	if len(got) != 2 || got[0].Mode != packet.MoveModeTeleport || got[1].Mode != packet.MoveModeRotation || got[1].HeadYaw != 30 {
		t.Fatal(got)
	}
	p.pose(java.EntityFlags{EntityID: 3, Pose: 3})
	p.pose(java.EntityFlags{EntityID: 3, Pose: 3, Flags: 16})
	p.pose(java.EntityFlags{EntityID: 3, Pose: 2})
	if len(got) != 5 || got[2].Pitch != 0 || got[3].Pitch != 40 || got[4].Position[1] != 0.2 {
		t.Fatal(got)
	}
}
func TestRemoteMovementBacklog(t *testing.T) {
	rules := bedrockRules{t: t}
	var got []*packet.MovePlayer
	s := &session{writePacket: func(pk packet.Packet) error { rules.check(pk); got = append(got, pk.(*packet.MovePlayer)); return nil }}
	v := &remotePlayer{}
	p := players{session: s, visible: map[int32]*remotePlayer{3: v}, movesPending: true}
	for i := range 500 {
		e := java.PlayerMove{EntityID: 3, Teleport: i == 0}
		e.Pos.X = float64(i)
		v.queueMove(e)
	}
	p.flushMoves()
	p.flushMoves()
	if len(got) != 2 || got[0].Mode != packet.MoveModeTeleport || got[0].Position[0] != 499 || got[1].Mode != packet.MoveModeRotation {
		t.Fatal(got)
	}
}
