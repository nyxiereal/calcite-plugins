package session

import (
	"maps"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync"
	"time"

	dragonfly "github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

type wireMotion struct {
	pos                 mgl32.Vec3
	pitch, yaw, headYaw byte
	ground              bool
}

func quantAngle(deg float32) byte { return byte(deg / (360.0 / 256.0)) }

func wireMotionOf(m entity.Motion, ground bool) wireMotion {
	return wireMotion{
		pos:     m.Position,
		pitch:   quantAngle(m.Pitch),
		yaw:     quantAngle(m.Yaw),
		headYaw: quantAngle(m.HeadYaw),
		ground:  ground,
	}
}

type actor struct {
	entity.IDs
	hologram, boosting                bool
	pendingLink                       *p.EntityLink
	pendingEffects                    map[int32]*packet.MobEffect
	pendingEvents                     []java.Event
	pendingAttributes                 []p.Attribute
	pendingEquipment                  [3]packet.Packet
	velocity                          bool
	uuid                              uuid.UUID
	state                             *entity.State
	motion                            entity.Motion
	sentMotion                        wireMotion
	sentVel                           mgl32.Vec3
	lastMoveTick                      uint64
	translation                       mgl32.Vec3
	identifier                        string
	hurt, visible, player             bool
	metadata, moved, teleport, ground bool
	equipment                         *entity.Equipment
	effects                           uint64
	leash                             int64
	health, maxHealth                 float32
	walkSpeed                         float32 // the player's own speed without the sprint bonus
	sent                              p.EntityMetadata
	sentProps                         p.EntityProperties
	javaSprint                        bool
	frame                             *model.BlockPos
	vehicle                           *actor
	riders                            []*actor
	dragon                            *dragonParts
}

type dragonParts struct {
	wing      float64
	growl     int
	parts     [8]entity.Part
	trail     entity.Dragon
	positions [8]mgl32.Vec3
}

type actors struct {
	camera            spectatorView
	drive             driveInput
	predictions       map[*actor]*prediction
	hook              *actor
	jumpLocked        bool
	remountTicks      int
	vehicleTeleportAt time.Time
	rowTick           bool
	criticalDone      bool
	*session
	releaseSneak                                int
	lastInput                                   java.PlayerInput
	ids                                         entity.Tracker
	all                                         map[int32]*actor
	owners                                      map[uuid.UUID]int64
	frames                                      map[model.BlockPos]*actor
	dirty                                       map[*actor]bool
	removals                                    map[int64]bool
	dragons, boats                              map[*actor]bool
	stateful, near, far                         []*actor
	gameTime                                    int64
	attacks, uses, swings, dismounts, particles *rate.Limiter
	sneaking                                    bool
	jumpTicks                                   int
	paddles                                     [2]bool
}

func newActors(s *session) *actors {
	return &actors{
		predictions: make(map[*actor]*prediction),
		removals:    make(map[int64]bool),
		session:     s, ids: entity.SessionTracker(),
		all: make(map[int32]*actor), owners: make(map[uuid.UUID]int64),
		frames: make(map[model.BlockPos]*actor), dirty: make(map[*actor]bool),
		dragons: make(map[*actor]bool), boats: make(map[*actor]bool),
		attacks: rate.NewLimiter(20, 20), uses: rate.NewLimiter(20, 20), swings: rate.NewLimiter(20, 20), dismounts: rate.NewLimiter(4, 4), particles: rate.NewLimiter(300, 96),
	}
}

func (a *actors) collisions(e *dynamicCollisions) {
	pos := vector(a.pos.Pos)
	mount := a.mount()
	for v := range a.boats {
		if !v.visible || v.motion.Position.Sub(pos).LenSqr() > 64 || v == mount {
			continue
		}
		b := v.motion.Position
		e.boxes = append(e.boxes, collision.Boat(model.Vec3{X: float64(b[0]), Y: float64(b[1]), Z: float64(b[2])}))
	}
}

func init() {
	register(func(s *session) {
		a := newActors(s)
		on(s, a.collisions)
		on(s, func(java.Joined) { a.start() })
		on(s, func(java.Respawn) { a.start() })
		on(s, func(r worldReset) { a.reset(r.KeepTerrain) })
		on(s, func(priorityTick) { a.flushPriority() })
		on(s, func(tick) { a.flush() })
		on(s, func(e java.Time) { a.gameTime = e.GameTime })
		on(s, func(e java.PlayerSpawn) {
			if e.EntityID != s.joined.EntityID {
				a.add(e.EntityID, e.UUID, 161, 0, e.Position, e.HeadYaw, true)
			}
		})
		on(s, func(e java.PlayerMove) {
			if v := a.all[e.EntityID]; v != nil {
				v.motion.Position = vector(e.Pos)
				v.motion.HeadYaw = e.HeadYaw
				v.motion.Pitch = e.Rotation.Pitch
				v.motion.Yaw = e.Rotation.Yaw
			}
		})
		on(s, func(e java.EntitySpawn) {
			if e.EntityID != s.joined.EntityID {
				a.add(e.EntityID, e.UUID, e.Type, e.Data, e.Position, e.HeadYaw, false)
			}
		})
		on(s, func(e java.EntityRemove) {
			if v := a.all[e.EntityID]; v != nil && v.Runtime != self {
				a.remove(v, true)
			}
		})
		on(s, func(e java.EntityMetadata) {
			if v := a.all[e.EntityID]; v != nil && len(e.Data) <= 64<<10 && v.state.Apply(e.Data) == nil {
				if v.state.Type.Java == "minecraft:firework_rocket" {
					target, attached := v.state.AttachedTarget()
					a.boost(v, attached && target == s.joined.EntityID)
				}
				v.metadata = true
				a.dirty[v] = true
			}
		})
		on(s, func(e java.EntityMove) { a.move(e) })
		on(s, func(e java.MinecartMove) {
			if len(e.Steps) > 0 {
				last := e.Steps[len(e.Steps)-1]
				a.move(java.EntityMove{EntityID: e.EntityID, Position: last.Position, HeadYaw: last.Rotation.Yaw})
			}
		})
		on(s, a.velocity)
		on(s, func(e java.Blocks) {
			for _, change := range e.Changes {
				if v := a.frames[change.Pos]; v != nil {
					a.dirty[v] = true
					v.metadata = true
				}
			}
		})
		on(s, func(e java.Chunk) {
			for pos, v := range a.frames {
				if pos.X>>4 == e.Column.Pos.X && pos.Z>>4 == e.Column.Pos.Z {
					a.dirty[v] = true
					v.metadata = true
				}
			}
		})
		a.watchTeams()
		a.installCamera()
		a.installFishing()
		a.installCombat()
		a.installVehicles()
		a.installEffects()
	})
}

func (a *actors) start() {
	a.ids.Reset(a.joined.EntityID)
	a.add(a.joined.EntityID, a.bed.Identity.UUID, 161, 0, a.pos, a.pos.Rotation.Yaw, true)
}

func (a *actors) reset(keep bool) {
	for _, v := range a.all {
		if v.Runtime == self {
			for id := range int32(64) {
				if v.effects&(1<<id) != 0 {
					if pk := entity.Effect(self, id, 0, 0, 0, packet.MobEffectRemove); pk != nil {
						a.send(pk)
					}
				}
			}
			reset := v.state.Type.NewState(0)
			reset.LocalPlayer = true
			clean := reset.Snapshot(entity.Context{})
			a.send(&packet.SetActorData{EntityRuntimeID: self, EntityMetadata: clean.Metadata})
		}
		a.remove(v, keep)
	}
	clear(a.frames)
	clear(a.owners)
	clear(a.dirty)
	clear(a.dragons)
	a.ids.Reset(a.joined.EntityID)
	a.gameTime = 0
	a.riding = false
	a.leavingVehicle = false
	a.sneaking = false
	a.releaseSneak = 0
	a.vehicleTeleportAt = time.Time{}
	a.lastInput = java.PlayerInput{}
	a.jumpTicks = 0
	a.paddles = [2]bool{}
}

func (a *actors) context() entity.Context {
	return entity.Context{
		Items: *a.itemContext(), Registries: a.joined.Registries.Names, GameTime: a.gameTime,
		Block: world.NetworkID, DefaultState: world.DefaultState, PropertyIndex: entity.PropertyIndex,
		Unique: a.ids.Unique, Owner: func(id uuid.UUID) int64 { return a.owners[id] },
	}
}

func (a *actors) add(id int32, uid uuid.UUID, kind, data int32, pos java.Position, head float32, player bool) {
	t, ok := entity.Lookup(kind)
	if !ok {
		return
	}
	if old := a.all[id]; old != nil {
		a.remove(old, true)
	}
	// A dragon reserves its eight hit boxes without adding separate Java actors.
	if _, reserved := a.ids.Lookup(id); reserved && id != a.joined.EntityID {
		return
	}
	ids, ok := a.ids.Add(id)
	if !ok {
		return
	}
	if player {
		a.finishRemoval(ids.Unique)
	}
	v := &actor{IDs: ids, uuid: uid, state: t.NewState(data), player: player, visible: player, health: 20, maxHealth: 20,
		motion: entity.Motion{Position: vector(pos.Pos), Velocity: vector(pos.Velocity), Yaw: pos.Rotation.Yaw, Pitch: pos.Rotation.Pitch, HeadYaw: head}}
	if t.PredictMotion() {
		a.predictions[v] = &prediction{}
		switch t.Java {
		case "minecraft:fishing_bobber":
			if data == a.joined.EntityID {
				a.hook = v
			}
		case "minecraft:arrow", "minecraft:trident", "minecraft:spectral_arrow":
			v.motion.FaceVelocity()
		}
	}
	v.state.Render = a.language.Plain
	a.all[id] = v
	if v.Runtime == self {
		v.state.LocalPlayer = true
		a.local = v
	}
	a.owners[uid] = v.Unique
	if !player {
		a.dirty[v] = true
	}
	if t.BoatVariant >= 0 {
		a.boats[v] = true
	}
	if t.Java == "minecraft:ender_dragon" {
		if parts, ok := a.ids.DragonParts(id); ok {
			v.dragon = &dragonParts{parts: parts, growl: 100}
			a.dragons[v] = true
		}
	}
}

func (a *actors) remove(v *actor, restore bool) {
	if a.camera.target == v {
		a.watch(nil)
	}
	if v == a.local {
		a.local = nil
	}
	a.boost(v, false)
	delete(a.boats, v)
	delete(a.predictions, v)
	if a.hook == v {
		a.hook = nil
	}
	a.unlink(v)
	if v.dragon != nil {
		for _, part := range v.dragon.parts {
			if v.visible {
				a.retire(part.Unique, false)
			}
			a.ids.Remove(part.IDs)
		}
		delete(a.dragons, v)
	}
	if v.frame != nil {
		a.clearFrame(v, restore)
	} else if v.visible && !v.player {
		a.retire(v.Unique, v.hologram)
	}
	if a.owners[v.uuid] == v.Unique {
		delete(a.owners, v.uuid)
	}
	a.ids.Remove(v.IDs)
	delete(a.all, v.Java)
	delete(a.dirty, v)
}

// Keep only the IDs needed for late despawns. The simulation forgets the actor immediately.
func (a *actors) retire(id int64, hologram bool) {
	a.removals[id] = hologram
	if len(a.removals) >= entity.MaxTracked || !a.backlogged() {
		a.finishRemoval(id)
	}
}
func (a *actors) finishRemoval(id int64) {
	hologram, found := a.removals[id]
	if !found {
		return
	}
	if hologram {
		a.clearDisplay(uint64(id))
	}
	a.send(&packet.RemoveActor{EntityUniqueID: id})
	delete(a.removals, id)
}

func (a *actors) velocity(e java.Velocity) {
	if v := a.all[e.EntityID]; v != nil && !v.player {
		vel := vector(e.Velocity)
		v.motion.Velocity = vel
		if q := a.predictions[v]; q != nil {
			q.ticks = 0
			if q.hover > 0 {
				v.motion.Velocity = mgl32.Vec3{}
				vel = mgl32.Vec3{}
			}
		}
		// The client moves predicted actors by itself, so a repeated velocity still corrects them.
		if v.visible && (v.state.Type.PredictMotion() || vel != v.sentVel && !(vel.LenSqr() < 1e-6 && v.sentVel.LenSqr() < 1e-6)) {
			v.velocity = true
			a.dirty[v] = true
		}
	}
}

func (a *actors) move(e java.EntityMove) {
	v := a.all[e.EntityID]
	if v == nil || v.player || !e.Forced && a.steering(v) {
		return
	}
	if q := a.predictions[v]; q != nil {
		q.ticks = 0
		if q.retrieved {
			a.reassign(v)
			q.retrieved = false
			v.metadata = true
			a.dirty[v] = true
		}
	}
	pos := vector(e.Pos)
	if !e.Teleport && pos == v.motion.Position && e.Rotation.Yaw == v.motion.Yaw && e.Rotation.Pitch == v.motion.Pitch && e.HeadYaw == v.motion.HeadYaw && e.OnGround == v.ground {
		return
	}
	v.motion.Position = pos
	if v.frame != nil {
		a.clearFrame(v, true)
		v.metadata = true
	}
	if v.state.Type.Java == "minecraft:text_display" && (v.motion.Yaw != e.Rotation.Yaw || v.motion.Pitch != e.Rotation.Pitch) {
		v.metadata = true
	}
	v.motion.Yaw = e.Rotation.Yaw
	v.motion.Pitch = e.Rotation.Pitch
	v.motion.HeadYaw = e.HeadYaw
	v.ground = e.OnGround
	v.teleport = v.teleport || e.Teleport
	v.moved = true
	a.dirty[v] = true
}

func (a *actors) flushCritical() {
	// Local control and camera corrections must survive a busy send queue.
	// Collapse routine mount movement only during a deep outage.
	mount := a.mount()
	for _, v := range [3]*actor{a.local, mount, a.camera.target} {
		if v == nil || !a.dirty[v] {
			continue
		}
		if v != a.local && !v.hasStateUpdate() && a.hardBacklogged() {
			continue
		}
		a.publishActor(v)
	}
}

func (a *actors) flushPriority() {
	a.criticalDone = true
	a.vehicleTick()
	if a.releaseSneak > 0 {
		a.releaseSneak--
		if a.releaseSneak == 0 {
			a.leavingVehicle = false
			a.forward(a.java.Input(a.lastInput))
		}
	}
	a.flushCritical()
	a.cameraTick()
}

func (a *actors) flush() {
	a.gameTime++
	if !a.criticalDone {
		a.vehicleTick()
		if a.releaseSneak > 0 {
			a.releaseSneak--
			if a.releaseSneak == 0 {
				a.leavingVehicle = false
				a.forward(a.java.Input(a.lastInput))
			}
		}
	}
	a.predict()
	a.flushPending(a.backlogged)
	if !a.criticalDone {
		a.cameraTick()
	}
	a.criticalDone = false
	for v := range a.dragons {
		if a.backlogged() {
			break
		}
		if v.visible {
			a.dragonSounds(v)
			a.dragonTick(v)
		}
	}
}

func (v *actor) hasStateUpdate() bool {
	return !v.visible || v.metadata || v.teleport || v.hurt || v.pendingLink != nil ||
		len(v.pendingAttributes) > 0 || len(v.pendingEffects) > 0 || len(v.pendingEvents) > 0 ||
		v.pendingEquipment != [3]packet.Packet{}
}

func (a *actors) moveCadence(v *actor, distSq float32) (interval, ticks uint64) {
	ticks = v.state.Type.Interpolation(v == a.mount())
	if v == a.local || v == a.mount() || v == a.camera.target || v.state.Type.PredictMotion() || v.teleport || v.hurt {
		return 1, ticks
	}
	if distSq > 48*48 {
		return 4, max(ticks, 5)
	}
	if distSq > 24*24 {
		return 2, max(ticks, 3)
	}
	return 1, ticks
}

func subPixelThresholdSq(distSq float32) float32 {
	switch {
	case distSq > 32*32:
		return 0.035 * 0.035
	case distSq > 16*16:
		return 0.015 * 0.015
	default:
		return 0.004 * 0.004
	}
}

func metaEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == b
	}
	switch x := a.(type) {
	case byte:
		y, ok := b.(byte)
		return ok && x == y
	case int16:
		y, ok := b.(int16)
		return ok && x == y
	case int32:
		y, ok := b.(int32)
		return ok && x == y
	case int64:
		y, ok := b.(int64)
		return ok && x == y
	case float32:
		y, ok := b.(float32)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case mgl32.Vec3:
		y, ok := b.(mgl32.Vec3)
		return ok && x == y
	case p.BlockPos:
		y, ok := b.(p.BlockPos)
		return ok && x == y
	default:
		return reflect.DeepEqual(a, b)
	}
}

