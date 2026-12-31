package java

import (
	"testing"
)

func TestBiomeRegistry(t *testing.T) {
	s, _ := testSession()
	s.phase = config
	var p packet
	p.str("minecraft:worldgen/biome")
	p.vi(2)
	p.str("minecraft:plains")
	p = append(p, 0)
	p.str("test:lake")
	p = append(p, 1, 10, 5)
	p = append(p, "\x00\x0btemperature"...)
	p.float(.75)
	p = append(p, "\x05\x00\x08downfall"...)
	p.float(.5)
	p = append(p, "\x01\x00\x11has_precipitation\x01\x0a\x00\x07effects\x08\x00\x0bwater_color\x00\x07#123456\x00\x00"...)
	requireOK(t, s.handle(7, &reader{b: p}))
	climate := s.registries.Climates[1]
	if len(s.registries.Climates) != 1 || climate.Temperature != .75 || climate.Downfall != .5 || !climate.Rain || uint32(climate.Water) != 0xff123456 {
		t.Fatal(climate)
	}
}
