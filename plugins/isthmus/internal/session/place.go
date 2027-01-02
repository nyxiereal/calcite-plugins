package session

import (
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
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
	feed                               *rate.Limiter
	clock                              uint64
	sneaking                           bool
	shieldReady, hornReady, bookExpiry uint64
	wakeReady                          uint64
	moved                              bool
	pendingMove                        bool
	pose                               int32
	reach                              float64
	dig                                *excavation
	queuedDigs                         []digTarget
	remote                             map[int32]cracks
	effects                            [3]miningEffect
	lastUse                            *interaction
	using                              activeUse
	bridges                            []bridgePlacement
	bridgeSince                        uint64 // when the first of bridges came to the front
	spent                              []spentItem
}

const (
	actionBudgetCap = 48
	maxQueuedDigs   = 4
	maxBridges      = 16
	bridgeWaitTicks = 20
)

func init() {
	register(func(s *session) {
		a := &blockActions{}
		reset := func(worldReset) {
			*a = blockActions{session: s, seq: a.seq, budget: actionBudgetCap, feed: rate.NewLimiter(10, 8), predictions: make(map[model.BlockPos]int32), remote: make(map[int32]cracks)}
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
		on(s, func(e java.BlockAck) {
			a.ack(e.Sequence)
			// The next block of a fast bridge or pillar can go to Java as soon as its support stands.
			a.continueBridge()
		})
		on(s, func(e java.Blocks) {
			for _, c := range e.Changes {
				a.confirmSound(c)
				if state, ok := a.block(c.Pos); ok && state == c.State {
					continue // Java repeats the blocks around every click. The acknowledgement settles the prediction.
				}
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
			a.budget = min(actionBudgetCap, a.budget+3)
			if a.using.pendingRelease {
				a.release(java.ReleaseUse)
			}
			a.mineTick()
			if a.inventory.takeBook && a.clock >= a.bookExpiry {
				a.inventory.takeBook = false
			}
			if a.sneaking {
				a.shield(true)
			}
			a.continueBridge()
			a.returnSpent()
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
		on(s, func(e staleUse) { a.use(protocol.UseItemTransactionData(e), a.pos.Rotation) })
		on(s, func(e staleStops) {
			for _, act := range e.actions {
				switch act.Action {
				case protocol.PlayerActionAbortBreak, protocol.PlayerActionStopItemUseOn, protocol.PlayerActionStopSleeping,
					protocol.PlayerActionStopBreak, protocol.PlayerActionPredictDestroyBlock:
					a.action(act.Action, act.BlockPos, act.Face)
				}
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
		a.sounds, a.spent = nil, nil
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
	for n := range a.spent {
		if e := &a.spent[n]; e.seq <= seq && e.due == 0 {
			e.due = a.clock + spentGrace
		}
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
	use  protocol.UseItemTransactionData
	hit  java.BlockHit
	item int32
}

func (a *blockActions) bridgePending(pos model.BlockPos) bool {
	for _, b := range a.bridges {
		if adjacent(b.pos, b.face) == pos {
			return true
		}
	}
	return false
}

func (a *blockActions) continueBridge() {
	for len(a.bridges) > 0 {
		b := a.bridges[0]
		if a.predictions[b.pos] != 0 && a.clock-a.bridgeSince < bridgeWaitTicks {
			return
		}
		a.bridges = a.bridges[1:]
		a.bridgeSince = a.clock
		dest := adjacent(b.pos, b.face)
		id, ok := a.target(b.pos)
		if !ok || !a.insideBorder(dest) || id == 0 || a.heldSlot() != b.slot || a.held(b.hand == 1).ID != b.item || a.dig != nil {
			a.refuse(&b.use)
			continue
		}
		if _, ok := a.block(dest); !ok {
			a.refuse(&b.use)
			continue
		}
		a.useOn(int32(b.hand), b.hit, id)
		a.spend(b.hand, b.slot)
		a.predict(dest)
	}
}
