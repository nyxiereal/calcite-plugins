package session

import (
	"image/color"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

func TestMapPatches(t *testing.T) {
	m := mapCache{images: map[int32]*mapImage{}}
	img := m.get(0)
	apply := func(e java.MapData) { img.apply(e, text.Language{}) }
	apply(java.MapData{Width: 128, Height: 128, Colors: make([]byte, 128*128)})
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
}

func TestFramedMapCache(t *testing.T) {
	m := mapCache{images: map[int32]*mapImage{}}
	var wall [96]mapFrame
	full := java.MapData{Width: 128, Height: 128, Colors: make([]byte, 128*128)}
	full.Colors[10] = 18
	for i := range wall {
		img := m.request(int32(i))
		wall[i].set(img)
		img.apply(full, text.Language{})
	}
	for i := range wall[:48] {
		m.images[int32(i)].packet(int32(i), 0)
	}
	for i := 48; i < len(wall); i++ {
		wall[i].set(nil)
	}
	for i := range int32(mapCacheSize + 100) {
		m.get(i + 100)
	}
	for i := range wall {
		img := m.images[int32(i)]
		if img == nil || !img.received || img.pixels[10] != 18 {
			t.Fatal("lost frame or unsent map", i)
		}
		img.packet(int32(i), 0)
		wall[i].set(nil)
	}
	m.get(2000)
	if m.images[0] != nil {
		t.Fatal("removed frame stayed pinned")
	}
	img := m.request(0)
	for _, update := range []java.MapData{{X: 1, Y: 1, Width: 1, Height: 1, Colors: []byte{34}}, {Icons: []java.MapIcon{{Type: 1}}}, {Width: 128, Height: 128, Colors: []byte{18}}} {
		img.apply(update, text.Language{})
		if img.received || img.packet(0, 0) != nil {
			t.Fatal("sent a map without a complete image")
		}
	}
	img.apply(full, text.Language{})
	if pk := img.packet(0, 0); pk == nil || img.pixels[10] != 18 {
		t.Fatal("missing new base")
	}
}

func TestMapPicturesBeforeMarkers(t *testing.T) {
	var sent []*packet.ClientBoundMapItemData
	s := &session{bed: &bedrock.Player{}, writePacket: func(pk packet.Packet) error {
		sent = append(sent, pk.(*packet.ClientBoundMapItemData))
		return nil
	}}
	m := mapCache{session: s, images: map[int32]*mapImage{}, pictures: rate.NewLimiter(0, 4), markers: rate.NewLimiter(0, 3)}
	full := java.MapData{Width: 128, Height: 128, Colors: make([]byte, 128*128), Icons: []java.MapIcon{{Type: 1}}}
	const seen, wall = 90, 96
	for id := range int32(wall) {
		m.request(id).apply(full, text.Language{})
		if id < seen {
			m.images[id].packet(id, 0)
		}
	}
	// Repeating the same markers costs nothing.
	for id := range int32(seen) {
		m.images[id].apply(java.MapData{Icons: full.Icons}, text.Language{})
		if m.images[id].updated {
			t.Fatal("unchanged markers marked for sending")
		}
		m.images[id].apply(java.MapData{Icons: []java.MapIcon{{Type: 1, X: 5}}}, text.Language{})
	}
	m.flush()
	if len(sent) != 7 {
		t.Fatal(len(sent))
	}
	for i, pk := range sent {
		if pixels, _ := pk.Pixels.Value(); (len(pixels) == 128*128) != (i < 4) || (pk.MapID >= seen) != (i < 4) {
			t.Fatal("marker sent before a missing picture", i, pk.MapID)
		}
	}
}
