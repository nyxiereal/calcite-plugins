package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestBorderWalls(t *testing.T) {
	rules := bedrockRules{t: t}
	var packets []packet.Packet
	v := borderView{session: &session{writePacket: func(pk packet.Packet) error { rules.check(pk); packets = append(packets, pk); return nil }}}
	v.terrain.netherFog = true
	v.update(java.Border{Action: "warning_distance", WarningDistance: 5})
	b := &collision.Border{MinX: -20, MaxX: 20, MinZ: -20, MaxZ: 20}
	v.pos.Pos = model.Vec3{X: 18, Y: 64, Z: -17}
	v.show(b, false)
	v.show(b, false)
	if len(packets) != 3 || len(packets[0].(*packet.PlayerFog).Stack) != 2 {
		t.Fatal(packets)
	}
	x, z := packets[1].(*packet.AddActor), packets[2].(*packet.AddActor)
	if x.Position[0] != 25 || z.Position[2] != -25 || !x.EntityMetadata.Flag(p.EntityDataKeyFlagsTwo, p.EntityDataFlagCollidable-64) {
		t.Fatal(x, z)
	}
	v.pos.Pos.Z++
	v.show(b, false)
	if len(packets) != 4 || packets[3].(*packet.MoveActorAbsolute).EntityRuntimeID != x.EntityRuntimeID {
		t.Fatal(packets)
	}
	v.show(b, true)
	v.pos.Pos.X = 21
	v.show(b, false)
	if len(packets) != 6 || packets[4].(*packet.RemoveActor).EntityUniqueID != x.EntityUniqueID {
		t.Fatal(packets)
	}
	v.show(nil, false)
	if stack := packets[6].(*packet.PlayerFog).Stack; len(stack) != 1 || stack[0] != "minecraft:fog_hell" {
		t.Fatal(stack)
	}
}
