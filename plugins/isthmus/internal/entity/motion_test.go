package entity

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func TestMotion(t *testing.T) {
	for _, tc := range []struct {
		name  string
		y, vy float32
	}{
		{"arrow", 1, .94}, {"snowball", 1, .96}, {"experience_bottle", 1, .92}, {"splash_potion", 1, .94}, {"item", .96, .9408}, {"experience_orb", .97, .9506}, {"firework_rocket", 1.04, 1.04}, {"fishing_bobber", .97, .8924},
	} {
		s := kind(tc.name).NewState(0)
		m := Motion{Velocity: mgl32.Vec3{1, 1, 0}}
		if !s.Type.PredictMotion() || !s.StepMotion(&m, false, false, .6) || math.Abs(float64(m.Position[1]-tc.y)) > .0001 || math.Abs(float64(m.Velocity[1]-tc.vy)) > .0001 {
			t.Error(tc, m)
		}
		if tc.name == "arrow" && (m.Yaw != 90 || m.Pitch != 45) {
			t.Fatal(m)
		}
	}
	for _, tc := range []struct {
		name, key string
		value     any
	}{{"arrow", "IN_GROUND", true}, {"firework_rocket", "ATTACHED_TO_TARGET", int32(2)}, {"fishing_bobber", "HOOKED_ENTITY", int32(2)}} {
		s := kind(tc.name).NewState(0)
		s.data[tc.key] = tc.value
		if s.StepMotion(&Motion{Velocity: mgl32.Vec3{1, 2, 3}}, false, false, .6) {
			t.Fatal(tc.name)
		}
	}
}
