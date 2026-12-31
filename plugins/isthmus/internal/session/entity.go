package session

import (
	"math"
	"math/rand/v2"
	"sync"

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
	translation                       mgl32.Vec3
	identifier                        string
	hurt, visible, player             bool
	metadata, moved, teleport, ground bool
	equipment                         *entity.Equipment
	effects                           uint64
	leash                             int64
	health, maxHealth                 float32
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
	camera       spectatorView
	drive        driveInput
	predictions  map[*actor]*prediction
	hook         *actor
	jumpLocked   bool
	remountTicks int
	rowTick      bool
	*session
	releaseSneak             int
	lastInput                java.PlayerInput
	ids                      entity.Tracker
	all                      map[int32]*actor
	owners                   map[uuid.UUID]int64
	frames                   map[model.BlockPos]*actor
	dirty                    map[*actor]bool
	removals                 map[int64]bool
	dragons, boats           map[*actor]bool
	gameTime                 int64
	attacks, uses, particles *rate.Limiter
	sneaking                 bool
	jumpTicks                int
	paddles                  [2]bool
}

func newActors(s *session) *actors {
	return &actors{
		predictions: make(map[*actor]*prediction),
		removals:    make(map[int64]bool),
		session:     s, ids: entity.SessionTracker(),
		all: make(map[int32]*actor), owners: make(map[uuid.UUID]int64),
		frames: make(map[model.BlockPos]*actor), dirty: make(map[*actor]bool),
		dragons: make(map[*actor]bool), boats: make(map[*actor]bool),
		attacks: rate.NewLimiter(20, 6), uses: rate.NewLimiter(20, 8), particles: rate.NewLimiter(300, 96),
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
		on(s, func(e java.Velocity) {
			if v := a.all[e.EntityID]; v != nil && !v.player {
				v.motion.Velocity = vector(e.Velocity)
				if q := a.predictions[v]; q != nil {
					q.ticks = 0
					if q.hover > 0 {
						v.motion.Velocity = mgl32.Vec3{}
					}
				}
				if v.visible {
					v.velocity = true
					a.dirty[v] = true
				}
			}
		})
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
	a.sneaking = false
	a.releaseSneak = 0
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
	if len(a.removals) >= entity.MaxTracked || !a.bed.Backlogged() {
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

func (a *actors) move(e java.EntityMove) {
	v := a.all[e.EntityID]
	if v == nil || v.player {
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

func (a *actors) flush() {
	a.gameTime++
	a.vehicleTick()
	a.predict()
	if a.releaseSneak > 0 {
		a.releaseSneak--
		if a.releaseSneak == 0 {
			a.forward(a.java.Input(a.lastInput))
		}
	}
	a.flushPending(a.bed.Backlogged)
	a.cameraTick()
	for v := range a.dragons {
		if a.bed.Backlogged() {
			break
		}
		if v.visible {
			a.dragonSounds(v)
			a.dragonTick(v)
		}
	}
}

func (a *actors) flushPending(backlogged func() bool) {
	// Local control and camera corrections must survive a busy send queue.
	for _, v := range []*actor{a.local, a.mount(), a.camera.target} {
		if a.dirty[v] {
			a.publishActor(v)
		}
	}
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
	// Leave dirty actors in place to merge further changes until there is room.
	for v := range a.dirty {
		if budget <= 0 || backlogged() {
			break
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
			v.moved = false
			v.velocity = false
		} else {
			a.send(&packet.SetActorData{EntityRuntimeID: v.Runtime, EntityMetadata: snap.Metadata, EntityProperties: snap.Properties})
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
		a.send(&packet.SetActorMotion{EntityRuntimeID: v.Runtime, Velocity: v.motion.Velocity})
		v.velocity = false
	}
	if len(v.pendingAttributes) > 0 {
		for i, attr := range v.pendingAttributes {
			if attr.Name == "minecraft:health" {
				v.pendingAttributes[i] = healthAttribute(v.health, v.maxHealth, v.Runtime == self)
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
		a.send(&packet.MoveActorDelta{EntityRuntimeID: v.Runtime, PositionX: p.Option(m.Position[0]), PositionY: p.Option(m.Position[1]), PositionZ: p.Option(m.Position[2]), RotationX: p.Option(m.Pitch), RotationY: p.Option(m.Yaw), RotationYHead: p.Option(m.HeadYaw), OnGround: v.ground, ForceMove: v.teleport, ForceMoveLocalEntity: v.teleport, Ticks: v.state.Type.Interpolation(v == a.mount())})
	}
	v.moved = false
	v.teleport = false
	a.linkIfReady(v)
	for _, rider := range v.riders {
		a.linkIfReady(rider)
	}
	for id, pk := range v.pendingEffects {
		a.send(pk)
		v.effects |= 1 << id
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
		a.send(&packet.PlaySound{SoundName: "mob.enderdragon." + name, Position: v.motion.Position, Volume: volume, Pitch: .8 + rand.Float32()*.3, LoopCount: -1})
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
