package session

import (
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Movement dispatches only after it accepts the input and sends sneaking changes.
type blockInput struct {
	p     *packet.PlayerAuthInput
	input java.PlayerInput
}

func javaPos(p protocol.BlockPos) model.BlockPos {
	return model.BlockPos{X: p[0], Y: p[1], Z: p[2]}
}
func bedPos(p model.BlockPos) protocol.BlockPos { return protocol.BlockPos{p.X, p.Y, p.Z} }

func inReach(eye model.Vec3, p model.BlockPos, reach float64) bool {
	distance := func(at float64, block int32) float64 {
		return max(0, math.Abs(at-float64(block)-.5)-.5)
	}
	dx, dy, dz := distance(eye.X, p.X), distance(eye.Y, p.Y), distance(eye.Z, p.Z)
	return dx*dx+dy*dy+dz*dz < reach*reach
}

type blockActions struct {
	*session
	swings                             swingQueue
	sounds                             []pendingSound
	seq                                int32
	predictions                        map[model.BlockPos]int32
	budget                             int
	clock                              uint64
	sneaking                           bool
	shieldReady, hornReady, bookExpiry uint64
	moved                              bool
	pendingMove                        bool
	pose                               int32
	reach                              float64
	dig                                *excavation
	queuedDig                          *digTarget
	remote                             map[int32]cracks
	effects                            [3]miningEffect
	lastUse                            *interaction
	using                              activeUse
	bridge                             *bridgePlacement
}

func init() {
	register(func(s *session) {
		a := &blockActions{}
		reset := func(worldReset) {
			*a = blockActions{session: s, seq: a.seq, budget: 24, predictions: make(map[model.BlockPos]int32), remote: make(map[int32]cracks)}
		}
		reset(worldReset{})
		on(s, reset)
		on(s, func(java.Position) { a.moved = false; a.pendingMove = false })
		on(s, func(e java.EntityEvent) {
			if e.EntityID == a.joined.EntityID && e.Event == 9 {
				a.using = activeUse{}
			}
		})
		on(s, func(e java.EntityFlags) {
			if e.EntityID == s.joined.EntityID {
				a.pose = e.Pose
			}
		})
		on(s, func(e java.Attributes) {
			if e.EntityID != s.joined.EntityID {
				return
			}
			for _, attr := range e.Attributes {
				if attr.ID != 8 {
					continue
				}
				mods := make([]entity.Modifier, len(attr.Modifiers))
				for i, m := range attr.Modifiers {
					mods[i] = entity.Modifier{Operation: byte(m.Operation), Amount: m.Amount}
				}
				if _, v, ok := entity.AttributeValue(attr.ID, attr.Base, mods); ok {
					a.reach = 1 + min(max(float64(v), 0), 64)
				}
			}
		})
		on(s, func(e java.BlockAck) { a.ack(e.Sequence) })
		on(s, func(e java.Blocks) {
			for _, c := range e.Changes {
				a.confirmSound(c)
				delete(a.predictions, c.Pos)
				if a.dig != nil && a.dig.pos == c.Pos && a.dig.state != c.State {
					a.dig.predicted = false
					a.endDig(false)
				}
			}
		})
		on(s, func(e java.Unload) {
			for p := range a.predictions {
				if p.X>>4 == e.Pos.X && p.Z>>4 == e.Pos.Z {
					delete(a.predictions, p)
				}
			}
		})
		on(s, func(tick) {
			a.clock++
			if a.swings.pending {
				a.swing(armSwing{})
			}
			a.budget = min(24, a.budget+3)
			a.mineTick()
			if a.inventory.takeBook && a.clock >= a.bookExpiry {
				a.inventory.takeBook = false
			}
			if a.sneaking {
				a.shield(true)
			}
			a.continueBridge()
			a.moved = a.moved || a.pendingMove
		})
		on(s, func(e blockInput) {
			a.pendingMove = true
			if e.p.InputData.Load(packet.InputFlagMissedSwing) && a.budget > 0 {
				a.budget--
				a.swing(armSwing{miss: true, touch: e.p.InputMode == packet.InputModeTouch})
			}
			a.shield(e.input.Sneak)
			actions, _ := e.p.BlockActions.Value()
			if len(actions) > 16 {
				return
			}
			for _, act := range actions {
				a.action(act.Action, act.BlockPos, act.Face)
			}
			rot := model.Rotation{Yaw: e.p.Yaw, Pitch: e.p.Pitch}
			if u, ok := e.p.ItemInteractionData.Value(); ok {
				a.use(u, rot)
			} else if e.p.InputData.Load(packet.InputFlagStartUsingItem) {
				a.startUsing(rot)
			}
		})
		on(s, func(p *packet.PlayerAction) {
			if p.EntityRuntimeID == self {
				a.action(p.ActionType, p.BlockPosition, p.BlockFace)
			}
		})
		on(s, func(e blockUsed) { a.rememberSound(e.hit, e.state, e.hand) })
		on(s, a.transaction)
		on(s, func(inventoryClosed) { a.lastUse = nil })
		on(s, a.updateUse)
		on(s, a.cooldown)
		a.listenSounds()
		on(s, a.swing)
		on(s, a.miningEffect)
		on(s, a.otherBreak)
	})
}

func (a *blockActions) eye() model.Vec3 {
	v := a.pos.Pos
	switch {
	case a.pose == 1 || a.pose == 3 || a.pose == 4:
		v.Y += .4
	case a.sneaking || a.pose == 5:
		v.Y += 1.27
	default:
		v.Y += 1.62
	}
	return v
}

func (a *blockActions) target(p model.BlockPos) (uint32, bool) {
	reach := a.reach
	if reach == 0 {
		reach = 5.5
		if a.joined.GameMode == 1 {
			reach = 6
		}
	}
	if a.dead || !inReach(a.eye(), p, reach) || !a.insideBorder(p) {
		return 0, false
	}
	return a.block(p)
}

func adjacent(pos model.BlockPos, face int32) model.BlockPos {
	switch face {
	case 0:
		pos.Y--
	case 1:
		pos.Y++
	case 2:
		pos.Z--
	case 3:
		pos.Z++
	case 4:
		pos.X--
	case 5:
		pos.X++
	}
	return pos
}

func (a *blockActions) next() int32 {
	if a.seq == math.MaxInt32 {
		clear(a.predictions)
		a.sounds = nil
		a.seq = 0
	}
	a.seq++
	return a.seq
}

func (a *blockActions) predict(p model.BlockPos) {
	if len(a.predictions) < 128 {
		a.predictions[p] = a.seq
	}
}

// Calcite sends changed blocks before the cumulative ack. Only untouched
// predictions still need a correction, and a later prediction supersedes an older one.
func (a *blockActions) ack(seq int32) {
	if seq > a.seq {
		return
	}
	for len(a.sounds) > 0 && a.sounds[0].seq <= seq {
		a.sounds = a.sounds[1:]
	}
	for p, n := range a.predictions {
		if n <= seq {
			delete(a.predictions, p)
			a.restore(p)
		}
	}
}

func (a *blockActions) restore(p model.BlockPos) {
	if a.predictions[p] != 0 {
		return
	}
	state, ok := a.block(p)
	if !ok {
		return
	}
	a.send(a.blockUpdates(model.BlockChange{Pos: p, State: state})...)
}

type bridgePlacement struct {
	interaction
	hit     java.BlockHit
	item    int32
	support uint32
}

func (a *blockActions) continueBridge() {
	b := a.bridge
	if b == nil {
		return
	}
	if a.predictions[b.pos] != 0 && a.clock-b.tick < 5 {
		return
	}
	a.bridge = nil
	dest := adjacent(b.pos, b.face)
	id, ok := a.target(b.pos)
	if !ok || !a.insideBorder(dest) || id == 0 || b.support != 0 && b.support != world.NetworkID(id) || a.heldSlot() != b.slot || a.held(b.hand == 1).ID != b.item || a.dig != nil {
		a.restore(dest)
		return
	}
	if _, ok := a.block(dest); !ok {
		return
	}
	a.useOn(int32(b.hand), b.hit, id)
	a.predict(dest)
}
