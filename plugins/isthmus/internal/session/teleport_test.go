package session

import (
	"math"
	"testing"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestBedTeleport(t *testing.T) {
	rules := bedrockRules{t: t}
	sent := 0
	m := movement{session: &session{spawned: true, writePacket: func(pk packet.Packet) error { rules.check(pk); sent++; return nil }}}
	for _, tc := range []struct {
		name, part, facing string
		pos                model.Vec3
	}{
		{"red_bed", "foot", "east", model.Vec3{X: 1.5, Y: .6875, Z: .5}},
		{"blue_bed", "head", "west", model.Vec3{X: .5, Y: .6875, Z: .5}},
		{"straw_bed", "foot", "south", model.Vec3{X: .5, Y: .375, Z: 1.5}},
	} {
		id, ok := world.DefaultState("minecraft:" + tc.name)
		if !ok {
			t.Fatal(tc.name)
		}
		m.usedBlock(blockUsed{state: world.WithProperty(world.WithProperty(id, "part", tc.part), "facing", tc.facing)})
		m.pos = java.Position{Pos: tc.pos}
		m.correctPosition(m.pos)
		if m.teleport || sent != 0 {
			t.Fatalf("woke player in %s", tc.name)
		}
	}
	m.correctPosition(m.pos)
	if sent != 1 {
		t.Fatal("suppressed a subsequent teleport")
	}
	m.riding = true
	m.correctPosition(m.pos)
	if sent != 1 || m.teleport {
		t.Fatal("teleported a rider")
	}
	typ, _ := entity.Lookup(161)
	m.local = &actor{state: typ.NewState(0)}
	if err := m.local.state.Apply([]byte{14, byte(entity.OPTIONAL_BLOCK_POS), 1, 0, 0, 0, 0, 0, 0, 0, 0, 255}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.position(&packet.PlayerAuthInput{}); ok {
		t.Fatal("forwarded sleeping movement")
	}
}

func TestTeleportResend(t *testing.T) {
	rules := bedrockRules{t: t}
	var got []packet.Packet
	m := movement{session: testBlocks().session}
	m.spawned = true
	m.writePacket = func(pk packet.Packet) error { rules.check(pk); got = append(got, pk); return nil }
	for _, tc := range []struct {
		name          string
		java, bedrock float64
	}{{"chest", .875, .95}, {"turtle_egg", .4375, .45}} {
		id, _ := world.DefaultState("minecraft:" + tc.name)
		m.terrain.set(model.BlockChange{State: id}, 0)
		m.pos.Pos.Y = tc.java
		m.pos.Velocity.X = 1
		got = nil
		m.correctPosition(m.pos)
		pk := &packet.PlayerAuthInput{InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		for i := range 20 {
			if i == 19 {
				m.teleportAt = time.Now().Add(-time.Second)
			}
			if _, ok := checkedPosition(&m, pk); ok {
				t.Fatal("accepted stale position")
			}
			if i < 19 && len(got) != 2 {
				t.Fatal("early resend")
			}
		}
		if len(got) != 4 || got[3].(*packet.SetActorMotion).Velocity[0] != 1 {
			t.Fatal(got)
		}
		target := got[2].(*packet.MovePlayer).Position
		if math.Abs(float64(target[1])-1.62-tc.bedrock) > .0001 {
			t.Fatalf("%s height %v", tc.name, target)
		}
		pk.Position = target
		pk.Position[0] += .09
		pk.Position[2] += .09
		if v, ok := checkedPosition(&m, pk); !ok || v.Pos.Y != tc.java {
			t.Fatal(v, ok)
		}
	}
}

func TestBedSpawnChat(t *testing.T) {
	d := driveSession(t, nil)
	var texts int
	d.writePacket = func(pk packet.Packet) error {
		d.rules.check(pk)
		if _, ok := pk.(*packet.Text); ok {
			texts++
		}
		return nil
	}
	bed, _ := world.DefaultState("minecraft:red_bed")
	anchor, _ := world.DefaultState("minecraft:respawn_anchor")
	msg := java.Chat{Component: map[string]any{"translate": "block.minecraft.set_spawn"}}
	d.dispatch(blockUsed{state: bed})
	d.dispatch(msg)
	if texts != 0 {
		t.Fatal("duplicated Bedrock's bed message")
	}
	d.dispatch(java.Chat{Text: "Respawn point set"})
	d.dispatch(java.Chat{Component: map[string]any{"translate": "block.minecraft.bed.no_sleep"}})
	d.dispatch(blockUsed{state: anchor})
	d.dispatch(msg)
	if texts != 3 {
		t.Fatal("suppressed a literal, a bed error or an anchor message", texts)
	}
}
