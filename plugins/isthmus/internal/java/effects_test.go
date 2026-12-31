package java

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"testing"
)

func TestEffects(t *testing.T) {
	s, _ := testSession()
	check := func(id int32, data packet, want Event) { t.Helper(); expectPacket(t, s, id, data, want) }
	check(120, append(packet{2, 1, 0, 0, 0, 8}, make(packet, 24)...), Sound{SoundRef: SoundRef{ID: 1}, Source: 1, EntityID: -1, Pos: model.Vec3{X: 1}})
	check(119, append(packet{0, 1, 'X', 0, 2, 3}, make(packet, 16)...), Sound{SoundRef: SoundRef{ID: -1, Name: "X"}, Source: 2, EntityID: 3})
	check(122, packet{3, 1, 1, 'X'}, StopSound{1, "X"})
	check(48, append(packet{0, 0, 0, 3}, make(packet, 13)...), LevelEvent{ID: 3})
	check(49, append(append(packet{0, 1, 0}, make(packet, 48)...), 1, 0), Particles{Data: []byte{0}, OverrideLimiter: true, Count: 1})
	check(37, append(make(packet, 32), 1, 0, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1), Explosion{Particle: []byte{0}, Sound: &SoundRef{}, BlockParticles: []BlastParticle{{Particle: []byte{0}, Weight: 1}}})
}

func TestEnvironment(t *testing.T) {
	s, _ := testSession()
	check := func(id int32, data packet, want Event) { t.Helper(); expectPacket(t, s, id, data, want) }
	check(11, packet{2, 1}, Difficulty{2, true})
	check(40, packet{4, 0, 0, 0, 0}, Credits{})
	check(40, packet{13, 0, 0, 0, 0}, GameEvent{ID: 13})
	check(41, packet{1, 1, 'r', 1, '0'}, GameRules{map[string]string{"r": "0"}})
	check(73, append(make(packet, 25), 1, 3, 1), LookAt{EntityID: 3, Anchor: 1})
	check(96, packet{3}, Camera{3})
	check(100, append(packet{1, 'x'}, make(packet, 16)...), SpawnPosition{Dimension: "x"})
	check(114, packet{3}, SimulationDistance{3})
	check(131, packet{65, 160, 0, 0, 1}, TickingState{20, true})
	check(132, packet{4}, TickingStep{4})
	check(45, append(make(packet, 32), 1, 2, 3, 4), Border{Action: "initialize", Millis: 1, MaxSize: 2, WarningDistance: 3, WarningTime: 4})
	check(91, make(packet, 16), Border{Action: "center"})
	check(92, append(make(packet, 16), 128, 1), Border{Action: "lerp", Millis: 128})
	check(93, make(packet, 8), Border{Action: "size"})
	check(94, packet{4}, Border{Action: "warning_time", WarningTime: 4})
	check(95, packet{3}, Border{Action: "warning_distance", WarningDistance: 3})
	rgb := uint32(0x10203)
	check(142, packet{0, 0, 1, 'a', 1, 'b', 1, 1, 2, 3, 1, 1, 2, 3}, Waypoint{Name: "a", Style: "b", Color: &rgb, Kind: 1, Pos: model.BlockPos{X: 1, Y: 2, Z: 3}})
}
