package session

import (
	"math"
	"math/rand/v2"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type prediction struct {
	ticks            int
	water, retrieved bool
	hover            float32
}

func (a *actors) installFishing() {
	retrieve := func(hand byte) {
		if a.hook == nil || hand > 1 || items.JavaName(a.held(hand == 1).ID) != "minecraft:fishing_rod" {
			return
		}
		a.predictions[a.hook].retrieved = true
	}
	on(a.session, func(pk *packet.InventoryTransaction) {
		if u, ok := pk.TransactionData.(*p.UseItemTransactionData); ok && u != nil && u.ActionType == p.UseItemActionClickAir {
			retrieve(u.Hand)
		}
	})
	on(a.session, func(e blockInput) {
		if u, ok := e.p.ItemInteractionData.Value(); ok && u.ActionType == p.UseItemActionClickAir {
			retrieve(u.Hand)
		} else if e.p.InputData.Load(packet.InputFlagStartUsingItem) {
			retrieve(0)
		}
	})
}

func (a *actors) blockName(at model.BlockPos) string {
	id, ok := a.block(at)
	if !ok || id == 0 {
		return ""
	}
	return world.Info(id).Name
}

func (a *actors) predict() {
	for v, q := range a.predictions {
		if !v.visible || v.vehicle != nil || q.retrieved {
			continue
		}
		bobber := v.state.Type.Java == "minecraft:fishing_bobber"
		// Avoid extrapolating stale velocity indefinitely after tracking stops.
		if !bobber && (v.moved || q.ticks >= 60) {
			continue
		}
		pos := v.motion.Position
		at := cellAt(pos)
		water := a.blockName(at) == "minecraft:water"
		if bobber {
			a.hookWater(v, q, at, water)
			if q.hover != 0 || v.moved || q.ticks >= 60 {
				continue
			}
		}
		q.ticks++
		drag := float32(.6)
		if v.ground {
			at.Y--
			switch a.blockName(at) {
			case "minecraft:ice", "minecraft:frosted_ice", "minecraft:packed_ice":
				drag = .98
			case "minecraft:blue_ice":
				drag = .989
			case "minecraft:slime_block":
				drag = .8
			}
		}
		if !v.state.StepMotion(&v.motion, v.ground, water, drag) {
			continue
		}
		switch v.state.Type.Java {
		case "minecraft:item", "minecraft:experience_orb", "minecraft:falling_block", "minecraft:fishing_bobber":
			if v.motion.Position[1] < pos[1] {
				if y, hit := landing(pos, v.motion.Position, a.block); hit {
					v.motion.Position[1] = y
					v.motion.Velocity[1] = 0
					v.ground = true
				}
			}
		}
		v.moved = true
		a.dirty[v] = true
	}
}

func landing(from, to mgl32.Vec3, block blockAt) (float32, bool) {
	at := cellAt(to)
	limit := min(at.Y+8, cellAt(from).Y)
	for y := limit; y >= at.Y-1; y-- {
		atBlock := model.BlockPos{X: at.X, Y: y, Z: at.Z}
		id, ok := block(atBlock)
		if !ok || id == 0 {
			continue
		}
		var top float32
		hit := false
		for _, b := range world.CollisionBoxes(id, atBlock) {
			x, z := float64(to[0])-float64(at.X), float64(to[2])-float64(at.Z)
			h := float32(y) + float32(b[4])
			if x >= b[0] && x <= b[3] && z >= b[2] && z <= b[5] && h >= to[1] && h <= from[1] && (!hit || h > top) {
				top, hit = h, true
			}
		}
		if hit {
			return top, true
		}
	}
	return 0, false
}

func (a *actors) hookWater(v *actor, q *prediction, at model.BlockPos, water bool) {
	if water && !q.water && !v.state.Silent() {
		d := v.motion.Velocity
		vol := min(1, .2*math.Sqrt(float64(.2*(d[0]*d[0]+d[2]*d[2])+d[1]*d[1])))
		a.send(&packet.PlaySound{SoundName: "random.splash", Position: v.motion.Position, Volume: float32(vol), Pitch: 1 + .3*rand.Float32()})
	}
	q.water = water
	height := float32(0)
	for y := at.Y + 1; y >= at.Y-1; y-- {
		for x := at.X - 1; x <= at.X+1; x++ {
			for z := at.Z - 1; z <= at.Z+1; z++ {
				if a.blockName(model.BlockPos{X: x, Y: y, Z: z}) == "minecraft:lava" {
					height = max(height, float32(y)+1.3-v.motion.Position[1])
				}
			}
		}
	}
	if q.hover != height {
		q.hover = height
		v.metadata = true
		a.dirty[v] = true
	}
}

func (a *actors) hookSnapshot(v *actor, snap *entity.Snapshot) {
	q := a.predictions[v]
	if q == nil {
		return
	}
	at := cellAt(v.motion.Position)
	a.hookWater(v, q, at, a.blockName(at) == "minecraft:water")
	snap.Metadata[p.EntityDataKeyHeight] = float32(128)
	if q.hover > 0 {
		snap.Metadata.UnsetFlag(p.EntityDataKeyFlags, p.EntityDataFlagHasGravity)
		snap.Translation[1] += q.hover
		v.motion.Velocity = mgl32.Vec3{}
	}
}