func diffMetadata(prev, next p.EntityMetadata) p.EntityMetadata {
	if len(prev) == 0 {
		return next
	}
	var diff p.EntityMetadata
	for k, v := range next {
		if old, ok := prev[k]; !ok || !metaEqual(old, v) {
			if diff == nil {
				diff = make(p.EntityMetadata)
			}
			diff[k] = v
		}
	}
	return diff
}

func equalProperties(a, b p.EntityProperties) bool {
	return slices.Equal(a.IntegerProperties, b.IntegerProperties) && slices.Equal(a.FloatProperties, b.FloatProperties)
}

func (a *actors) flushPending(backlogged func() bool) {
	a.flushCritical()
	budget := 360
	for id, shape := range a.removals {
		if budget <= 0 || backlogged() {
			return
		}
		a.finishRemoval(id)
		budget--
		if shape {
			budget--
		}
	}
	if len(a.dirty) == 0 || budget <= 0 || backlogged() {
		return
	}
	// Prioritize actor state (spawns, metadata, health, equipment, effects, links) over
	// nearby movement, and nearby movement over distant mobs.
	a.stateful, a.near, a.far = a.stateful[:0], a.near[:0], a.far[:0]
	origin := vector(a.pos.Pos)
	for v := range a.dirty {
		if v.hasStateUpdate() {
			a.stateful = append(a.stateful, v)
		} else if distSq := v.motion.Position.Sub(origin).LenSqr(); distSq <= 24*24 {
			a.near = append(a.near, v)
		} else {
			skipVel := v.state.Type.Mob() && !v.state.Type.PredictMotion() && v.moved
			if (!v.velocity || skipVel) && v.ground == v.sentMotion.ground {
				if interval, _ := a.moveCadence(v, distSq); interval > 1 && uint64(a.gameTime)-v.lastMoveTick < interval {
					continue
				}
			}
			a.far = append(a.far, v)
		}
	}
	for _, tier := range [3][]*actor{a.stateful, a.near, a.far} {
		for _, v := range tier {
			if budget <= 0 || backlogged() {
				clear(a.stateful)
				clear(a.near)
				clear(a.far)
				return
			}
			if !a.dirty[v] {
				continue
			}
			if !v.visible || v.metadata {
				budget -= 4
			} else {
				budget--
			}
			budget -= len(v.pendingEffects) + len(v.pendingEvents)
			if len(v.pendingAttributes) > 0 {
				budget--
			}
			if v.velocity {
				budget--
			}
			for _, pk := range v.pendingEquipment {
				if pk != nil {
					budget--
				}
			}
			if v.dragon != nil && !v.visible {
				budget -= len(v.dragon.parts)
			}
			a.publishActor(v)
		}
	}
	clear(a.stateful)
	clear(a.near)
	clear(a.far)
}

