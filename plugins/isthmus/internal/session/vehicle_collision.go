package session

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"math"
)

type blockAt func(model.BlockPos) (uint32, bool)

func cellAt(v mgl32.Vec3) model.BlockPos {
	return model.BlockPos{X: int32(math.Floor(float64(v[0]))), Y: int32(math.Floor(float64(v[1]))), Z: int32(math.Floor(float64(v[2])))}
}

// Bedrock's vertical collision bit describes the passenger, not the vehicle.
func supported(pos mgl32.Vec3, width float32, block blockAt) bool {
	for _, n := range pos {
		if !(n >= -3.2e7 && n <= 3.2e7) {
			return false
		}
	}
	h := min(2, max(.01, width*.5)) - .001
	base := cellAt(pos.Sub(mgl32.Vec3{h, .001, h}))
	end := cellAt(pos.Add(mgl32.Vec3{h, 0, h}))
	for x := base.X; x <= end.X; x++ {
		for z := base.Z; z <= end.Z; z++ {
			for y := base.Y - 1; y <= base.Y; y++ {
				at := model.BlockPos{X: x, Y: y, Z: z}
				id, ok := block(at)
				if !ok || id == 0 {
					continue
				}
				for _, b := range world.CollisionBoxes(id, at) {
					dx, dy, dz := float64(pos[0])-float64(x), float64(pos[1])-float64(y), float64(pos[2])-float64(z)
					if math.Abs(dy-b[4]) <= .002 && dx+float64(h) > b[0] && dx-float64(h) < b[3] && dz+float64(h) > b[2] && dz-float64(h) < b[5] {
						return true
					}
				}
			}
		}
	}
	return false
}
