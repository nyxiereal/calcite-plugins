package collision

import (
	"math"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

func TestPistonContact(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pos    model.Vec3
		dir    model.BlockPos
		ground bool
		delta  float64
		launch bool
	}{
		{"honey_block", model.Vec3{X: .5, Y: .9375, Z: .5}, model.BlockPos{X: 1}, true, .5, false},
		{"honey_block", model.Vec3{X: .5, Y: 1, Z: .5}, model.BlockPos{X: -1}, false, 0, false},
		{"slime_block", model.Vec3{X: .5, Y: 1, Z: .5}, model.BlockPos{Y: 1}, true, .51, true},
		{"slime_block", model.Vec3{X: 1.3, Z: .5}, model.BlockPos{X: 1}, true, .51, true},
		{"slime_block", model.Vec3{X: -.3, Z: .5}, model.BlockPos{X: 1}, true, 0, false},
		{"stone", model.Vec3{X: -.4, Z: .5}, model.BlockPos{X: -1}, true, .41, false},
	} {
		id, _ := world.DefaultState("minecraft:" + tc.name)
		got, launch := PistonContact(tc.pos, 1.8, tc.ground, id, tc.dir, tc.dir, 1)
		if math.Abs(got-tc.delta) > 1e-6 || launch != tc.launch {
			t.Fatal(tc, got, launch)
		}
	}
}