func (a *actors) ownSpeed(v *actor) p.Attribute {
	speed := v.walkSpeed
	if a.sprinting {
		speed *= 1.3
	}
	out, _ := entity.Attribute("minecraft:movement_speed", speed, 0)
	return out
}

// The client forgets a potion or any other speed change whenever it starts or stops running.
func (a *actors) sprintChanged(sprintChanged) {
	if v := a.local; v != nil && v.walkSpeed != 0 && v.walkSpeed != .1 {
		a.send(&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: []p.Attribute{a.ownSpeed(v)}})
	}
}

// ownFlags keeps the client's own sprint state and says whether the update holds anything else. Java confirms a sprint
// a round trip later. By then the client may have stopped or started again, and would follow the old answer.
func (a *actors) ownFlags(v *actor, meta p.EntityMetadata) bool {
	java := meta.Flag(p.EntityDataKeyFlags, p.EntityDataFlagSprinting)
	meta.UnsetFlag(p.EntityDataKeyFlags, p.EntityDataFlagSprinting)
	echo := java != v.javaSprint && reflect.DeepEqual(meta, v.sent)
	v.javaSprint, v.sent = java, maps.Clone(meta)
	if a.sprinting {
		meta.SetFlag(p.EntityDataKeyFlags, p.EntityDataFlagSprinting)
	}
	return !echo
}

