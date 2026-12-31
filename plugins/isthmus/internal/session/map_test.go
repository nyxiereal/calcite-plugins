package session

import (
	"image/color"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
)

func TestMapPatches(t *testing.T) {
	m := mapCache{images: map[int32]*mapImage{}}
	img := m.get(0)
	apply := func(e java.MapData) { img.apply(e, text.Language{}) }
	apply(java.MapData{X: 1, Y: 1, Width: 1, Height: 1, Colors: []byte{18}, Icons: []java.MapIcon{{Type: 1, X: -1}, {Type: 90}}})
	if img.wanted {
		t.Fatal("unrequested map")
	}
	m.request(0)
	pk := img.packet(0, 0)
	pixels, _ := pk.Pixels.Value()
	icons, _ := pk.Decorations.Value()
	if len(pixels) != 16384 || pixels[129] != (color.RGBA{B: 255, A: 255}) || pixels[0].A != 0 || len(icons) != 1 || icons[0].X != 255 {
		t.Fatal("map image or icon")
	}
	apply(java.MapData{X: 0, Y: 1, Width: 1, Height: 1, Colors: []byte{0}})
	apply(java.MapData{X: 2, Y: 1, Width: 1, Height: 1, Colors: []byte{34}, Icons: []java.MapIcon{}})
	pk = img.packet(0, 0)
	pixels, _ = pk.Pixels.Value()
	icons, _ = pk.Decorations.Value()
	if len(pixels) != 3 || pixels[1].B != 255 || pixels[2].R != 255 || len(icons) != 0 || img.updated {
		t.Fatal("patch or icon clear")
	}
	for i := range int32(70) {
		m.get(i)
	}
	if len(m.images) != 32 {
		t.Fatal(len(m.images))
	}
}
