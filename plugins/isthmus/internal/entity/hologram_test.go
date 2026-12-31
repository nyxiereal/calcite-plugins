package entity

import (
	"math"
	"testing"

	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestHologramAnchors(t *testing.T) {
	s := kind("text_display").NewState(0)
	s.data["TEXT"] = "first\nsecond"
	s.data["TRANSLATION"] = [3]float32{0, 1, 0}
	for _, mount := range []int64{0, 12} {
		shape := s.Hologram(s.Snapshot(Context{}).Metadata, Motion{}, IDs{Runtime: 42, Unique: 42}, 1, mount, 2)
		if shape == nil {
			t.Fatal("missing display")
		}
		if parent, ok := shape.AttachedToEntityID.Value(); !ok || mount == 0 && parent != 42 || mount != 0 && parent != mount {
			t.Fatal(parent)
		}
		pos, _ := shape.Location.Value()
		want := 1.35
		if mount != 0 {
			want += 1.8
		}
		if math.Abs(float64(pos[1])-want) > .0001 {
			t.Fatal(pos)
		}
	}
	s.data["TRANSLATION"] = [3]float32{1, 0, 0}
	s.data["STYLE_FLAGS"] = int32(2)
	s.data["TEXT_OPACITY"] = int32(128)
	fixed := s.Hologram(s.Snapshot(Context{}).Metadata, Motion{Yaw: 90}, IDs{}, 0, 0, 0)
	pos, _ := fixed.Location.Value()
	rgba, _ := fixed.Colour.Value()
	text := fixed.ExtraShapeData.(*p.TextShape)
	if math.Abs(float64(pos[2])-1) > .0001 || rgba.A != 128 || text.DepthTest || !text.UseRotation {
		t.Fatal(pos, rgba, text)
	}
	s.data["SCALE"] = [3]float32{}
	shape := s.Hologram(s.Snapshot(Context{}).Metadata, Motion{}, IDs{}, 0, 0, 0)
	if scale, _ := shape.Scale.Value(); scale != 0 {
		t.Fatal("hidden text visible", scale)
	}
	if wrapDisplay("aa§bxx", 12) != "aa§b\nxx" {
		t.Fatal("line wrap")
	}
	stand := kind("armor_stand").NewState(0)
	stand.data["SHARED_FLAGS"] = int32(32)
	stand.data["CUSTOM_NAME"] = "stacked"
	stand.data["CUSTOM_NAME_VISIBLE"] = true
	posFor := func(flags int32) float32 {
		stand.data["CLIENT_FLAGS"] = flags
		shape := stand.Hologram(stand.Snapshot(Context{}).Metadata, Motion{}, IDs{}, 0, 0, 0)
		if shape.ExtraShapeData.(*p.TextShape).Text != "stacked" {
			t.Fatal(shape)
		}
		pos, _ := shape.Location.Value()
		return pos[1]
	}
	if !(posFor(0) > posFor(1) && posFor(1) > posFor(16)) {
		t.Fatal("stand height")
	}
}
