package session

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (s *session) mayEdit() bool {
	return !s.dead && s.permissions.level >= 2 && s.joined.GameMode == 1
}

func (s *session) editorAt(pos model.BlockPos) string {
	eye := s.pos.Pos
	eye.Y += 1.62
	if !s.mayEdit() || !inReach(eye, pos, 6) {
		return ""
	}
	if state, ok := s.block(pos); ok {
		return world.Info(state).Name
	}
	return ""
}

func (a *actors) commandCart(runtime uint64) (int32, bool) {
	if !a.mayEdit() {
		return 0, false
	}
	id, ok := a.ids.Java(runtime)
	v := a.all[id]
	return id, ok && v != nil && v.visible && v.state.Type.Java == "minecraft:command_block_minecart" && v.motion.Position.Sub(vector(a.pos.Pos)).LenSqr() <= 36
}

func (s *session) edited(err error) {
	if err != java.ErrInvalidEdit {
		s.forward(err)
	}
}

func (a *actors) installEditors() {
	s := a.session
	var command *model.BlockPos
	on(s, func(worldReset) { command = nil })
	on(s, func(e blockUsed) {
		command = nil
		if e.hand != 0 || a.sneaking || !s.mayEdit() {
			return
		}
		p := e.hit.Pos
		var typ byte
		switch s.editorAt(p) {
		case "minecraft:jigsaw":
			typ = protocol.ContainerTypeJigsawEditor
		case "minecraft:structure_block":
			typ = protocol.ContainerTypeStructureEditor
		case "minecraft:command_block", "minecraft:chain_command_block", "minecraft:repeating_command_block":
			// Wait for Java to supply the command text before opening the editor.
			command = &p
			return
		default:
			return
		}
		s.send(&packet.ContainerOpen{WindowID: 1, ContainerType: typ, ContainerPosition: bedPos(p), ContainerEntityUniqueID: -1})
	})
	on(s, func(e java.BlockEntityUpdate) {
		if command == nil || *command != e.Entity.Pos {
			return
		}
		command = nil
		switch s.editorAt(e.Entity.Pos) {
		case "minecraft:command_block", "minecraft:chain_command_block", "minecraft:repeating_command_block":
			s.send(&packet.ContainerOpen{WindowID: 1, ContainerType: protocol.ContainerTypeCommandBlock, ContainerPosition: bedPos(e.Entity.Pos), ContainerEntityUniqueID: -1})
		}
	})
	on(s, func(p *packet.CommandBlockUpdate) {
		if !p.Block {
			if id, ok := a.commandCart(p.MinecartEntityRuntimeID); ok {
				s.edited(s.java.CommandMinecart(id, p.Command, p.ShouldTrackOutput))
			}
			return
		}
		pos := javaPos(p.Position)
		switch s.editorAt(pos) {
		case "minecraft:command_block", "minecraft:chain_command_block", "minecraft:repeating_command_block":
			if p.Mode <= packet.CommandBlockChain {
				s.edited(s.java.CommandBlock(pos, p.Command, byte(2-p.Mode), p.ShouldTrackOutput, p.Conditional, !p.NeedsRedstone))
			}
		}
	})
	on(s, func(p *packet.BlockActorData) {
		pos := javaPos(p.Position)
		if p.NBTData["id"] != "JigsawBlock" || s.editorAt(pos) != "minecraft:jigsaw" {
			return
		}
		field := func(key string) string { v, _ := p.NBTData[key].(string); return v }
		s.edited(s.java.Jigsaw(pos, field("name"), field("target"), field("target_pool"), field("final_state"), field("joint")))
	})
	on(s, func(p *packet.StructureBlockUpdate) {
		if s.editorAt(javaPos(p.Position)) != "minecraft:structure_block" {
			return
		}
		if e, ok := structureEdit(p); ok {
			s.edited(s.java.StructureBlock(e))
		}
	})
	on(s, func(p *packet.StructureTemplateDataRequest) {
		pos := javaPos(p.Position)
		if s.editorAt(pos) != "minecraft:structure_block" {
			return
		}
		response := &packet.StructureTemplateDataResponse{ResponseType: packet.StructureTemplateResponseQuery}
		// A preview must never trigger a Java load. Use only a server-confirmed size.
		if p.RequestType == packet.StructureTemplateRequestQuerySavedStructure && p.StructureName != "" {
			state, _ := s.block(pos)
			for _, be := range s.terrain.columns[model.ChunkPos{X: pos.X >> 4, Z: pos.Z >> 4}].BlockEntities {
				if be.Pos != pos {
					continue
				}
				if data := world.BlockEntityData(be, state, s.joined.Dimension, world.ActorHooks{}); data != nil && data.NBTData["structureName"] == p.StructureName {
					response.StructureTemplate = structurePreview(data.NBTData)
					if response.StructureTemplate != nil {
						response.Success = true
						response.StructureName = p.StructureName
					}
				}
				break
			}
		}
		s.send(response)
	})
}

func structurePreview(tag map[string]any) map[string]any {
	size := make([]int32, 3)
	for i, key := range []string{"xStructureSize", "yStructureSize", "zStructureSize"} {
		n, _ := tag[key].(int32)
		if n <= 0 || n > 48 {
			return nil
		}
		size[i] = n
	}
	return map[string]any{"format_version": int32(1), "size": size, "structure_world_origin": []int32{0, 0, 0},
		"structure": map[string]any{"block_indices": [][]int32{{}, {}}, "palette": map[string]any{}, "entities": []map[string]any{}}}
}

func structureEdit(p *packet.StructureBlockUpdate) (java.StructureEdit, bool) {
	b := p.Settings
	if p.StructureBlockType < 0 || p.StructureBlockType > packet.StructureBlockCorner || b.Mirror > protocol.StructureMirrorZAxis || b.Rotation > 3 || b.IgnoreBlocks {
		return java.StructureEdit{}, false
	}
	for i, n := range b.Size {
		if n < 0 || n > 48 || b.Offset[i] < -96 || b.Offset[i] > 48 {
			return java.StructureEdit{}, false
		}
	}
	e := java.StructureEdit{Pos: javaPos(p.Position), Offset: javaPos(b.Offset), Size: javaPos(b.Size), Name: p.StructureName, Data: p.DataField,
		Mode: [4]byte{3, 0, 1, 2}[p.StructureBlockType], Mirror: [3]byte{0, 2, 1}[b.Mirror], Rotation: b.Rotation, Integrity: b.Integrity, Seed: int64(int32(b.Seed)), ShowBox: p.ShowBoundingBox, IgnoreEntities: b.IgnoreEntities}
	if p.ShouldTrigger && (p.StructureBlockType == packet.StructureBlockSave || p.StructureBlockType == packet.StructureBlockLoad) {
		e.Action = byte(p.StructureBlockType)
	}
	dx, dz := world.StructureOffset(e.Size.X, e.Size.Z, b.Mirror, b.Rotation)
	e.Offset.X -= dx
	e.Offset.Z -= dz
	return e, true
}
