package session

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (a *actors) installVehicles() {
	a.installPrompts()
	s := a.session
	on(s, a.passengers)
	on(s, a.steer)
	on(s, func(e java.VehicleMove) {
		if v := a.mount(); v != nil {
			v.motion.Position = vector(e.Pos)
			v.motion.Velocity = [3]float32{}
			v.motion.Yaw = e.Rotation.Yaw
			v.motion.HeadYaw = e.Rotation.Yaw
			v.motion.Pitch = e.Rotation.Pitch
			v.teleport = true
			v.moved = true
			a.dirty[v] = true
			a.vehicleTeleportAt = time.Now()
			a.pos.Pos = e.Pos
		}
	})
	on(s, func(e *packet.Interact) {
		v := a.mount()
		if v == nil || a.dead {
			return
		}
		switch e.ActionType {
		case packet.InteractActionLeaveVehicle:
			if e.TargetEntityRuntimeID != 0 && e.TargetEntityRuntimeID != v.Runtime {
				return
			}
			if a.releaseSneak == 0 && a.dismounts.Allow() {
				a.forward(a.java.Input(java.PlayerInput{Sneak: true}))
				a.releaseSneak = 2
				a.leavingVehicle = true
				a.remountTicks = 40
			}
		case packet.InteractActionOpenInventory:
			if a.uses.Allow() {
				a.forward(a.java.OpenVehicleInventory())
			}
		}
	})
}

func (a *actors) mount() *actor {
	if player := a.all[a.joined.EntityID]; player != nil {
		return player.vehicle
	}
	return nil
}

// steering says whether the player moves this mount. Java's broadcasts about it are then a moment old, and following them
// pulls it back. When Java disagrees, it sends a VehicleMove or a teleport.
func (a *actors) steering(v *actor) bool {
	return v == a.mount() && (v.state.Type.BoatVariant >= 0 || v.state.Type.PowerMount() && v.state.Saddled || a.canDrive(v)) && len(v.riders) > 0 && v.riders[0] == a.local && v.vehicle == nil
}

func (a *actors) dismount(v *actor) {
	if mount := v.vehicle; mount != nil {
		mount.riders = slices.DeleteFunc(mount.riders, func(r *actor) bool { return r == v })
		if v.pendingLink == nil {
			a.send(&packet.SetActorLink{EntityLink: p.EntityLink{RiderEntityUniqueID: v.Unique, RiddenEntityUniqueID: mount.Unique, Type: p.EntityLinkRemove, Immediate: true}})
		}
		v.pendingLink = nil
		v.vehicle = nil
		v.state.SetSeat(nil, false, false)
		v.metadata = true
		a.dirty[v] = true
		if v.Runtime == self {
			a.riding = false
			a.remountTicks = 0
			a.vehicleTeleportAt = time.Time{}
			a.drive = driveInput{}
			a.jumpLock(false)
			mount.state.LocalRider = false
			mount.metadata = true
			a.dirty[mount] = true
			a.jumpTicks = 0
			a.paddles = [2]bool{}
		}
	}
}

func (a *actors) unlink(v *actor) {
	a.dismount(v)
	for len(v.riders) > 0 {
		a.dismount(v.riders[len(v.riders)-1])
	}
}

func (v *actor) rider() entity.Rider {
	return entity.Rider{IDs: v.IDs, Type: v.state.Type, Baby: v.state.Baby(), Sitting: v.state.Sitting()}
}

// Calcite can send the rider list and vehicle corrections before the ground chunk.
func (a *actors) rideActor(id int32) *actor {
	if a.ready {
		return a.ensure(id)
	}
	v := a.all[id]
	if v != nil && (v.state.Type.Bedrock == "minecraft:frame" || v.state.Type.Bedrock == "minecraft:glow_frame") {
		return nil
	}
	return v
}

// Either end of the link may finish spawning first.
func (a *actors) linkIfReady(v *actor) {
	if v.pendingLink != nil && v.visible && !v.metadata && v.vehicle.visible {
		a.send(&packet.SetActorLink{EntityLink: *v.pendingLink})
		v.pendingLink = nil
	}
}

func (a *actors) passengers(e java.Passengers) {
	if len(e.Passengers) > 64 {
		return
	}
	mount := a.rideActor(e.Vehicle)
	if mount == nil {
		return
	}
	next := make([]*actor, 0, len(e.Passengers))
	riders := make([]entity.Rider, 0, len(e.Passengers))
	for _, id := range e.Passengers {
		rider := a.rideActor(id)
		if rider == nil {
			continue
		}
		for ancestor := mount; ancestor != nil; ancestor = ancestor.vehicle {
			if ancestor == rider {
				return
			}
		}
		next = append(next, rider)
		riders = append(riders, rider.rider())
	}
	links, ok := a.ids.Passengers(mount.rider(), riders)
	if !ok {
		return
	}
	for i := len(mount.riders) - 1; i >= 0; i-- {
		if !slices.Contains(next, mount.riders[i]) {
			a.dismount(mount.riders[i])
		}
	}
	for i, r := range next {
		if r.vehicle != mount {
			a.dismount(r)
		}
		r.vehicle = mount
		r.state.SetSeat(&links[i].Seat, mount.state.Type.BoatVariant >= 0, mount.state.Type.Java == "minecraft:happy_ghast")
		if r.Runtime == self {
			a.riding = true
			a.jumpLock(mount.state.LockJump())
			mount.state.LocalRider = true
			mount.metadata = true
			a.dirty[mount] = true
			a.publishActor(mount)
		}
		r.metadata = true
		r.pendingLink = &links[i].Link
		a.dirty[r] = true
		a.publishActor(r)
	}
	mount.riders = next
}

