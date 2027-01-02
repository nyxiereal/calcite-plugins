package session

import (
	"math"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
)

func TestHappyGhastSpeed(t *testing.T) {
	var typ entity.Type
	for id := range entity.TypeCount {
		if v, _ := entity.Lookup(id); v.Java == "minecraft:happy_ghast" {
			typ = v
		}
	}
	a := &actors{session: &session{}}
	fly := func(in java.PlayerInput) (along, up, side float64) {
		v := &actor{state: typ.NewState(0)}
		a.lastInput = in
		for range 200 {
			delta, drag := a.acceleration(v, "")
			v.motion.Velocity = v.motion.Velocity.Add(delta)
			along, up, side = float64(v.motion.Velocity[2]), float64(v.motion.Velocity[1]), float64(v.motion.Velocity[0])
			for i := range drag {
				v.motion.Velocity[i] *= drag[i]
			}
		}
		return
	}
	near := func(got, want float64) bool { return math.Abs(got-want) < .002 }
	// HappyGhast.getRiddenInput: 3.9 x 0.05 per key, flown at 0.05 x 5/3 with 0.91 drag.
	full := 3.9 * .05 * .05 * 5 / 3 / .09
	if z, y, _ := fly(java.PlayerInput{Forward: true}); !near(z, full) || !near(y, 0) {
		t.Fatal(z, y, full)
	}
	if z, y, _ := fly(java.PlayerInput{Forward: true, Jump: true}); !near(z, full) || !near(y, full/2) {
		t.Fatal("climbing slows the flight", z, y)
	}
	if z, _, x := fly(java.PlayerInput{Forward: true, Left: true}); !near(z, full) || !near(x, full) {
		t.Fatal("strafing slows the flight", z, x)
	}
}