func (a *actors) publishActor(v *actor) {
	if !a.ready {
		return
	}
	delete(a.dirty, v)
	v.hurt = false
	if v.metadata || !v.visible {
		v.metadata = false
		snap := v.state.Snapshot(a.context())
		a.useFlags(v, snap.Metadata)
		if a.camera.target != nil && (v == a.local || v == a.camera.target && a.camera.mode == 0) {
			snap.Metadata.SetFlag(p.EntityDataKeyFlags, p.EntityDataFlagInvisible)
		}
		a.dispatch(&actorName{uuid: v.uuid, metadata: snap.Metadata, player: v.player})
		if v.state.Type.Java == "minecraft:fishing_bobber" {
			a.hookSnapshot(v, &snap)
		}
		snap.Metadata[p.EntityDataKeyLeashHolder] = int64(-1)
		if v.leash != 0 {
			snap.Metadata[p.EntityDataKeyLeashHolder] = v.leash
			snap.Metadata.SetFlag(p.EntityDataKeyFlags, p.EntityDataFlagLeashed)
		}
		var shape *p.PrimitiveShape
		if v.state.Type.Java == "minecraft:text_display" || v.state.Type.Java == "minecraft:armor_stand" {
			var parent int64
			var height float32
			if m := v.vehicle; m != nil {
				parent = m.Unique
				height = m.state.Type.Height * m.state.Scale
				if m.state.Baby() {
					height *= .5
				}
			}
			if a.camera.target != v || a.camera.mode != 0 {
				shape = v.state.Hologram(snap.Metadata, v.motion, v.IDs, a.terrain.dimension, parent, height)
			}
			if v.state.Type.Java == "minecraft:text_display" {
				snap.Translation = mgl32.Vec3{}
			}
			if shape != nil || v.state.Type.Java == "minecraft:text_display" {
				snap.Metadata[p.EntityDataKeyName] = ""
			}
		}
		if v.translation != snap.Translation {
			v.moved = true
			v.translation = snap.Translation
		}
		if snap.Identifier == "minecraft:frame" || snap.Identifier == "minecraft:glow_frame" {
			a.frame(v, snap)
			return
		}
		// These actors encode their appearance only in the spawn packet.
		if v.visible && !v.player && (v.identifier != snap.Identifier || snap.Identifier == "minecraft:item" || snap.Identifier == "minecraft:painting") {
			a.send(&packet.RemoveActor{EntityUniqueID: v.Unique})
			v.visible = false
			v.sent = nil
			v.sentProps = p.EntityProperties{}
		}
		if !v.visible {
			motion := v.state.Type.Transform(v.motion, v.translation)
			pk := snap.Spawn(v.IDs, v.uuid, motion, *a.itemContext())
			if pk == nil {
				return
			}
			a.finishRemoval(v.Unique)
			v.identifier = snap.Identifier
			if profile, ok := pk.(*packet.AddPlayer); ok {
				if profile.Username == "" {
					profile.Username = "Mannequin"
				}
				a.send(&packet.PlayerList{Entries: []p.PlayerListEntry{{ActionType: p.PlayerListActionAdd, BuildPlatform: int32(p.DeviceUnknown), UUID: v.uuid, Username: profile.Username, EntityUniqueID: v.Unique, Skin: defaultSkin}}}, pk, &packet.PlayerList{Entries: []p.PlayerListEntry{{ActionType: p.PlayerListActionRemove, UUID: v.uuid}}})
			} else {
				a.send(pk)
			}
			if v.dragon != nil {
				a.dragonTick(v)
			}
			v.visible = true
			v.sent = maps.Clone(snap.Metadata)
			v.sentProps = snap.Properties
			v.sentMotion = wireMotionOf(motion, v.ground)
			v.sentVel = v.motion.Velocity
			v.lastMoveTick = uint64(a.gameTime)
			v.moved = false
			v.velocity = false
		} else if v.Runtime == self {
			if a.ownFlags(v, snap.Metadata) {
				a.send(&packet.SetActorData{EntityRuntimeID: v.Runtime, EntityMetadata: snap.Metadata, EntityProperties: snap.Properties})
			}
		} else {
			diff := diffMetadata(v.sent, snap.Metadata)
			propsChanged := !equalProperties(v.sentProps, snap.Properties)
			if len(diff) > 0 || propsChanged {
				a.send(&packet.SetActorData{EntityRuntimeID: v.Runtime, EntityMetadata: diff, EntityProperties: snap.Properties})
				v.sent = maps.Clone(snap.Metadata)
				v.sentProps = snap.Properties
			}
		}
		if shape != nil || v.hologram {
			a.display(v, shape)
		}
		if snap.HasHealth && snap.Health != v.health {
			v.health = snap.Health
			a.health(v)
		}
		if snap.HasAbsorption {
			a.send(&packet.UpdateAttributes{EntityRuntimeID: v.Runtime, Attributes: []p.Attribute{attr("absorption", snap.Absorption, 1024, 0)}})
		}
	}
	if v.velocity {
		// Non-predicted mobs interpolate from MoveActorDelta; skip redundant motion when they also moved.
		if !(v.moved && v.visible && !v.player && v.frame == nil && v.state.Type.Mob() && !v.state.Type.PredictMotion() && v != a.mount()) {
			a.send(&packet.SetActorMotion{EntityRuntimeID: v.Runtime, Velocity: v.motion.Velocity})
			v.sentVel = v.motion.Velocity
		}
		v.velocity = false
	}
	if len(v.pendingAttributes) > 0 {
		for i, attr := range v.pendingAttributes {
			if attr.Name == "minecraft:health" {
				v.pendingAttributes[i] = healthAttribute(v.health, v.maxHealth, v.Runtime == self)
			}
			if attr.Name == "minecraft:movement" && v.Runtime == self {
				v.pendingAttributes[i] = a.ownSpeed(v)
			}
		}
		a.send(&packet.UpdateAttributes{EntityRuntimeID: v.Runtime, Attributes: v.pendingAttributes})
		v.pendingAttributes = nil
	}
	for i, pk := range v.pendingEquipment {
		if pk != nil {
			a.send(pk)
			v.pendingEquipment[i] = nil
		}
	}
	if v.moved && v.visible && !v.player && v.frame == nil {
		m := v.state.Type.Transform(v.motion, v.translation)
		wm := wireMotionOf(m, v.ground)
		distSq := m.Position.Sub(vector(a.pos.Pos)).LenSqr()
		exempt := v == a.local || v == a.mount() || v == a.camera.target || v.state.Type.PredictMotion() || v.teleport || v.hurt
		interval, ticks := a.moveCadence(v, distSq)
		sendMove := true
		if !exempt && wm == v.sentMotion {
			sendMove = false
		} else if !exempt && wm.ground == v.sentMotion.ground && wm.pitch == v.sentMotion.pitch && wm.yaw == v.sentMotion.yaw && wm.headYaw == v.sentMotion.headYaw && m.Position.Sub(v.sentMotion.pos).LenSqr() < subPixelThresholdSq(distSq) {
			sendMove = false
		} else if interval > 1 && wm.ground == v.sentMotion.ground && uint64(a.gameTime)-v.lastMoveTick < interval {
			// Keep v.moved and re-mark dirty so the final position flushes on the next cadence tick.
			a.dirty[v] = true
			sendMove = false
		}
		if sendMove {
			// The client may have moved an exempt actor itself since the last packet, so send it whole.
			pk := &packet.MoveActorDelta{
				EntityRuntimeID:      v.Runtime,
				OnGround:             v.ground,
				ForceMove:            v.teleport,
				ForceMoveLocalEntity: v.teleport,
				Ticks:                ticks,
			}
			if exempt || m.Position[0] != v.sentMotion.pos[0] {
				pk.PositionX = p.Option(m.Position[0])
			}
			if exempt || m.Position[1] != v.sentMotion.pos[1] {
				pk.PositionY = p.Option(m.Position[1])
			}
			if exempt || m.Position[2] != v.sentMotion.pos[2] {
				pk.PositionZ = p.Option(m.Position[2])
			}
			if exempt || wm.pitch != v.sentMotion.pitch {
				pk.RotationX = p.Option(m.Pitch)
			}
			if exempt || wm.yaw != v.sentMotion.yaw {
				pk.RotationY = p.Option(m.Yaw)
			}
			if exempt || wm.headYaw != v.sentMotion.headYaw {
				pk.RotationYHead = p.Option(m.HeadYaw)
			}
			a.send(pk)
			v.sentMotion = wm
			v.lastMoveTick = uint64(a.gameTime)
			v.moved = false
			v.teleport = false
		} else if !a.dirty[v] {
			v.moved = false
			v.teleport = false
		}
	} else {
		v.moved = false
		v.teleport = false
	}
	a.linkIfReady(v)
	for _, rider := range v.riders {
		a.linkIfReady(rider)
	}
	for id, pk := range v.pendingEffects {
		a.send(pk)
		if pk.Operation == packet.MobEffectRemove {
			v.effects &^= 1 << id
		} else {
			v.effects |= 1 << id
		}
	}
	v.pendingEffects = nil
	for _, e := range v.pendingEvents {
		a.sendActorEvent(v, e)
	}
	v.pendingEvents = nil
}

