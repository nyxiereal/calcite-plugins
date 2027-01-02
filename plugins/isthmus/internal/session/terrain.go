package session

import (
	"context"
	"math"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type terrain struct {
	biomes            world.BiomePalette
	respawnInPlace    bool
	respawning        bool
	holdDeath         bool
	overworld         model.HeightRange
	replay            map[model.ChunkPos]bool // true if replacing a column already sent
	pendingBlocks     map[model.BlockPos]uint32
	order             []model.ChunkPos
	batches           int
	pressured         bool
	columns           map[model.ChunkPos]*model.Column
	center            model.ChunkPos
	radius, requested int
	dimension         int32
	netherFog         bool
	screen            uint32
}

func init() {
	register(func(s *session) {
		t := &s.terrain
		t.columns = make(map[model.ChunkPos]*model.Column)
		on(s, func(java.Joined) {
			if t.biomes.Reconcile(&s.joined.Registries) && s.started {
				s.send(t.biomes.Definitions())
			}
		})
		t.replay = make(map[model.ChunkPos]bool)
		t.pendingBlocks = make(map[model.BlockPos]uint32)
		on(s, func(r worldReset) {
			t.respawnInPlace = r.RespawnInPlace
			t.respawning, t.holdDeath = false, false
			t.order = t.order[:0]
			clear(t.pendingBlocks)
			if r.RespawnInPlace {
				return
			}
			clear(t.replay)
			if !r.KeepTerrain {
				clear(t.columns)
			}
		})
		on(s, func(java.Respawn) { t.respawning = s.dead })
		on(s, func(java.Reconfiguring) { t.batches = 0; t.pressured = false })
		on(s, func(java.ChunkBatch) { t.batches++ })
		on(s, s.queueColumn)
		on(s, func(e java.Position) {
			// A second position during loading can land on ground already sent.
			pos := chunkOf(e.Pos)
			if _, queued := t.replay[pos]; !s.ready && !queued && t.columns[pos] != nil {
				s.finishSpawn()
			}
		})
		on(s, s.unloadColumn)
		on(s, func(e java.SpawnPosition) {
			dim := model.Dimension{Name: e.Dimension, NetherRoof: s.config.NetherRoofWorkaround}
			if e.Dimension == s.joined.Dimension.Name {
				dim = s.joined.Dimension
			}
			pos := bedPos(e.Pos)
			s.send(&packet.SetSpawnPosition{SpawnType: packet.SpawnTypeWorld, Position: pos, SpawnPosition: pos, Dimension: world.DimensionID(dim)})
		})
		on(s, func(e java.Blocks) {
			// Java repeats unchanged blocks around every click. By the time the client hears that, it may have placed
			// a block there, and would remove it again. blockActions undoes the predictions that Java refuses.
			changed := make([]model.BlockChange, 0, len(e.Changes))
			for _, c := range e.Changes {
				s.invalidateActor(c)
				if old, ok := s.block(c.Pos); ok && old == c.State {
					continue
				}
				t.set(c, s.joined.Dimension.MinY)
				changed = append(changed, c)
			}
			changes := s.visibleChanges(changed)
			if len(changes) == 0 {
				return
			}
			backlogged := s.backlogged()
			var immediate []model.BlockChange
			for _, c := range changes {
				cp := model.ChunkPos{X: c.Pos.X >> 4, Z: c.Pos.Z >> 4}
				if _, queued := t.replay[cp]; queued {
					// The queued column already has c.State via t.set and will carry it on send.
					delete(t.pendingBlocks, c.Pos)
					continue
				}
				if backlogged && len(t.pendingBlocks) < 4096 && !inReach(s.pos.Pos, c.Pos, 8) {
					if t.pendingBlocks == nil {
						t.pendingBlocks = make(map[model.BlockPos]uint32)
					}
					t.pendingBlocks[c.Pos] = c.State
					continue
				}
				delete(t.pendingBlocks, c.Pos)
				immediate = append(immediate, c)
			}
			if len(immediate) == 0 {
				return
			}
			if len(immediate) == 1 {
				s.send(s.blockUpdates(immediate[0])...)
			} else {
				s.send(world.SectionUpdates(immediate, s.joined.Dimension)...)
			}
		})
		on(s, func(e java.ViewCenter) {
			t.centerOn(e.Pos)
			s.publish()
		})
		on(s, func(e java.ViewDistance) {
			s.joined.ViewDistance = e.Distance
			s.resize()
		})
		on(s, func(p *packet.RequestChunkRadius) {
			t.requested = max(2, min(s.config.ViewDistance, int(p.ChunkRadius)))
			s.resize()
			s.forward(s.java.Settings(s.locale, t.requested))
		})
	})
}

func chunkOf(v model.Vec3) model.ChunkPos {
	return model.ChunkPos{X: int32(math.Floor(v.X)) >> 4, Z: int32(math.Floor(v.Z)) >> 4}
}

func (t *terrain) inView(p model.ChunkPos) bool {
	// Calcite sends one extra ring for the edges of the view.
	return t.within(p, t.radius+2)
}

func (t *terrain) within(p model.ChunkPos, radius int) bool {
	r := int64(radius)
	dx, dz := int64(p.X)-int64(t.center.X), int64(p.Z)-int64(t.center.Z)
	return dx >= -r && dx <= r && dz >= -r && dz <= r
}

func (t *terrain) centerOn(pos model.ChunkPos) {
	if t.center == pos {
		return
	}
	t.center = pos
	t.order = t.order[:0]
	for p := range t.columns {
		if !t.inView(p) {
			delete(t.columns, p)
			delete(t.replay, p)
			t.clearPendingBlocks(p)
		}
	}
}

func (s *session) publish() {
	t := &s.terrain
	pos := protocol.BlockPos{t.center.X*16 + 8, int32(math.Floor(s.pos.Pos.Y)), t.center.Z*16 + 8}
	s.send(&packet.NetworkChunkPublisherUpdate{Position: pos, Radius: uint32(bedrock.PublisherRadius(t.radius)) * 16})
}

func (s *session) resize() {
	t := &s.terrain
	previous := t.radius
	t.radius = max(2, min(t.requested, int(s.joined.ViewDistance)))
	// Java may coalesce rapid settings changes and never resend the outer ring.
	if t.radius > previous {
		for p := range t.columns {
			if _, queued := t.replay[p]; !queued && t.inView(p) && !t.within(p, previous) {
				t.replay[p] = true
			}
		}
		t.order = t.order[:0]
	}
	s.send(&packet.ChunkRadiusUpdated{ChunkRadius: bedrock.PublisherRadius(t.radius)})
	s.publish()
}

func (s *session) enterWorld() {
	t := &s.terrain
	dim := world.DimensionID(s.joined.Dimension)
	t.centerOn(chunkOf(s.pos.Pos))
	pos := eyes(s.pos.Pos)
	mode := bedrockMode(s.joined.GameMode)
	// A fake dimension switch closes an existing death screen. Keep it
	// open while Java restores the same world after a crash.
	t.holdDeath = s.spawned && s.dead && !t.respawning && dim == t.dimension
	if t.holdDeath {
		s.dispatch(worldStarted{})
		s.publish()
		return
	}
	if t.respawnInPlace {
		// The client still has the world. Only wait if the new ground has yet to reach it.
		s.send(&packet.SetPlayerGameType{GameType: mode})
		s.publish()
		return
	}
	if !s.started {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		t.radius = max(2, min(s.config.ViewDistance, int(s.joined.ViewDistance)))
		s.err = s.bed.StartJavaGame(ctx, minecraft.GameData{
			Dimensions:      world.DimensionData(t.overworld),
			EntityRuntimeID: self, EntityUniqueID: self, WorldName: s.config.MOTD, LevelID: s.joined.Dimension.Name,
			WorldGameMode: mode, PlayerGameMode: mode, PlayerPermissions: packet.PermissionLevelMember, Difficulty: 2,
			PlayerPosition: pos, Pitch: s.pos.Rotation.Pitch, Yaw: s.pos.Rotation.Yaw, Dimension: dim, ChunkRadius: int32(t.radius),
			WorldSpawn:                   protocol.BlockPos{int32(math.Floor(s.pos.Pos.X)), int32(math.Floor(s.pos.Pos.Y)), int32(math.Floor(s.pos.Pos.Z))},
			ServerAuthoritativeInventory: true, PlayerMovementSettings: protocol.PlayerMovementSettings{ServerAuthoritativeBlockBreaking: true},
			UseBlockNetworkIDHashes: world.UseBlockNetworkIDHashes, CustomBlocks: world.StartGameBlocks(), Items: items.Registry(), VoxelShapes: world.VoxelShapes(),
			GameRules: []protocol.GameRule{{Name: "naturalregeneration", Value: false}},
		}, entity.PropertySchemas())
		if s.err != nil {
			return
		}
		s.started = true
		t.radius = max(2, s.bed.ChunkRadius())
		t.requested = t.radius
		s.input = make(chan packet.Packet, 16)
		go s.readBedrock()
		s.send(t.biomes.Definitions(), entity.ActorIdentifiers())
		s.forward(s.java.Settings(s.locale, t.radius))
	} else {
		if dim == t.dimension {
			interim := int32(1)
			if s.config.NetherRoofWorkaround {
				if dim == 0 {
					interim = 2
				} else {
					interim = 0
				}
			} else if dim != 0 {
				interim = 0
			}
			s.changeDimension(interim)
		}
		s.changeDimension(dim)
		s.send(&packet.SetPlayerGameType{GameType: mode})
	}
	t.dimension = dim
	native := s.joined.Dimension
	native.NetherRoof = false
	fog := s.config.NetherRoofWorkaround && world.DimensionID(native) == 1
	if fog || t.netherFog {
		var stack []string
		if fog {
			stack = []string{"minecraft:fog_hell"}
		}
		s.send(&packet.PlayerFog{Stack: stack})
		t.netherFog = fog
	}
	// A real client can crash when opening its inventory before the creative list arrives.
	s.dispatch(worldStarted{})
	s.publish()
	// A same-world respawn can reuse columns that Java never unloads.
	for p := range t.columns {
		t.replay[p] = false
	}
	if t.columns[t.center] != nil && !s.backlogged() {
		s.sendColumn(t.center)
	}
}

func (s *session) changeDimension(dim int32) {
	s.terrain.screen++
	s.send(&packet.ChangeDimension{Dimension: dim, Position: eyes(s.pos.Pos), Respawn: s.terrain.respawning, LoadingScreenID: protocol.Option(s.terrain.screen)})
	s.send(&packet.StopSound{StopAll: true})
	s.placeholderTerrain(dim)
	s.send(&packet.PlayerAction{EntityRuntimeID: self, ActionType: protocol.PlayerActionDimensionChangeDone})
}

func (s *session) placeholderTerrain(dim int32) {
	// Even the temporary dimension needs sections before the client can respawn.
	// Send full air columns so no fake block update can survive a delayed chunk.
	target := model.Dimension{Overworld: s.terrain.overworld, Name: [3]string{"minecraft:overworld", "minecraft:the_nether", "minecraft:the_end"}[dim]}
	center := s.terrain.center
	for x := int32(-3); x <= 3; x++ {
		for z := int32(-3); z <= 3; z++ {
			s.send(world.Empty(model.ChunkPos{X: center.X + x, Z: center.Z + z}, target))
		}
	}
}

func (s *session) initialSpawn() {
	s.err = s.bed.Spawn()
	s.send(&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: []protocol.Attribute{attr("movement", .1, 1024, .1)}})
	s.spawned = s.err == nil
}

