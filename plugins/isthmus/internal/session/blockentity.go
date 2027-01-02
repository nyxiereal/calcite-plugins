package session

import (
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/heads"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (s *session) encodeColumn(col model.Column) *packet.LevelChunk {
	return world.EncodeWithActors(col, s.joined.Dimension, s.joined.Registries, s.actorHooks())
}

type actorOwner struct {
	id     uuid.UUID
	unique int64
}

func profileUUID(parts [4]int32) (id uuid.UUID) {
	for i, v := range parts {
		binary.BigEndian.PutUint32(id[i*4:], uint32(v))
	}
	return id
}

func (s *session) actorHooks() world.ActorHooks {
	return world.ActorHooks{
		Render: s.language.Plain,
		EntityID: func(parts [4]int32) (int64, bool) {
			q := actorOwner{id: profileUUID(parts)}
			s.dispatch(&q)
			return q.unique, q.unique != 0
		},
		SpawnEntity: func(name string) (string, float32, float32) {
			for i := range entity.TypeCount {
				typ, _ := entity.Lookup(i)
				if typ.Java == name {
					return typ.Bedrock, typ.Width, typ.Height
				}
			}
			return "", 0, 0
		},
		Item: s.itemContext().ActorItem,
		Skull: func(pos model.BlockPos, profile map[string]any) {
			p := skullProfile{pos: pos, texture: heads.Textures(profile)}
			if parts, ok := profile["id"].([]int32); ok && len(parts) == 4 {
				p.owner = profileUUID([4]int32(parts))
			}
			s.dispatch(p)
		},
	}
}

func init() {
	register(func(s *session) {
		on(s, s.updateActor)
		lids := make(openLids)
		on(s, func(e java.BlockEvent) { s.blockEvent(e, lids) })
		on(s, func(worldReset) { clear(lids) })
		on(s, func(e java.Unload) { lids.forget(e.Pos) })
		on(s, func(e java.Chunk) { lids.forget(e.Column.Pos) })
		on(s, func(e java.Blocks) {
			for _, c := range e.Changes {
				if id, ok := lids[c.Pos]; ok && world.Info(c.State).BlockID != id {
					delete(lids, c.Pos)
				}
				if strings.HasSuffix(world.Info(c.State).Name, "_door") && world.Property(c.State, "half") == "upper" {
					s.updateDoor(c)
				}
			}
		})
		var editor *java.OpenSignEditor
		on(s, func(worldReset) { editor = nil })
		on(s, func(e java.OpenSignEditor) {
			editor = &e
			s.send(&packet.OpenSign{Position: bedPos(e.Pos), FrontSide: e.Front})
		})
		on(s, func(p *packet.BlockActorData) {
			if editor == nil || s.dead || javaPos(p.Position) != editor.Pos {
				return
			}
			e := *editor
			editor = nil
			eye := s.pos.Pos
			eye.Y += 1.62
			state, ok := s.block(e.Pos)
			if !ok || !inReach(eye, e.Pos, 6) || !strings.HasSuffix(world.Info(state).Name, "_sign") {
				return
			}
			if lines, ok := signLines(p.NBTData, e.Front); ok {
				hanging := strings.HasSuffix(world.Info(state).Name, "_hanging_sign")
				s.forward(s.java.SignUpdate(e.Pos, e.Front, world.WrapSign(lines, hanging)))
			}
		})
	})
}

// Only the side opened by Java is writable. Never forward client-supplied actor NBT.
func signLines(tag map[string]any, front bool) ([4]string, bool) {
	var lines [4]string
	side := "BackText"
	if front {
		side = "FrontText"
	}
	data, _ := tag[side].(map[string]any)
	text, ok := data["Text"].(string)
	if !ok || len(text) > 4*384*3+3 || !utf8.ValidString(text) {
		return lines, false
	}
	for i, line := range strings.SplitN(text, "\n", 5) {
		if i == 4 {
			break
		}
		var plain strings.Builder
		format := false
		units := 0
		for _, r := range line {
			if format {
				format = false
				continue
			}
			if r == '§' {
				format = true
				continue
			}
			if r < 32 || r == 127 {
				continue
			}
			units++
			if r > 0xffff {
				units++
			}
			if units > 384 {
				return lines, false
			}
			plain.WriteRune(r)
		}
		lines[i] = plain.String()
	}
	return lines, true
}

func (s *session) updateActor(e java.BlockEntityUpdate) {
	be := e.Entity
	state, ok := s.block(be.Pos)
	if !ok {
		return
	}
	p := world.BlockEntityData(be, state, s.joined.Dimension, s.actorHooks())
	if p == nil {
		return
	}
	// Bedrock keeps stale spawner previews and structure outlines until the block changes.
	n := p.NBTData
	clearSpawner := n["id"] == "MobSpawner" && n["EntityIdentifier"] == nil
	clearOutline := n["id"] == "StructureBlock" && (n["xStructureSize"] == nil || n["xStructureSize"] == int32(0) && n["yStructureSize"] == int32(0) && n["zStructureSize"] == int32(0))
	if clearSpawner || clearOutline {
		for _, id := range []uint32{0, state} {
			s.send(&packet.UpdateBlock{Position: p.Position, NewBlockRuntimeID: world.NetworkID(id), Flags: packet.BlockUpdateNetwork})
		}
	}
	if _, waits := s.terrain.pendingBlocks[be.Pos]; waits {
		// Bedrock drops this data while it still shows the old block.
		delete(s.terrain.pendingBlocks, be.Pos)
		s.send(s.blockUpdates(model.BlockChange{Pos: be.Pos, State: state})...)
	}
	if !s.readingLectern(be.Pos) {
		s.send(p)
	}
	col := s.terrain.columns[model.ChunkPos{X: be.Pos.X >> 4, Z: be.Pos.Z >> 4}]
	// Keep the latest actor for same-world respawns within the chunk encoder's budget.
	total := len(be.NBT)
	slot := len(col.BlockEntities)
	for i, old := range col.BlockEntities {
		if old.Pos == be.Pos {
			slot = i
		} else {
			total += len(old.NBT)
		}
	}
	if total > 1<<20 || slot >= 4096 {
		return
	}
	if slot == len(col.BlockEntities) {
		col.BlockEntities = append(col.BlockEntities, be)
	} else {
		col.BlockEntities[slot] = be
	}
}