func (a *actors) dragonTick(v *actor) {
	d := v.dragon
	positions := d.trail.Positions(v.motion.Position, v.motion.HeadYaw, v.state.DragonPhase())
	for i, part := range d.parts {
		if !v.visible {
			a.finishRemoval(part.Unique)
			a.send(part.Spawn(positions[i]))
		} else if positions[i] != d.positions[i] {
			a.send(&packet.MoveActorAbsolute{EntityRuntimeID: part.Runtime, Position: positions[i]})
		}
	}
	d.positions = positions
}

var frameRegistry = sync.OnceValue(func() *dragonfly.BasicBlockRegistry {
	br := dragonfly.DefaultBlockRegistry.Clone()
	br.Finalize()
	return br
})

func frameRuntime(name string, dir int32) (uint32, bool) {
	br := frameRegistry()
	id, ok := br.StateToRuntimeID(name, map[string]any{"facing_direction": dir, "item_frame_map_bit": byte(0), "item_frame_photo_bit": byte(0)})
	if ok && world.UseBlockNetworkIDHashes {
		return br.RuntimeIDToHash(id)
	}
	return id, ok
}

func (a *actors) clearFrame(v *actor, restore bool) {
	pos := *v.frame
	v.frame = nil
	v.visible = false
	if a.frames[pos] != v {
		return
	}
	delete(a.frames, pos)
	if restore {
		if state, ok := a.block(pos); ok {
			a.send(world.BlockUpdate(model.BlockChange{Pos: pos, State: state}, a.joined.Dimension)...)
		}
	}
}