func (s *session) finishSpawn() {
	if s.err != nil {
		return
	}
	if !s.spawned {
		s.initialSpawn()
	} else if s.terrain.respawnInPlace {
		s.terrain.respawnInPlace = false
		move := movePlayer(self, s.pos, s.pos.Rotation.Yaw, false, false)
		move.Mode = packet.MoveModeReset
		s.send(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: move.Position}, move)
	} else if !s.terrain.holdDeath {
		if s.terrain.respawning {
			s.send(&packet.Respawn{EntityRuntimeID: self, State: packet.RespawnStateReadyToSpawn, Position: eyes(s.pos.Pos)})
		}
		s.send(&packet.PlayStatus{Status: packet.PlayStatusPlayerSpawn})
	}
	if s.err != nil {
		return
	}
	s.ready, s.terrain.respawning = true, false
	s.forward(s.java.PlayerLoaded())
	s.dispatch(spawned{})
}

func (t *terrain) section(p model.BlockPos, minY int32) (*model.Section, int) {
	col := t.columns[model.ChunkPos{X: p.X >> 4, Z: p.Z >> 4}]
	i := (int64(p.Y) - int64(minY)) >> 4
	if col == nil || i < 0 || i >= int64(len(col.Sections)) {
		return nil, 0
	}
	return &col.Sections[i], int((p.Y&15)<<8 | (p.Z&15)<<4 | p.X&15)
}

func (t *terrain) set(c model.BlockChange, minY int32) {
	section, i := t.section(c.Pos, minY)
	if section == nil {
		return
	}
	section.Blocks.Set(i, c.State)
}

func (s *session) block(pos model.BlockPos) (uint32, bool) {
	section, i := s.terrain.section(pos, s.joined.Dimension.MinY)
	if section == nil {
		return 0, false
	}
	return section.Blocks.At(i), true
}