// Bedrock reads the open bit from the lower half even for an upper-half click.
func (s *session) updateDoor(c model.BlockChange) {
	lower := adjacent(c.Pos, 0)
	old, ok := s.block(lower)
	if !ok || world.Info(old).BlockID != world.Info(c.State).BlockID || world.Property(old, "half") != "lower" {
		return
	}
	state := world.WithProperty(old, "open", world.Property(c.State, "open"))
	s.send(world.BlockUpdate(model.BlockChange{Pos: lower, State: state}, s.joined.Dimension)...)
}

type openLids map[model.BlockPos]int32

func (l openLids) forget(pos model.ChunkPos) {
	for at := range l {
		if at.X>>4 == pos.X && at.Z>>4 == pos.Z {
			delete(l, at)
		}
	}
}

func (s *session) blockEvent(e java.BlockEvent, lids openLids) {
	state, ok := s.block(e.Pos)
	info := world.Info(state)
	if !ok || info.BlockID != e.BlockID {
		return
	}
	if info.Name == "minecraft:decorated_pot" && e.Action == 1 && e.Param <= 1 {
		// Bedrock replaces the pot data when it receives a wobble. Preserve its sherds.
		for _, pk := range s.blockUpdates(model.BlockChange{Pos: e.Pos, State: state}) {
			if pot, ok := pk.(*packet.BlockActorData); ok {
				pot.NBTData["animation"] = byte(2 - e.Param)
				s.send(pot)
			}
		}
		return
	}
	if p := actorEvent(e, info.Name, state); p != nil {
		// Calcite recounts viewers and repeats the open event every five ticks.
		if lid, ok := p.(*packet.BlockEvent); ok && lid.EventType == packet.BlockEventChangeChestState && e.Action == 1 && (strings.HasSuffix(info.Name, "chest") || strings.HasSuffix(info.Name, "shulker_box")) {
			if e.Param == 0 {
				delete(lids, e.Pos)
			} else if lids[e.Pos] == e.BlockID {
				return
			} else if len(lids) < 512 {
				lids[e.Pos] = e.BlockID
			}
		}
		s.send(p)
	}
}

func actorEvent(e java.BlockEvent, name string, state uint32) packet.Packet {
	p := &packet.BlockEvent{Position: bedPos(e.Pos)}
	switch {
	case strings.HasSuffix(name, "_shulker_box"), name == "minecraft:shulker_box", name == "minecraft:chest", name == "minecraft:ender_chest", name == "minecraft:trapped_chest", strings.HasSuffix(name, "copper_chest"):
		p.EventType = packet.BlockEventChangeChestState
		if e.Param > 0 {
			p.EventData = 1
		}
	case name == "minecraft:note_block":
		note, _ := strconv.Atoi(world.ActorProperties(state)["note"])
		p.EventData = int32(note)
	case name == "minecraft:bell":
		if e.Param < 2 || e.Param > 5 {
			return nil
		}
		return actorData("Bell", e.Pos, map[string]any{"Ringing": byte(1), "Ticks": int32(0), "Direction": [6]int32{0, 0, 2, 0, 1, 3}[e.Param]})
	case name == "minecraft:end_gateway", name == "minecraft:spawner":
		p.EventType = 1
	default:
		return nil
	}
	return p
}

func actorData(name string, pos model.BlockPos, tag map[string]any) *packet.BlockActorData {
	tag["id"], tag["x"], tag["y"], tag["z"] = name, pos.X, pos.Y, pos.Z
	return &packet.BlockActorData{Position: bedPos(pos), NBTData: tag}
}

// A replacement must not inherit the previous sign text or skull texture.
func (s *session) invalidateActor(c model.BlockChange) {
	p := c.Pos
	col := s.terrain.columns[model.ChunkPos{X: p.X >> 4, Z: p.Z >> 4}]
	if col == nil || len(col.BlockEntities) == 0 {
		return
	}
	old, ok := s.block(p)
	if !ok || old == 0 || world.Info(old).BlockID == world.Info(c.State).BlockID {
		return
	}
	for i, be := range col.BlockEntities {
		if be.Pos == p {
			col.BlockEntities = slices.Delete(col.BlockEntities, i, i+1)
			return
		}
	}
}

func (s *session) blockUpdates(c model.BlockChange) []packet.Packet {
	packets := world.BlockUpdate(c, s.joined.Dimension)
	if len(packets) < 3 {
		return packets
	}
	col := s.terrain.columns[model.ChunkPos{X: c.Pos.X >> 4, Z: c.Pos.Z >> 4}]
	if col == nil {
		return packets
	}
	for _, be := range col.BlockEntities {
		if be.Pos == c.Pos {
			if actor := world.BlockEntityData(be, c.State, s.joined.Dimension, s.actorHooks()); actor != nil {
				packets[2] = actor
			}
			break
		}
	}
	return packets
}
