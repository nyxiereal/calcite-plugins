package session

import (
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type pistonPush struct{ delta, launch model.Vec3 }

func (m *movingBlocks) push(tick) {
	if len(m.arms) == 0 || m.riding || m.dead || m.joined.GameMode == 3 {
		return
	}
	var distance, velocity [3]float64
	for _, a := range m.arms {
		if a.step < 1 || a.step > 2 {
			continue
		}
		dir := adjacent(model.BlockPos{}, a.travel())
		contact := func(state uint32, dst model.BlockPos) {
			if !inReach(m.pos.Pos, dst, 4) {
				return
			}
			push, launch := collision.PistonContact(m.pos.Pos, float64(m.playerState.height), m.grounded, state, dst, dir, a.step)
			if push == 0 {
				return
			}
			for i, d := range [3]int32{dir.X, dir.Y, dir.Z} {
				if d == 0 {
					continue
				}
				if launch {
					velocity[i] = float64(d)
				}
				if d > 0 {
					distance[i] = max(distance[i], push)
				} else {
					distance[i] = min(distance[i], -push)
				}
			}
		}
		contact(a.head())
		for _, c := range a.blocks {
			contact(c.State, adjacent(c.Pos, a.travel()))
		}
	}
	if distance != [3]float64{} {
		m.dispatch(pistonPush{model.Vec3{X: distance[0], Y: distance[1], Z: distance[2]}, model.Vec3{X: velocity[0], Y: velocity[1], Z: velocity[2]}})
	}
}

func (a *pistonMotion) head() (uint32, model.BlockPos) {
	// Protocol 779's long piston head states, in Java face order.
	id := [6]uint32{2407, 2403, 2387, 2395, 2399, 2391}[a.face]
	dst := a.base
	if a.extending {
		dst = adjacent(dst, a.face)
	}
	return id, dst
}

func (m *movement) pushed(e pistonPush) {
	if m.riding || m.dead || m.joined.GameMode == 3 {
		return
	}
	if m.local != nil {
		if _, asleep := m.local.state.BedPosition(); asleep {
			return
		}
	}
	// Sending both a teleport and a launch in the same tick cancels the launch.
	if e.launch != (model.Vec3{}) {
		m.send(&packet.SetActorMotion{EntityRuntimeID: self, Velocity: vector(e.launch)})
		return
	}
	next := m.pos.Pos
	next.X += e.delta.X
	next.Y += e.delta.Y
	next.Z += e.delta.Z
	// Forced displacement cannot step up or stop at a sneaking player's ledge.
	in := collision.Input{Height: float64(m.playerState.height), Border: m.bounds(time.Now()), Fly: true}
	hit := collision.Resolve(m.pos.Pos, next, in, m.block)
	if hit.Pos == m.pos.Pos || hit.Unloaded {
		return
	}
	m.pos.Pos = hit.Pos
	m.pos.Velocity = model.Vec3{}
	m.grounded = hit.OnGround || e.delta.Y > 0 || m.grounded && e.delta.Y == 0
	m.sendTeleport()
}
