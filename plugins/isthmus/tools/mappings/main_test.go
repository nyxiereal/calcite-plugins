package main

import "testing"

func TestPaletteKey(t *testing.T) {
	a := key("block", map[string]any{"age": int32(1), "lit": byte(0)})
	if a != key("block", map[string]any{"lit": byte(0), "age": int32(1)}) || a == key("block", map[string]any{"age": byte(1), "lit": byte(0)}) {
		t.Fatal("palette keys must preserve NBT types and ignore property order")
	}
	if key("air", nil) != key("air", map[string]any{}) {
		t.Fatal("empty state differs from omitted state")
	}
}

func TestFlags(t *testing.T) {
	for _, test := range []struct {
		name               string
		solid, waterlogged bool
		want               byte
	}{
		{"air", false, false, 0}, {"water", false, false, 1}, {"stone", true, false, 2},
		{"kelp", false, false, 5}, {"oak_sign", false, true, 5}, {"oak_slab", true, true, 6},
	} {
		s := javaState{Name: "minecraft:" + test.name}
		if test.waterlogged {
			s.Properties = map[string]string{"waterlogged": "true"}
		}
		if got := flags(s, test.solid); got != test.want {
			t.Errorf("%s flags %d, want %d", test.name, got, test.want)
		}
	}
}
