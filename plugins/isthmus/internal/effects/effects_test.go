package effects

import (
	"bytes"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestSounds(t *testing.T) {
	if SoundCount != 2049 {
		t.Fatal(SoundCount)
	}
	skipped := 0
	for id := range SoundCount {
		s, ok := LookupSound(id, "")
		inline, found := LookupSound(-1, s.Java)
		if !ok || !found || inline != s {
			t.Fatal(id, s)
		}
		pk := s.Play(mgl32.Vec3{}, 1, 1)
		if pk == nil {
			skipped++
			continue
		}
		pk.Marshal(p.NewWriter(new(bytes.Buffer), 0))
	}
	if skipped != 5 {
		t.Fatal(skipped)
	}
	if _, ok := LookupSound(0, "mod:other"); ok {
		t.Error("unknown inline sound")
	}
	if _, ok := LookupSound(-1, ""); ok {
		t.Error("negative sound ID")
	}
}
func options(id int32) []byte {
	size := map[string]int{
		"block": 1, "block_marker": 1, "geyser": 4, "geyser_base": 8, "geyser_poof": 8, "geyser_plume": 4,
		"dragon_breath": 4, "dust": 8, "dust_color_transition": 12, "effect": 8, "entity_effect": 4,
		"falling_dust": 1, "tinted_leaves": 4, "sculk_charge": 4, "flash": 4, "instant_effect": 8, "item": 1,
		"vibration": 10, "trail": 29, "current_down": 4, "bubble_column_up": 4, "shriek": 1, "dust_pillar": 1, "block_crumble": 1,
	}
	return append([]byte{byte(id)}, make([]byte, size[particles[id].name])...)
}

var testContext = Context{Block: func(v uint32) uint32 { return v + 7 }, Item: func(items.Stack) p.ItemStack { return p.ItemStack{ItemType: p.ItemType{NetworkID: 4}} }}

func TestParticles(t *testing.T) {
	if ParticleCount != 128 {
		t.Fatal(ParticleCount)
	}
	for i := range ParticleCount {
		b := options(i)
		fx, n, err := DecodeParticle(append(b, 255))
		if err != nil || n != len(b) || fx.ID != i {
			t.Fatalf("%d: %v %d", i, err, n)
		}
		for j := range b {
			if _, _, err := DecodeParticle(b[:j]); err == nil {
				t.Fatalf("%d accepted %d", i, j)
			}
		}
		pk := testContext.Particle(fx, mgl32.Vec3{1, 2, 3})
		if pk == nil {
			t.Fatal(i, fx.Name())
		}
		pk.Marshal(p.NewWriter(new(bytes.Buffer), 0))
	}
}
func TestLevel(t *testing.T) {
	pos := mgl32.Vec3{1, 2, 3}
	if pk := testContext.Level(2001, 41, pos, false)[0].(*packet.LevelEvent); pk.EventData != 48 {
		t.Fatal(pk)
	}
	if pk := BlockEvent("minecraft:note_block", p.BlockPos{}, 0, 0, 15).(*packet.BlockEvent); pk.EventData != 15 {
		t.Fatal(pk)
	}
	if pk := BlockEvent("chest", p.BlockPos{}, 1, 5, 0).(*packet.BlockEvent); pk.EventData != 1 {
		t.Fatal(pk)
	}
	s, _ := LookupSound(0, "entity.generic.explode")
	if len(testContext.Explosion(pos, 4, Particle{ID: 29}, s)) != 3 || s.Play(pos, float32(math.NaN()), 1) != nil {
		t.Error("explosion or sound")
	}
}
func FuzzParticle(f *testing.F) {
	for id := range ParticleCount {
		f.Add(options(id))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		fx, n, err := DecodeParticle(b)
		if err != nil {
			return
		}
		if n < 1 || n > len(b) {
			t.Fatal(n)
		}
		if pk := testContext.Particle(fx, mgl32.Vec3{}); pk != nil {
			pk.Marshal(p.NewWriter(new(bytes.Buffer), 0))
		}
	})
}
