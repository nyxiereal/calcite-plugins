package java

import "testing"

func TestRegistries(t *testing.T) {
	s, _ := testSession()
	s.phase = config
	var p packet
	p.str("minecraft:cat_variant")
	p.vi(1)
	p.str("minecraft:tabby")
	p = append(p, 1, 10, 0)
	requireOK(t, s.handle(7, &reader{b: p}))
	if s.registries.Names["minecraft:cat_variant"][0] != "minecraft:tabby" {
		t.Fatal(s.registries.Names)
	}
	p = packet{1}
	p.str("minecraft:block")
	p.vi(1)
	p.str("minecraft:logs")
	p = append(p, 1, 5)
	requireOK(t, s.handle(14, &reader{b: p}))
	before := s.registries.Tags
	s.phase = play
	p[len(p)-1] = 7
	requireOK(t, s.handle(138, &reader{b: p}))
	after := (<-s.events).(Tags).Tags
	if before["minecraft:block"]["minecraft:logs"][0] != 5 || after["minecraft:block"]["minecraft:logs"][0] != 7 {
		t.Fatal("tag snapshot reused")
	}
}

func TestBlockEvents(t *testing.T) {
	s, _ := testSession()
	expectPacket(t, s, 5, packet{128, 1}, BlockAck{128})
	expectPacket(t, s, 6, packet{3, 0, 0, 0, 0, 0, 0, 0, 0, 255}, BlockBreak{EntityID: 3, Stage: -1})
	expectPacket(t, s, 8, packet{0, 0, 0, 0, 0, 0, 0, 0, 3, 4, 7}, BlockEvent{Action: 3, Param: 4, BlockID: 7})
}
