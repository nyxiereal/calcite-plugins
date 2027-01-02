package session

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

// A phone's connection often pauses for a few ticks. Keep flying on the last input, as Java's own client would.
const driveHold = 20

type driveInput struct {
	inputs         int
	yaw, pitch     float32
	boost, elapsed int32
	dash, cooldown int
	boxes          []world.Box
}

func (a *actors) canDrive(v *actor) bool {
	if v.state.Baby() || v.vehicle != nil || len(v.riders) == 0 || v.riders[0] != a.local {
		return false
	}
	holding := func(item string) bool {
		for _, off := range []bool{false, true} {
			s := a.held(off)
			if s.Count > 0 && items.JavaName(s.ID) == item {
				return true
			}
		}
		return false
	}
	switch v.state.Type.Java {
	case "minecraft:pig":
		return v.state.Saddled && holding("minecraft:carrot_on_a_stick")
	case "minecraft:strider":
		return v.state.Saddled && holding("minecraft:warped_fungus_on_a_stick")
	case "minecraft:happy_ghast":
		return v.equipment != nil && v.equipment[entity.Body].Stack.Count > 0
	case "minecraft:nautilus", "minecraft:zombie_nautilus":
		return v.state.Saddled
	}
	return false
}

func (a *actors) driveMount(v *actor, steer bool) {
	if !a.canDrive(v) || a.dead || a.remountTicks > 0 || v.teleport {
		return
	}
	pos := v.motion.Position
	fluid := a.blockName(cellAt(pos))
	v.ground = supported(pos, v.state.Type.Width, a.block)
	var delta mgl32.Vec3
	drag := mgl32.Vec3{.91, .98, .91}
	if steer {
		delta, drag = a.acceleration(v, fluid)
	} else {
		if v.ground || fluid == "minecraft:lava" {
			drag[0] *= .6
			drag[2] *= .6
		}
		if fluid == "minecraft:water" {
			drag = mgl32.Vec3{.8, .8, .8}
		}
	}
	vel := v.motion.Velocity.Add(delta)
	for i, n := range vel {
		vel[i] = min(2, max(-2, n))
	}
	flying := v.state.Type.Java == "minecraft:happy_ghast"
	lava := v.state.Type.Java == "minecraft:strider" && fluid == "minecraft:lava"
	if lava {
		vel[1] = min(.15, max(0, float32(cellAt(pos).Y)+1-pos[1]))
	}
	if !steer && v.ground && vel.LenSqr() < 1e-6 {
		v.motion.Velocity = mgl32.Vec3{}
		return
	}
	next, ground, boxes := moveMount(v, vel, a.block, flying, a.drive.boxes[:0])
	if cap(boxes) <= 256 {
		a.drive.boxes = boxes[:0]
	}
	if !a.insideBorderPoint(float64(next[0]), float64(next[2])) {
		return
	}
	for i, n := range next.Sub(pos) {
		if math.Abs(float64(n-vel[i])) > .0001 {
			vel[i] = 0
		}
	}
	if !flying && !lava && fluid != "minecraft:water" {
		vel[1] -= .08
	}
	for i := range vel {
		v.motion.Velocity[i] = vel[i] * drag[i]
	}
	v.motion.Position = next
	v.ground = ground
	v.moved = true
	a.dirty[v] = true
	a.pos.Pos = model.Vec3{X: float64(next[0]), Y: float64(next[1]), Z: float64(next[2])}
	a.forward(a.java.MoveVehicle(a.pos.Pos, model.Rotation{Pitch: v.motion.Pitch, Yaw: v.motion.Yaw}, ground))
}

