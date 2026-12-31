package session

import (
	"reflect"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestPistonPlayer(t *testing.T) {
	s := testBlocks().session
	s.handlers = make(map[reflect.Type][]func(any))
	rules := bedrockRules{t: t}
	var sent []packet.Packet
	s.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
	m := movement{session: s}
	on(s, m.pushed)
	moving := movingBlocks{session: s, arms: make(map[model.BlockPos]*pistonMotion)}
	base := model.BlockPos{X: 3, Y: 3, Z: 3}
	slime, _ := world.DefaultState("minecraft:slime_block")
	a := &pistonMotion{base: base, face: 1, step: 1, extending: true, blocks: []model.BlockChange{{Pos: adjacent(base, 1), State: slime}}}
	moving.arms[base] = a
	s.pos.Pos = model.Vec3{X: 3.5, Y: 5, Z: 3.5}
	s.grounded = true
	moving.push(tick{})
	if len(sent) != 1 || sent[0].(*packet.SetActorMotion).Velocity[1] != 1 {
		t.Fatal(sent)
	}
	s.riding = true
	moving.push(tick{})
	if len(sent) != 1 {
		t.Fatal("moved rider")
	}
	s.riding = false
	a.face = 5
	honey, _ := world.DefaultState("minecraft:honey_block")
	a.blocks[0] = model.BlockChange{Pos: adjacent(base, 5), State: honey}
	s.pos.Pos = model.Vec3{X: 4.5, Y: 3.9375, Z: 3.5}
	moving.push(tick{})
	if len(sent) != 2 || sent[1].(*packet.MovePlayer).Position[0] != 5 {
		t.Fatal(sent, s.pos)
	}
	a.step = 2
	moving.push(tick{})
	if len(sent) != 3 || sent[2].(*packet.MovePlayer).Position[0] != 5.5 {
		t.Fatal(sent, s.pos)
	}
}
