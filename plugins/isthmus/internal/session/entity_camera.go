package session

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type spectatorView struct {
	target    *actor
	mode      int
	sent      bool
	lastPos   mgl32.Vec3
	lastPitch float32
	lastYaw   float32
}

const spectatorPreset = 6

func (a *actors) installCamera() {
	var sent bool
	on(a.session, func(spawned) {
		if !sent {
			a.send(&packet.CameraPresets{Presets: []p.CameraPreset{
				{Name: "minecraft:first_person"}, {Name: "minecraft:free"}, {Name: "minecraft:third_person"}, {Name: "minecraft:third_person_front"},
				{Name: "minecraft:follow_orbit"}, {Name: "minecraft:fixed_boom"}, {Name: "isthmus:spectator", Parent: "minecraft:free"},
			}})
			sent = true
		}
	})
	on(a.session, func(e java.Camera) {
		target := a.all[e.EntityID]
		if target == a.local || target != nil && target.frame != nil {
			target = nil
		}
		a.watch(target)
	})
	on(a.session, func(e blockInput) {
		if a.camera.target != nil && e.p.InputData.Load(packet.InputFlagJumpPressedRaw) {
			a.camera.mode = (a.camera.mode + 1) % 3
			a.refreshVisibility(a.camera.target)
		}
	})
	on(a.session, func(worldReset) { a.watch(nil) })
}

func (a *actors) refreshVisibility(v *actor) {
	if v != nil && a.all[v.Java] == v {
		v.metadata = true
		a.dirty[v] = true
	}
}

func (a *actors) watch(target *actor) {
	previous := a.camera.target
	if previous == nil && target == nil {
		return
	}
	a.camera = spectatorView{target: target}
	a.refreshVisibility(previous)
	a.refreshVisibility(target)
	a.refreshVisibility(a.local)
	if target == nil {
		a.send(&packet.CameraInstruction{Clear: p.Option(true), RemoveTarget: p.Option(true)})
	}
}

func (a *actors) cameraTick() {
	target := a.camera.target
	if target == nil || !a.ready {
		return
	}
	if !target.visible || target.frame != nil {
		if !a.dirty[target] {
			a.watch(nil)
		}
		return
	}
	m := target.motion
	pitch, yaw := m.Pitch, m.HeadYaw
	pos := m.Position.Add(target.translation)
	height := target.state.Type.EyeHeight
	if target.state.Baby() {
		height *= .5
	}
	pos[1] += height * target.state.Scale
	if a.camera.mode != 0 {
		distance := float32(-4)
		if a.camera.mode == 2 {
			distance = 4
		}
		pos = pos.Add(viewVector(pitch, yaw).Mul(distance))
		if a.camera.mode == 2 {
			pitch, yaw = -pitch, yaw+180
		}
	}
	if a.hardBacklogged() {
		return
	}
	if a.camera.sent && a.camera.lastPos == pos && a.camera.lastPitch == pitch && a.camera.lastYaw == yaw {
		return
	}
	a.camera.sent, a.camera.lastPos, a.camera.lastPitch, a.camera.lastYaw = true, pos, pitch, yaw
	set := p.CameraInstructionSet{Preset: spectatorPreset, Position: p.Option(pos), Rotation: p.Option(mgl32.Vec2{pitch, yaw}), Ease: p.Option(p.CameraEase{Type: p.EasingTypeLinear, Duration: .15})}
	a.send(&packet.CameraInstruction{Set: p.Option(set), RemoveTarget: p.Option(true)})
}
