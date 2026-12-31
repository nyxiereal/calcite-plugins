package session

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type digTarget struct {
	pos       model.BlockPos
	state     uint32
	face      byte
	predicted bool
}

type excavation struct {
	digTarget
	slot     int32
	tool     items.Stack
	rule     world.Mining
	progress float64
	rate     float32
	lastChip uint64
}

type miningEffect struct {
	level    uint8
	duration int32
}

func (a *blockActions) miningEffect(e java.MobEffect) {
	if e.EntityID != a.joined.EntityID {
		return
	}
	var i int
	switch e.Effect {
	case 2:
		i = 0 // Haste
	case 3:
		i = 1 // Mining fatigue
	case 28:
		i = 2 // Conduit power
	default:
		return
	}
	if e.Remove {
		a.effects[i] = miningEffect{}
		return
	}
	a.effects[i] = miningEffect{uint8(min(max(e.Amplifier, 0), 254) + 1), e.Duration}
}

func (a *blockActions) speed(d *excavation) float32 {
	m := d.rule
	m.Haste, m.Fatigue, m.ConduitPower = a.effects[0].level, a.effects[1].level, a.effects[2].level
	v := a.eye()
	eye := model.BlockPos{X: int32(math.Floor(v.X)), Y: int32(math.Floor(v.Y)), Z: int32(math.Floor(v.Z))}
	water, _ := a.block(eye)
	m.Underwater = world.Info(water).Name == "minecraft:water" || world.Waterlogged(water)
	if m.Underwater {
		m.AquaAffinity = a.itemContext().Mining(a.helmet()).AquaAffinity
	}
	m.Airborne = !a.grounded
	// The first action can arrive before movement resolves the initial teleport.
	if m.Airborne && !a.moved {
		feet := a.pos.Pos
		m.Airborne = !collision.Resolve(feet, feet, collision.Input{}, a.block).OnGround
	}
	return world.BreakProgress(d.state, m)
}

func (a *blockActions) action(action int32, pos p.BlockPos, face int32) {
	if a.budget == 0 || a.dead {
		return
	}
	a.budget--
	at := javaPos(pos)
	switch action {
	case p.PlayerActionStopItemUseOn:
		a.release(java.ReleaseUse)
	case p.PlayerActionStartUsingItem:
		a.startUsing(a.pos.Rotation)
	case p.PlayerActionStopSleeping:
		a.forward(a.java.StopSleeping())
	case p.PlayerActionAbortBreak:
		if a.queuedDig != nil && a.queuedDig.pos == at {
			a.cancelQueuedDig()
			return
		}
		a.endDig(false)
	case p.PlayerActionStopBreak, p.PlayerActionPredictDestroyBlock:
		// Bedrock can predict air early. Only the mining tick may finish the break.
		if d := a.dig; d != nil && d.pos == at {
			d.predicted = true
		} else if q := a.queuedDig; q != nil && q.pos == at {
			q.predicted = true
		} else if state, ok := a.target(at); ok && state != 0 {
			a.restore(at)
		}
	case p.PlayerActionStartBreak, p.PlayerActionCreativePlayerDestroyBlock, p.PlayerActionContinueDestroyBlock:
		if face < 0 || face > 5 || a.joined.GameMode == 3 {
			return
		}
		if action == p.PlayerActionCreativePlayerDestroyBlock && a.joined.GameMode != 1 {
			return
		}
		if d := a.dig; d != nil && d.pos == at {
			if d.lastChip != a.clock {
				d.lastChip = a.clock
				a.send(d.particle(packet.LevelEventParticlesCrackBlockDown + face))
			}
			if d.face != byte(face) {
				d.face = byte(face)
				a.forward(a.java.Dig(java.ChangeDestroyDirection, at, d.face, a.next()))
			}
			return
		}
		// One input can finish a block and continue straight into the next.
		if a.queuedDig != nil || a.dig != nil && a.dig.predicted {
			if q := a.queuedDig; q != nil && q.pos == at {
				q.face = byte(face)
				return
			}
			a.cancelQueuedDig()
			if state, ok := a.target(at); ok && state != 0 && a.predictions[at] == 0 {
				a.queuedDig = &digTarget{pos: at, face: byte(face), state: state}
			}
			return
		}
		a.endDig(false)
		a.startDig(at, byte(face))
	}
}

func (a *blockActions) startDig(at model.BlockPos, face byte) {
	state, ok := a.target(at)
	if !ok || a.predictions[at] != 0 {
		return
	}
	if a.joined.GameMode != 2 && world.Info(state).Name == "minecraft:lectern" && world.Property(state, "has_book") == "true" {
		if !a.inventory.takeBook {
			a.inventory.lastBlock = bedPos(at)
			a.useOn(0, java.BlockHit{Pos: at}, state)
			a.inventory.takeBook = true
			a.bookExpiry = a.clock + 20
		}
		return
	}
	frame := &frameAction{Pos: at, Attack: true}
	a.dispatch(frame)
	if frame.Handled {
		return
	}
	neighbor := adjacent(at, int32(face))
	if id, ok := a.target(neighbor); ok && (world.Info(id).Name == "minecraft:fire" || world.Info(id).Name == "minecraft:soul_fire") {
		at, state = neighbor, id
	}
	if state == 0 || len(world.OutlineBoxes(state, at)) == 0 && world.Info(state).Name != "minecraft:fire" && world.Info(state).Name != "minecraft:soul_fire" {
		return
	}
	tool := a.held(false)
	d := &excavation{digTarget: digTarget{pos: at, state: state, face: face}, slot: a.heldSlot(), tool: tool, rule: a.itemContext().Mining(tool)}
	d.rate = a.speed(d)
	a.forward(a.java.Dig(java.StartDestroy, at, face, a.next()))
	if a.joined.GameMode == 1 || d.rate >= 1 {
		a.destroyEffects(d)
		a.predict(at)
		return
	}
	if d.rate <= 0 {
		a.forward(a.java.Dig(java.AbortDestroy, at, face, a.next()))
		a.restore(at)
		return
	}
	d.progress, d.lastChip = float64(d.rate), a.clock
	a.dig = d
	a.send(d.particle(packet.LevelEventParticlesCrackBlockDown + int32(face)))
	a.crack(at, packet.LevelEventStartBlockCracking, d.rate)
}

