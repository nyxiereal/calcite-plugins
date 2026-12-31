package session

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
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

func TestLocalSkinIdentity(t *testing.T) {
	id := uuid.New()
	s := &session{bed: &bedrock.Player{}}
	s.bed.Identity.Verified, s.bed.Identity.XUID = true, 42
	p := players{session: s, ids: map[uuid.UUID]int64{id: self}}
	if wire, xuid := p.listIdentity(id); wire.String() != "1c6c6a09-19ee-3dd9-9b32-2f9e501d740d" || xuid != "42" {
		t.Fatal(wire, xuid)
	}
	s.bed.Identity.Verified = false
	if wire, xuid := p.listIdentity(id); wire != id || xuid != "" {
		t.Fatal("sent a synthetic offline XUID")
	}
}

func TestPersonaJoinPacing(t *testing.T) {
	rules := bedrockRules{t: t}
	seen := map[uuid.UUID]bool{}
	pixels := map[uuid.UUID][]byte{}
	s := &session{bed: &bedrock.Player{}, writePacket: func(pk packet.Packet) error {
		rules.check(pk)
		e := pk.(*packet.PlayerList).Entries[0]
		if e.Skin.PersonaSkin {
			if seen[e.UUID] || &e.Skin.SkinData[0] != &pixels[e.UUID][0] {
				t.Fatal("duplicate or copied persona")
			}
			seen[e.UUID] = true
		}
		return nil
	}}
	p := players{session: s, profiles: map[uuid.UUID]java.PlayerInfo{}, ids: map[uuid.UUID]int64{}, pending: map[uuid.UUID]time.Time{}, looks: map[uuid.UUID]protocol.Skin{}}
	for i := range 50 {
		id := uuid.New()
		owner := &session{bed: &bedrock.Player{}}
		owner.bed.Identity.UUID = id
		look := defaultSkin
		look.PersonaSkin = true
		look.SkinImageWidth, look.SkinImageHeight = 256, 256
		look.SkinData = make([]byte, 256*256*4)
		look.SkinData[0] = byte(i)
		pixels[id] = look.SkinData
		owner.bed.ClientData.Skin = look
		t.Cleanup(owner.joinSkins())
		info := java.PlayerInfo{UUID: id, Name: "Peer", Listed: true}
		p.info(info)
		p.list(info, int64(i+2))
	}
	if len(seen) != 0 || len(rules.listed) != 50 || len(p.pending) != 50 {
		t.Fatal("missing initial entries or unpaced skins")
	}
	for i := range 50 {
		p.flushSkins(time.Now().Add(time.Second))
		if len(seen) != i+1 {
			t.Fatal("expected one appearance per tick", len(seen))
		}
	}
}

func TestSkinResultsUnderPressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache, err := skin.New("")
		if err != nil {
			t.Fatal(err)
		}
		defer cache.Close()
		s := &session{ctx: t.Context(), bed: &bedrock.Player{}, skins: cache, results: make(chan any, 1)}
		p := players{session: s, profiles: map[uuid.UUID]java.PlayerInfo{}, ids: map[uuid.UUID]int64{}, looks: map[uuid.UUID]protocol.Skin{}}
		pending := map[uuid.UUID]bool{}
		for i := range 32 {
			id := uuid.UUID{byte(i + 1)}
			pending[id] = true
			p.info(java.PlayerInfo{UUID: id, Textures: "invalid"})
		}
		synctest.Wait()
		for len(pending) > 0 {
			select {
			case got := <-s.results:
				id := got.(appearance).id
				if !pending[id] {
					t.Fatal("unexpected appearance", id)
				}
				delete(pending, id)
			default:
				t.Fatalf("lost %d completed appearances", len(pending))
			}
		}
		p.info(java.PlayerInfo{UUID: uuid.UUID{60}, Textures: "invalid"})
		p.info(java.PlayerInfo{UUID: uuid.UUID{61}, Textures: "invalid"})
		synctest.Wait()
		// The test context cancels the last blocked sender on return.
	})
}