func (a *actors) steer(e blockInput) {
	a.lastInput = e.input
	a.sneaking = e.input.Sneak
	v := a.mount()
	if v == nil || v.vehicle != nil || len(v.riders) == 0 || v.riders[0].Runtime != self {
		return
	}
	name := v.state.Type.Java
	boat := v.state.Type.BoatVariant >= 0
	if boat {
		f := e.p.InputData.Load
		paddles := [2]bool{e.input.Forward || f(packet.InputFlagPaddlingRight), e.input.Forward || f(packet.InputFlagPaddlingLeft)}
		if a.paddles != paddles {
			a.forward(a.java.Paddle(paddles[0], paddles[1]))
			a.paddles = paddles
		}
	}
	if strings.HasSuffix(name, "minecart") {
		return
	}
	switch name {
	case "minecraft:horse", "minecraft:skeleton_horse", "minecraft:zombie_horse", "minecraft:mule", "minecraft:donkey", "minecraft:camel", "minecraft:camel_husk", "minecraft:nautilus", "minecraft:zombie_nautilus":
		if e.input.Jump {
			a.jumpTicks = min(a.jumpTicks+1, 1000)
		} else if a.jumpTicks > 0 {
			power := a.jumpTicks * 10
			if a.jumpTicks >= 10 {
				power = 80 + 20/(a.jumpTicks-9)
			}
			a.drive.dash = power
			a.forward(a.java.StartRidingJump(int32(power)))
			a.jumpTicks = -1
		}
	case "minecraft:pig", "minecraft:strider", "minecraft:happy_ghast":
	default:
		if !boat {
			return
		}
	}
	id, ok := e.p.ClientPredictedVehicle.Value()
	a.drive.inputs = 0
	if !ok {
		a.drive.inputs = driveHold
	}
	a.drive.yaw = e.p.Yaw
	a.drive.pitch = e.p.Pitch
	if !ok || id != v.Unique || !boat && !v.state.Type.PowerMount() && !a.canDrive(v) {
		return
	}
	rotation, ok := e.p.VehicleRotation.Value()
	if !ok || !(math.Abs(float64(rotation[0])) <= 90 && math.Abs(float64(rotation[1])) <= 1e9) {
		return
	}
	// The input position of a predicted mount is its network origin, not the rider's eyes.
	xyz := e.p.Position
	xyz[1] -= v.state.Type.Offset
	if xyz.Sub(v.motion.Position).LenSqr() > 64 {
		if time.Since(a.vehicleTeleportAt) >= time.Second {
			a.vehicleTeleportAt = time.Now()
			v.teleport = true
			v.moved = true
			a.dirty[v] = true
		}
		return
	}
	pos := model.Vec3{X: float64(xyz[0]), Y: float64(xyz[1]), Z: float64(xyz[2])}
	rot := model.Rotation{Pitch: rotation[0], Yaw: rotation[1]}
	if boat {
		rot.Yaw -= 90
	}
	v.ground = xyz[1] <= v.motion.Position[1]+.001 && supported(xyz, v.state.Type.Width, a.block)
	a.forward(a.java.MoveVehicle(pos, rot, v.ground))
	v.motion.Position = xyz
	v.motion.Yaw = rot.Yaw
	v.motion.Pitch = rot.Pitch
	a.pos.Pos = pos
}

func (a *actors) jumpLock(locked bool) {
	if locked == a.jumpLocked || locked && !a.ready {
		return
	}
	a.jumpLocked = locked
	pk := &packet.UpdateClientInputLocks{}
	if locked {
		pk.Locks = packet.ClientInputLockJump
	}
	a.send(pk)
}

func (a *actors) vehicleTick() {
	v := a.mount()
	if v != nil {
		a.jumpLock(v.state.LockJump())
		if a.jumpTicks < 0 {
			a.forward(a.java.StopRidingJump())
			a.jumpTicks = 0
		}
		if a.drive.inputs > 0 {
			a.drive.inputs--
			a.driveMount(v, true)
		} else if v.state.Type.Java != "minecraft:happy_ghast" && (!v.ground || v.motion.Velocity != (mgl32.Vec3{})) {
			a.driveMount(v, false)
		}
		if a.remountTicks > 0 {
			a.remountTicks--
			if a.remountTicks == 0 {
				kind := byte(p.EntityLinkPassenger)
				if len(v.riders) > 0 && v.riders[0] == a.local {
					kind = p.EntityLinkRider
				}
				a.send(&packet.SetActorLink{EntityLink: p.EntityLink{RiderEntityUniqueID: self, RiddenEntityUniqueID: v.Unique, Type: kind, Immediate: true}})
			}
		}
	}
	a.rowTick = !a.rowTick
	if a.rowTick && !a.backlogged() {
		for boat := range a.boats {
			if boat.visible && boat != v && boat.state.Row() {
				left, right := boat.state.RowTimes()
				a.send(&packet.SetActorData{EntityRuntimeID: boat.Runtime, EntityMetadata: p.EntityMetadata{
					p.EntityDataKeyRowTimeLeft:  left,
					p.EntityDataKeyRowTimeRight: right,
				}})
				if boat.sent != nil {
					boat.sent[p.EntityDataKeyRowTimeLeft] = left
					boat.sent[p.EntityDataKeyRowTimeRight] = right
				}
			}
		}
	}
}
