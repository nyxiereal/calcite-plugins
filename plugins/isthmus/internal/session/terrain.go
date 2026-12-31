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
	replay            []model.ChunkPos
	columns           map[model.ChunkPos]*model.Column
	center            model.ChunkPos
	radius, requested int
	dimension         int32
	screen            uint32
}

func init() {
	register(func(s *session) {
		t := &s.terrain
		t.columns = make(map[model.ChunkPos]*model.Column)
		on(s, func(r worldReset) {
			t.replay = nil
			if !r.KeepTerrain {
				clear(t.columns)
			}
		})
		on(s, func(tick) {
			// Large views can exceed the transport queue if resent in one burst.
			for range min(8, len(t.replay)) {
				pos := t.replay[0]
				t.replay = t.replay[1:]
				if col := t.columns[pos]; col != nil {
					s.send(s.encodeColumn(*col))
				}
			}
		})
		on(s, func(e java.Chunk) {
			pos := e.Column.Pos
			if !t.inView(pos) {
				return
			}
			s.send(s.encodeColumn(*e.Column))
			t.columns[pos] = e.Column
			if !s.ready && pos == chunkOf(s.pos.Pos) {
				s.finishSpawn()
			}
		})
		on(s, func(e java.Unload) { delete(t.columns, e.Pos) })
		on(s, func(e java.Blocks) {
			for _, c := range e.Changes {
				s.invalidateActor(c)
				t.set(c, s.joined.Dimension.MinY)
			}
			e.Changes = s.visibleChanges(e.Changes)
			if len(e.Changes) == 0 {
				return
			}
			if len(e.Changes) == 1 {
				s.send(s.blockUpdates(e.Changes[0])...)
			} else {
				s.send(world.SectionUpdates(e.Changes, s.joined.Dimension)...)
			}
		})
		on(s, func(e java.ViewCenter) {
			t.center = e.Pos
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
	r := int64(t.radius + 2)
	dx, dz := int64(p.X)-int64(t.center.X), int64(p.Z)-int64(t.center.Z)
	return dx >= -r && dx <= r && dz >= -r && dz <= r
}

func (s *session) publish() {
	t := &s.terrain
	for p := range t.columns {
		if !t.inView(p) {
			delete(t.columns, p)
		}
	}
	pos := protocol.BlockPos{t.center.X*16 + 8, int32(math.Floor(s.pos.Pos.Y)), t.center.Z*16 + 8}
	s.send(&packet.NetworkChunkPublisherUpdate{Position: pos, Radius: uint32(bedrock.PublisherRadius(t.radius)) * 16})
}

func (s *session) resize() {
	t := &s.terrain
	t.radius = max(2, min(t.requested, int(s.joined.ViewDistance)))
	s.send(&packet.ChunkRadiusUpdated{ChunkRadius: bedrock.PublisherRadius(t.radius)})
	s.publish()
}

func (s *session) enterWorld() {
	t := &s.terrain
	dim := world.DimensionID(s.joined.Dimension)
	t.center = chunkOf(s.pos.Pos)
	pos := eyes(s.pos.Pos)
	mode := bedrockMode(s.joined.GameMode)
	if !s.started {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		t.radius = max(2, min(s.config.ViewDistance, int(s.joined.ViewDistance)))
		s.err = s.bed.StartJavaGame(ctx, minecraft.GameData{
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
		s.send(world.BiomeDefinitions(), entity.ActorIdentifiers())
		s.forward(s.java.Settings(s.locale, t.radius))
	} else {
		if dim == t.dimension {
			interim := int32(1)
			if dim == 1 {
				interim = 0
			}
			s.changeDimension(interim)
		}
		s.changeDimension(dim)
		s.send(&packet.SetPlayerGameType{GameType: mode})
	}
	t.dimension = dim
	// A real client can crash when opening its inventory before the creative list arrives.
	s.dispatch(worldStarted{})
	s.publish()
	// A same-world respawn can reuse columns that Java never unloads.
	if col := t.columns[t.center]; col != nil {
		s.send(s.encodeColumn(*col))
		s.finishSpawn()
		for p := range t.columns {
			if p != t.center {
				t.replay = append(t.replay, p)
			}
		}
	}
}

func (s *session) changeDimension(dim int32) {
	s.terrain.screen++
	s.send(&packet.ChangeDimension{Dimension: dim, Position: eyes(s.pos.Pos), Respawn: s.dead, LoadingScreenID: protocol.Option(s.terrain.screen)})
	s.send(&packet.StopSound{StopAll: true})
	// Even the temporary dimension needs sections before the client can respawn.
	// Send full air columns so no fake block update can survive a delayed chunk.
	target := model.Dimension{Name: [3]string{"minecraft:overworld", "minecraft:the_nether", "minecraft:the_end"}[dim]}
	center := s.terrain.center
	for x := int32(-3); x <= 3; x++ {
		for z := int32(-3); z <= 3; z++ {
			s.send(world.Empty(model.ChunkPos{X: center.X + x, Z: center.Z + z}, target))
		}
	}
	s.send(&packet.PlayerAction{EntityRuntimeID: self, ActionType: protocol.PlayerActionDimensionChangeDone})
}

func (s *session) finishSpawn() {
	if s.err != nil {
		return
	}
	if !s.spawned {
		s.err = s.bed.Spawn()
		s.send(&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: []protocol.Attribute{attr("movement", .1, 1024, .1)}})
		s.spawned = true
	} else {
		if s.dead {
			s.send(&packet.Respawn{EntityRuntimeID: self, State: packet.RespawnStateReadyToSpawn, Position: eyes(s.pos.Pos)})
		}
		s.send(&packet.PlayStatus{Status: packet.PlayStatusPlayerSpawn})
	}
	if s.err != nil {
		return
	}
	s.ready, s.dead = true, false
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