func (a *actors) acceleration(v *actor, fluid string) (mgl32.Vec3, mgl32.Vec3) {
	d := &a.drive
	speed := v.state.Speed
	facing := float32(1)
	name := v.state.Type.Java
	swim := name == "minecraft:nautilus" || name == "minecraft:zombie_nautilus"
	fly := name == "minecraft:happy_ghast"
	if fly {
		facing = .08
	} else if swim {
		facing = .5
	}
	turn := float32(math.Remainder(float64(d.yaw-v.motion.Yaw), 360))
	v.motion.Yaw += turn * facing
	v.motion.HeadYaw = v.motion.Yaw
	v.motion.Pitch = d.pitch * .5
	yaw := float64(v.motion.Yaw) * math.Pi / 180
	sin, cos := float32(math.Sin(yaw)), float32(math.Cos(yaw))
	drag := mgl32.Vec3{.91, .98, .91}
	var x, y, z float32
	if fly || swim {
		input := a.lastInput
		if input.Left {
			x++
		}
		if input.Right {
			x--
		}
		pitch := float64(d.pitch) * math.Pi / 180
		if input.Forward || input.Backward {
			y, z = -float32(math.Sin(pitch)), float32(math.Cos(pitch))
			if input.Backward {
				y *= -.5
				z *= -.5
			}
		}
		if fly {
			if input.Jump {
				y += .5
			}
			speed = v.state.FlyingSpeed
			if speed == 0 {
				speed = .05
			}
			speed *= 3.9 * speed * 5 / 3
			drag[1] = .91
		} else {
			if speed == 0 {
				speed = 1
			}
			if d.cooldown > 0 {
				d.cooldown--
			}
			if d.dash > 0 && d.cooldown == 0 {
				strength := float32(.4) + .4*float32(d.dash)/90
				if d.dash >= 90 {
					strength = 1
				}
				if fluid == "minecraft:water" {
					strength *= 1.2
				} else {
					strength *= .5
				}
				v.motion.Velocity = v.motion.Velocity.Add(viewVector(d.pitch, d.yaw).Mul(speed * strength))
				d.cooldown = 40
			}
			d.dash = 0
			if fluid == "minecraft:water" {
				speed *= .0325
			} else {
				speed *= .02
			}
		}
	} else {
		z = 1
		if name == "minecraft:pig" {
			if speed == 0 {
				speed = .25
			}
			speed *= .225
		} else {
			if speed == 0 {
				speed = .175
			}
			if v.state.Cold() {
				speed *= .35
			} else {
				speed *= .55
			}
		}
		if boost := v.state.BoostTime(); boost != d.boost {
			d.boost = boost
			d.elapsed = 0
		}
		if d.elapsed < d.boost {
			d.elapsed++
			speed *= 1 + 1.15*float32(math.Sin(math.Pi*float64(d.elapsed)/float64(d.boost)))
		}
		if v.ground || fluid == "minecraft:lava" {
			drag[0] *= .6
			drag[2] *= .6
		} else {
			speed *= .1
		}
	}
	if fluid == "minecraft:water" {
		drag = mgl32.Vec3{.8, .8, .8}
	} else if fluid == "minecraft:lava" && fly {
		drag = mgl32.Vec3{.5, .5, .5}
	}
	input := mgl32.Vec3{x*cos - z*sin, y, z*cos + x*sin}
	if fly {
		// Java scales the keys by the small flying speed before it caps their length, so climbing or strafing
		// adds to the forward speed.
		return input.Mul(speed), drag
	}
	return input.Mul(speed / max(1, input.Len())), drag
}
func viewVector(pitch, yaw float32) mgl32.Vec3 {
	p, y := float64(pitch)*math.Pi/180, float64(yaw)*math.Pi/180
	return mgl32.Vec3{float32(-math.Sin(y) * math.Cos(p)), float32(-math.Sin(p)), float32(math.Cos(y) * math.Cos(p))}
}

// Expand the terrain around the player's collision box by the mount's extra width.
func moveMount(v *actor, delta mgl32.Vec3, block blockAt, flying bool, boxes []world.Box) (mgl32.Vec3, bool, []world.Box) {
	pos := v.motion.Position
	for i, n := range pos {
		if !(n >= -3.2e7 && n <= 3.2e7 && delta[i] >= -2 && delta[i] <= 2) {
			return pos, v.ground, boxes
		}
	}
	end := pos.Add(delta)
	half := v.state.Type.Width * .5
	height := v.state.Type.Height
	lo := cellAt(mgl32.Vec3{min(pos[0], end[0]) - half, min(pos[1], end[1]) - 1.5, min(pos[2], end[2]) - half})
	hi := cellAt(mgl32.Vec3{max(pos[0], end[0]) + half, max(pos[1], end[1]) + height + 1, max(pos[2], end[2]) + half})
	pad := float64(half) - .3
	for x := lo.X; x <= hi.X; x++ {
		for z := lo.Z; z <= hi.Z; z++ {
			for y := lo.Y; y <= hi.Y; y++ {
				at := model.BlockPos{X: x, Y: y, Z: z}
				id, ok := block(at)
				if !ok || id == 0 {
					continue
				}
				for _, b := range world.CollisionBoxes(id, at) {
					if len(boxes) >= 2048 {
						return pos, v.ground, boxes
					}
					boxes = append(boxes, world.Box{b[0] + float64(x) - pad, b[1] + float64(y), b[2] + float64(z) - pad, b[3] + float64(x) + pad, b[4] + float64(y), b[5] + float64(z) + pad})
				}
			}
		}
	}
	point := func(v mgl32.Vec3) model.Vec3 { return model.Vec3{X: float64(v[0]), Y: float64(v[1]), Z: float64(v[2])} }
	result := collision.Resolve(point(pos), point(end), collision.Input{Height: float64(height), StepHeight: 1, Fly: flying, Ground: v.ground, Dynamic: boxes}, nil)
	return vector(result.Pos), result.OnGround, boxes
}
