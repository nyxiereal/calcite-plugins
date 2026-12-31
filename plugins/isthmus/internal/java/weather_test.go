package java

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"testing"
)

func TestWeatherStrength(t *testing.T) {
	s, _ := testSession()
	expectPacket(t, s, 40, packet{2, 0, 0, 0, 0}, Weather{Raining: true, Rain: 1})
	expectPacket(t, s, 40, packet{7, 63, 0, 0, 0}, Weather{Raining: true, Rain: .5})
	expectPacket(t, s, 40, packet{8, 64, 0, 0, 0}, Weather{Raining: true, Rain: .5, Thunder: 1})
	expectPacket(t, s, 40, packet{1, 0, 0, 0, 0}, Weather{Thunder: 1})
}
func TestLoginRespawnFlag(t *testing.T) {
	for _, screen := range []byte{0, 1} {
		s, _ := testSession()
		s.dimensions = []model.Dimension{{Height: 256}}
		p := packet{0, 0, 0, 1, 0, 0, 8, 6, 6, 0, screen, 0, 0}
		p.str("minecraft:overworld")
		p = append(p, 0, 0, 0, 0, 0, 32, 0, 0)
		requireOK(t, s.handle(51, &reader{b: p}))
		if (<-s.events).(Joined).ImmediateRespawn != (screen == 0) {
			t.Fatal(screen)
		}
	}
}
