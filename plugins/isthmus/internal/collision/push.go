package collision

import (
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

// PistonContact measures one half-block step against the leading faces of a moving block.
// A grounded player on honey travels sideways with it even without a side collision.
func PistonContact(feet model.Vec3, height float64, ground bool, state uint32, dst, dir model.BlockPos, step int) (push float64, launch bool) {
	if step < 1 || step > 2 {
		return
	}
	player := body(feet, Input{Height: height}.height())
	name := world.Info(state).Name
	var scratch [8]world.Box
	for _, b := range Piston(scratch[:0], state, dst, dir, float64(step)/2) {
		if name == "minecraft:honey_block" && dir.Y == 0 && ground && math.Abs(feet.Y-b[4]) <= .0626 {
			previous := shift(shift(b, 0, -.5*float64(dir.X)), 2, -.5*float64(dir.Z))
			if player[3] > previous[0] && player[0] < previous[3] && player[5] > previous[2] && player[2] < previous[5] {
				push = .5
			}
		}
		if !intersects(player, b, epsilon) {
			continue
		}
		for axis, d := range [3]int32{dir.X, dir.Y, dir.Z} {
			if d == 0 {
				continue
			}
			overlap := b[axis+3] - player[axis]
			if d < 0 {
				overlap = player[axis+3] - b[axis]
			}
			if overlap > 0 && overlap <= .51+epsilon {
				push = max(push, min(.51, overlap+.01))
				launch = name == "minecraft:slime_block"
			}
		}
	}
	return
}