func (a *actors) frame(v *actor, snap entity.Snapshot) {
	id, ok := frameRuntime(snap.Identifier, snap.Direction)
	if !ok {
		return
	}
	xyz := v.motion.Position
	pos := model.BlockPos{X: int32(math.Floor(float64(xyz[0]))), Y: int32(math.Floor(float64(xyz[1]))), Z: int32(math.Floor(float64(xyz[2])))}
	a.frames[pos] = v
	v.frame = &pos
	v.visible = true
	a.send(snap.Frame(bedPos(pos), id, *a.itemContext())...)
}

func (a *actors) health(v *actor) {
	a.send(&packet.UpdateAttributes{EntityRuntimeID: v.Runtime, Attributes: []p.Attribute{healthAttribute(v.health, v.maxHealth, v.Runtime == self)}})
}

// The Java client, rather than the server, normally produces these sounds.
func (a *actors) dragonSounds(v *actor) {
	if v.state.Silent() || v.state.NoAI() || v.health <= 0 {
		return
	}
	d := v.dragon
	play := func(name string, volume float32) {
		a.send(&packet.PlaySound{SoundName: "mob.enderdragon." + name, Position: v.motion.Position, Volume: volume, Pitch: .8 + rand.Float32()*.3})
	}
	phase := v.state.DragonPhase()
	old := d.wing
	if phase == 10 || phase >= 5 && phase <= 7 {
		d.wing += .1
	} else {
		vel := v.motion.Velocity
		d.wing += .2 * math.Exp2(float64(min(4, max(-4, vel[1])))) / (10*float64(vel.Len()) + 1)
		d.growl--
		if d.growl <= 0 {
			play("growl", 2.5)
			d.growl = 200 + rand.IntN(200)
		}
	}
	if math.Cos(old*2*math.Pi) >= -.3 && math.Cos(d.wing*2*math.Pi) < -.3 {
		play("flap", 5)
	}
}

func (a *actors) display(v *actor, shape *p.PrimitiveShape) {
	v.hologram = shape != nil
	if shape == nil {
		a.clearDisplay(v.Runtime)
		return
	}
	a.send(&packet.PrimitiveShapes{Shapes: []p.PrimitiveShape{*shape}})
}
func (a *actors) clearDisplay(id uint64) {
	a.send(&packet.PrimitiveShapes{Shapes: []p.PrimitiveShape{{NetworkID: id, ExtraShapeData: &p.LastShape{}}}})
}
