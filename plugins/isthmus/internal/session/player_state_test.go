package session

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestBoostOverlap(t *testing.T) {
	var durations []int32
	rules := bedrockRules{t: t}
	s := &session{clientTick: 321, writePacket: func(pk packet.Packet) error {
		rules.check(pk)
		e := pk.(*packet.MovementEffect)
		if e.EntityRuntimeID != self || e.Tick != 321 || e.Type != packet.MovementEffectTypeGlideBoost {
			t.Fatal(e)
		}
		durations = append(durations, e.Duration)
		return nil
	}}
	a := newActors(s)
	first, second := new(actor), new(actor)
	a.boost(first, true)
	a.boost(first, true)
	a.boost(second, true)
	a.boost(first, false)
	a.boost(second, false)
	if len(durations) != 3 || durations[0] != 1000000 || durations[1] != 1000000 || durations[2] != 0 {
		t.Fatal(durations)
	}
}
func TestHealthAttribute(t *testing.T) {
	for _, test := range []struct {
		health, max, want, wantMax float32
		player                     bool
	}{{.5, 23, 1, 24, true}, {0, 18, 0, 18, true}, {1.4, 33, 2, 33, false}, {21, 20, 20, 20, true}} {
		v := healthAttribute(test.health, test.max, test.player)
		if v.Max != test.wantMax || v.Default != v.Max || v.Value != test.want {
			t.Fatal(v)
		}
	}
}
