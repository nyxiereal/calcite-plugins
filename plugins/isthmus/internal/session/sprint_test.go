package session

import (
	"reflect"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestSprintEcho(t *testing.T) {
	a := &actors{session: &session{}}
	v := &actor{}
	meta := func(sprint, fire bool) p.EntityMetadata {
		m := p.NewEntityMetadata()
		if sprint {
			m.SetFlag(p.EntityDataKeyFlags, p.EntityDataFlagSprinting)
		}
		if fire {
			m.SetFlag(p.EntityDataKeyFlags, p.EntityDataFlagOnFire)
		}
		return m
	}
	a.ownFlags(v, meta(false, false))
	a.sprinting = true
	if a.ownFlags(v, meta(true, false)) {
		t.Fatal("sent Java's confirmation of a sprint")
	}
	if a.ownFlags(v, meta(false, false)) {
		t.Fatal("sent a stop that the client did not ask for")
	}
	m := meta(false, true)
	if !a.ownFlags(v, m) || !m.Flag(p.EntityDataKeyFlags, p.EntityDataFlagSprinting) {
		t.Fatal("catching fire stops the sprint")
	}
}

func TestSprintSpeed(t *testing.T) {
	s := &session{handlers: make(map[reflect.Type][]func(any))}
	var sent []float32
	s.writePacket = func(pk packet.Packet) error {
		if u, ok := pk.(*packet.UpdateAttributes); ok {
			sent = append(sent, u.Attributes[0].Value)
		}
		return nil
	}
	a := &actors{session: s}
	a.local = &actor{walkSpeed: .1}
	a.local.Runtime = self
	s.sprinting = true
	a.sprintChanged(sprintChanged{})
	if len(sent) != 0 {
		t.Fatal("normal speed needs no update")
	}
	a.local.walkSpeed = .14
	a.sprintChanged(sprintChanged{})
	s.sprinting = false
	a.sprintChanged(sprintChanged{})
	if len(sent) != 2 || sent[0] < .1819 || sent[0] > .1821 || sent[1] != .14 {
		t.Fatal(sent)
	}
	mods := []java.Modifier{{ID: "minecraft:effect.speed", Operation: 2, Amount: .4}}
	if v := walkingSpeed(java.Attribute{ID: attributeID(t, "minecraft:movement_speed"), Base: .1, Modifiers: mods}, mods, 9); v < .1399 || v > .1401 {
		t.Fatal(v)
	}
}

func attributeID(t *testing.T, name string) int32 {
	t.Helper()
	for id := range int32(64) {
		if n, _, ok := entity.AttributeValue(id, 1, nil); ok && n == name {
			return id
		}
	}
	t.Fatal(name)
	return 0
}
