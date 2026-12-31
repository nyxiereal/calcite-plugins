package model

import (
	"math"
	"math/rand/v2"
	"testing"
)

func TestPaletteEdits(t *testing.T) {
	r := rand.New(rand.NewPCG(123, 456))
	p := Uniform(17)
	var want [SectionBlocks]uint32
	for i := range want {
		want[i] = 17
	}
	check := func() {
		t.Helper()
		for i, v := range want {
			if got := p.At(i); got != v {
				t.Fatalf("at %d: got %d, want %d", i, got, v)
			}
		}
	}
	check()
	for _, limit := range []int{2, 17, 33, 65, 129, 257, 37840, math.MaxInt32} {
		for n := range 2048 {
			i := r.IntN(SectionBlocks)
			id := uint32(r.IntN(limit))
			p.Set(i, id)
			want[i] = id
			if n%257 == 0 {
				check()
			}
		}
		check()
	}
	p.Set(4095, math.MaxUint32)
	want[4095] = math.MaxUint32
	check()
}

func TestPaletteWidths(t *testing.T) {
	var p Palette
	p.Set(7, 0)
	if p.Bytes() != 0 {
		t.Fatal("uniform section allocated storage")
	}
	for i := 1; i <= 256; i++ {
		p.Set(i, uint32(i))
		width, ids, _ := p.Storage()
		if i == 256 && (width != 16 || len(ids) != 0) {
			t.Fatal("did not switch to direct storage")
		}
		for j := 0; j <= i; j++ {
			if p.At(j) != uint32(j) {
				t.Fatalf("edit %d lost cell %d", i, j)
			}
		}
	}
}