func (d *excavation) particle(kind int32) *packet.LevelEvent {
	p := d.pos
	return &packet.LevelEvent{EventType: kind, Position: mgl32.Vec3{float32(p.X), float32(p.Y), float32(p.Z)}, EventData: int32(world.NetworkID(d.state))}
}

func (a *blockActions) destroyEffects(d *excavation) {
	a.send(d.particle(packet.LevelEventParticlesCrackBlockDown+int32(d.face)), d.particle(packet.LevelEventParticlesDestroyBlock))
}

func (a *blockActions) cancelQueuedDig() {
	if q := a.queuedDig; q != nil && q.predicted {
		a.restore(q.pos)
	}
	a.queuedDig = nil
}

func (a *blockActions) endDig(finish bool) {
	if !finish {
		a.cancelQueuedDig()
	}
	d := a.dig
	if d == nil {
		return
	}
	a.dig = nil
	a.crack(d.pos, packet.LevelEventStopBlockCracking, 0)
	action := int32(java.AbortDestroy)
	if finish {
		action = java.StopDestroy
	}
	a.forward(a.java.Dig(action, d.pos, d.face, a.next()))
	if finish {
		a.destroyEffects(d)
		a.predict(d.pos)
	} else if d.predicted {
		a.restore(d.pos)
	}
}

func (a *blockActions) mineTick() {
	for i, e := range a.effects {
		if e.duration > 0 {
			a.effects[i].duration--
			if e.duration == 1 {
				a.effects[i].level = 0
			}
		}
	}
	for id, d := range a.remote {
		if a.clock-d.tick > 400 {
			a.crack(d.pos, packet.LevelEventStopBlockCracking, 0)
			delete(a.remote, id)
		}
	}
	d := a.dig
	if d == nil {
		if q := a.queuedDig; q != nil {
			if state, ok := a.target(q.pos); !ok || state != q.state || a.joined.GameMode == 3 {
				a.cancelQueuedDig()
				return
			}
			a.queuedDig = nil
			a.startDig(q.pos, q.face)
			if a.dig != nil && a.dig.pos == q.pos {
				a.dig.predicted = q.predicted
			} else if q.predicted {
				a.restore(q.pos)
			}
		}
		return
	}
	if state, ok := a.target(d.pos); !ok || state != d.state || a.joined.GameMode == 3 {
		a.endDig(false)
		return
	}
	if d.slot != a.heldSlot() || !equalStack(d.tool, a.held(false)) || a.joined.GameMode == 1 {
		a.endDig(false)
		a.startDig(d.pos, d.face)
		return
	}
	rate := a.speed(d)
	if rate != d.rate {
		d.rate = rate
		a.crack(d.pos, packet.LevelEventUpdateBlockCracking, rate)
	}
	d.progress += float64(rate)
	if float32(d.progress) >= 1 {
		a.endDig(true)
	}
}

type cracks struct {
	pos         model.BlockPos
	stage       int32
	start, tick uint64
}

// Calcite sends floor(progress * 10) and counts the first swing as a tick.
// Use the elapsed interval to smooth out skipped stages on fast tools.
func (c cracks) rate() float32 {
	if c.stage == 0 {
		return .01
	}
	return (float32(c.stage) + .5) / (10 * float32(c.tick-c.start+1))
}

func (a *blockActions) otherBreak(e java.BlockBreak) {
	if e.EntityID == a.joined.EntityID {
		return
	}
	last, exists := a.remote[e.EntityID]
	if exists && (last.pos != e.Pos || e.Stage < 0 || e.Stage >= 10 || e.Stage < last.stage) {
		delete(a.remote, e.EntityID)
		a.crack(last.pos, packet.LevelEventStopBlockCracking, 0)
		exists = false
	}
	if _, ok := a.block(e.Pos); !ok || e.Stage < 0 || e.Stage >= 10 || !exists && len(a.remote) >= 128 {
		return
	}
	if exists && e.Stage == last.stage {
		return
	}
	next := cracks{pos: e.Pos, stage: e.Stage, start: a.clock, tick: a.clock}
	kind := int32(packet.LevelEventStartBlockCracking)
	if exists {
		kind = packet.LevelEventUpdateBlockCracking
		next.start = last.start
	}
	a.remote[e.EntityID] = next
	a.crack(e.Pos, kind, next.rate())
}

func (a *blockActions) crack(pos model.BlockPos, kind int32, rate float32) {
	var data int32
	if rate > 0 {
		data = max(1, int32(min(rate, 1)*65535))
	}
	a.send(&packet.LevelEvent{EventType: kind, Position: mgl32.Vec3{float32(pos.X), float32(pos.Y), float32(pos.Z)}, EventData: data})
}
