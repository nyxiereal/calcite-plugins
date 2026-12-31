package collision

import (
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

func gather(boxes []world.Box, a, b model.Vec3, h, step float64, in Input, block func(model.BlockPos) (uint32, bool)) ([]world.Box, bool) {
	area := world.Box{min(a.X, b.X) - half, min(a.Y, b.Y) - .126, min(a.Z, b.Z) - half, max(a.X, b.X) + half, max(a.Y, b.Y) + h + step, max(a.Z, b.Z) + half}
	if in.Sneak {
		area[1] = min(area[1], a.Y-step-epsilon)
	}
	for _, box := range in.Dynamic {
		if intersects(area, box, 0) {
			boxes = append(boxes, box)
		}
	}
	if block == nil {
		return boxes, true
	}
	floor := func(d float64) int32 { return int32(math.Floor(d)) }
	missing := false
	// Fences reach half a block above their cell. Piston heads can extend into a neighbour.
	for x := floor(area[0] - .25); x <= floor(area[3]+.25); x++ {
		for z := floor(area[2] - .25); z <= floor(area[5]+.25); z++ {
			for y := floor(area[1] - .5); y <= floor(area[4]+.25); y++ {
				p := model.BlockPos{X: x, Y: y, Z: z}
				id, ok := block(p)
				if !ok {
					missing = true
					continue
				}
				if id == 0 {
					continue
				}
				fy := float64(y)
				shape := world.CollisionBoxes(id, p)
				switch world.Info(id).Name {
				case "minecraft:scaffolding":
					if a.Y <= fy+1-1e-5 || in.Sneak {
						if !world.ScaffoldBottom(id) || a.Y <= fy-1e-5 {
							continue
						}
						shape = []world.Box{{0, 0, 0, 1, .125, 1}}
					}
				case "minecraft:powder_snow":
					if in.FallDistance > 2.5 {
						shape = []world.Box{{0, 0, 0, 1, float64(float32(.9)), 1}}
					} else if in.LeatherBoots && !in.Sneak && a.Y > fy+1-1e-5 {
						shape = []world.Box{{0, 0, 0, 1, 1, 1}}
					}
				}
				for _, box := range shape {
					box = shift(shift(shift(box, 0, float64(x)), 1, fy), 2, float64(z))
					if intersects(area, box, 0) {
						boxes = append(boxes, box)
					}
				}
			}
		}
	}
	return boxes, missing
}

// Boat returns the hull at the server's feet position, including when afloat.
func Boat(p model.Vec3) world.Box {
	return world.Box{p.X - .6875, p.Y, p.Z - .6875, p.X + .6875, p.Y + .5625, p.Z + .6875}
}

// Shulker extends the closed box by the current lid progress in the facing direction.
func Shulker(pos, facing model.BlockPos, progress float64) world.Box {
	x, y, z := float64(pos.X), float64(pos.Y), float64(pos.Z)
	b := world.Box{x, y, z, x + 1, y + 1, z + 1}
	for i, d := range [3]int32{facing.X, facing.Y, facing.Z} {
		delta := float64(d) * .5 * min(1, max(0, progress))
		b[i] += min(0, delta)
		b[i+3] += max(0, delta)
	}
	return b
}

// Piston appends the moving state's boxes. Travel points from source to destination.
func Piston(dst []world.Box, id uint32, destination, travel model.BlockPos, progress float64) []world.Box {
	for _, b := range world.CollisionBoxes(id, destination) {
		for i, s := range [3]int32{destination.X, destination.Y, destination.Z} {
			d := [3]int32{travel.X, travel.Y, travel.Z}[i]
			b = shift(b, i, float64(s)-float64(d)*(1-min(1, max(0, progress))))
		}
		dst = append(dst, b)
	}
	return dst
}
