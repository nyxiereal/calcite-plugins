package session

import (
	"reflect"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func environmentTest(t *testing.T) (*session, *[]packet.Packet) {
	t.Helper()
	var sent []packet.Packet
	rules := bedrockRules{t: t}
	s := &session{handlers: make(map[reflect.Type][]func(any)), writePacket: func(pk packet.Packet) error {
		rules.check(pk)
		sent = append(sent, pk)
		return nil
	}}
	installEnvironment(s)
	return s, &sent
}

func TestWorldWeather(t *testing.T) {
	s, sent := environmentTest(t)
	s.dispatch(java.Weather{Thunder: 1})
	s.dispatch(java.Weather{Rain: .5, Thunder: 1})
	s.dispatch(java.Weather{Rain: .5, Thunder: 1})
	s.dispatch(worldReset{})
	if len(*sent) != 4 {
		t.Fatal(*sent)
	}
	for i, id := range []int32{packet.LevelEventStartRaining, packet.LevelEventStartThunderstorm, packet.LevelEventStopRaining, packet.LevelEventStopThunderstorm} {
		pk := (*sent)[i].(*packet.LevelEvent)
		if pk.EventType != id || pk.EventData != []int32{32767, 65535, 0, 0}[i] {
			t.Fatal(pk)
		}
	}
}
func TestMoonAndTickRate(t *testing.T) {
	s, sent := environmentTest(t)
	s.dispatch(java.Time{Clocks: []java.Clock{{Ticks: moonCycle - 1, Rate: 1}}})
	s.dispatch(java.TickingState{Rate: 40})
	s.dispatch(tick{})
	s.dispatch(java.TickingState{Rate: 20, Frozen: true})
	s.dispatch(tick{})
	s.dispatch(java.TickingStep{Steps: 1})
	s.dispatch(tick{})
	s.dispatch(tick{})
	s.dispatch(java.TickingState{Rate: 20})
	var times []int32
	var rules []any
	for _, pk := range *sent {
		switch p := pk.(type) {
		case *packet.SetTime:
			times = append(times, p.Time)
		case *packet.GameRulesChanged:
			rules = append(rules, p.GameRules[0].Value)
		}
	}
	if !reflect.DeepEqual(times, []int32{moonCycle - 1, 1, 2}) || !reflect.DeepEqual(rules, []any{false, true}) {
		t.Fatal(times, rules)
	}
}
func TestImmediateRespawn(t *testing.T) {
	s, sent := environmentTest(t)
	s.joined.ImmediateRespawn = true
	s.dispatch(worldStarted{})
	s.dispatch(java.GameEvent{ID: 11})
	s.dispatch(worldStarted{})
	for i, want := range []bool{true, false, false} {
		rule := (*sent)[i].(*packet.GameRulesChanged).GameRules[0]
		if rule.Name != "doimmediaterespawn" || rule.Value != want {
			t.Fatal(rule)
		}
	}
}
