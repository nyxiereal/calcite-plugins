package world

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// DimensionID uses the skybox for custom dimensions.
func DimensionID(dim model.Dimension) int32 {
	id := nativeDimension(dim)
	if id == 1 && dim.NetherRoof {
		return 2
	}
	return id
}

func nativeDimension(dim model.Dimension) int32 {
	switch dim.Name {
	case "minecraft:overworld":
		return 0
	case "minecraft:the_nether":
		return 1
	case "minecraft:the_end":
		return 2
	}
	switch dim.Skybox {
	case "none":
		return 1
	case "end":
		return 2
	default:
		return 0
	}
}

type bounds struct {
	minY, maxY int32
	biome      uint32
}

func limits(dim model.Dimension) bounds {
	switch nativeDimension(dim) {
	case 1:
		if dim.NetherRoof {
			return bounds{0, 256, 8}
		}
		return bounds{0, 128, 8}
	case 2:
		return bounds{0, 256, 9}
	default:
		lo, hi := dim.Overworld.MinY, dim.Overworld.MaxY
		return bounds{max(-512, min(-64, lo)) &^ 15, min(512, max(320, hi)) &^ 15, 1}
	}
}

// DimensionData extends only the Overworld. The client fixes its range before StartGame.
func DimensionData(height model.HeightRange) []protocol.DimensionDefinition {
	b := limits(model.Dimension{Overworld: height})
	if b.minY == -64 && b.maxY == 320 {
		return nil
	}
	return []protocol.DimensionDefinition{{Name: "minecraft:overworld", MinimumY: b.minY, HeightRange: b.maxY - b.minY, Generator: protocol.GeneratorVoid, DimensionType: 3, CloudHeight: 192, RenderClouds: true}}
}

func (b bounds) contains(dim model.Dimension, y int32) bool {
	return y >= b.minY && y < b.maxY && y >= dim.MinY && int64(y)-int64(dim.MinY) < int64(dim.Height)
}

func (m networkMode) layers(id uint32) (uint32, uint32) {
	s := lookup(id)
	if s.wet() {
		return m.id(s.rid), m.water()
	}
	return m.id(s.rid), m.air()
}

// BlockUpdate always replaces both layers to clear any previous water.
func BlockUpdate(change model.BlockChange, dim model.Dimension) []packet.Packet {
	return mode.blockUpdate(change, dim)
}

func (m networkMode) blockUpdate(change model.BlockChange, dim model.Dimension) []packet.Packet {
	p := change.Pos
	if !limits(dim).contains(dim, p.Y) {
		return nil
	}
	pos := protocol.BlockPos{p.X, p.Y, p.Z}
	primary, extra := m.layers(change.State)
	result := []packet.Packet{
		&packet.UpdateBlock{Position: pos, NewBlockRuntimeID: primary, Flags: packet.BlockUpdateNetwork},
		&packet.UpdateBlock{Position: pos, NewBlockRuntimeID: extra, Flags: packet.BlockUpdateNetwork, Layer: 1},
	}
	return m.appendActor(result, change)
}

// SectionUpdates batches consecutive changes by section in their original order.
func SectionUpdates(changes []model.BlockChange, dim model.Dimension) []packet.Packet {
	return mode.sectionUpdates(changes, dim)
}

func (m networkMode) sectionUpdates(changes []model.BlockChange, dim model.Dimension) []packet.Packet {
	b := limits(dim)
	var packets []packet.Packet
	var batch *packet.UpdateSubChunkBlocks
	var actors []packet.Packet
	for i, c := range changes {
		p := c.Pos
		if !b.contains(dim, p.Y) {
			continue
		}
		origin := protocol.BlockPos{p.X &^ 15, p.Y &^ 15, p.Z &^ 15}
		if batch == nil || batch.Position != origin || len(batch.Blocks) == model.SectionBlocks {
			packets = append(packets, actors...)
			actors = actors[:0]
			batch = &packet.UpdateSubChunkBlocks{Position: origin}
			size := min(len(changes)-i, model.SectionBlocks)
			if len(packets) > 0 {
				size = min(size, 16)
			}
			batch.Blocks = make([]protocol.BlockChangeEntry, 0, size)
			batch.Extra = make([]protocol.BlockChangeEntry, 0, size)
			packets = append(packets, batch)
		}
		primary, extra := m.layers(c.State)
		entry := protocol.BlockChangeEntry{BlockPos: protocol.BlockPos{p.X, p.Y, p.Z}, BlockRuntimeID: primary, Flags: packet.BlockUpdateNetwork}
		batch.Blocks = append(batch.Blocks, entry)
		entry.BlockRuntimeID = extra
		batch.Extra = append(batch.Extra, entry)
		actors = m.appendActor(actors, c)
	}
	return append(packets, actors...)
}

func (m networkMode) appendActor(packets []packet.Packet, c model.BlockChange) []packet.Packet {
	if idx := lookup(c.State).actor; idx != 0 {
		if pk := actorPacket(c.Pos, facts.Actors[idx], nil, ActorHooks{}); pk != nil {
			// Bedrock refreshes the plant only after a neighbour update on the pot.
			if facts.Actors[idx].Kind == "flower_pot" {
				primary, _ := m.layers(c.State)
				packets = append(packets, &packet.UpdateBlock{Position: pk.Position, NewBlockRuntimeID: primary, Flags: packet.BlockUpdateNeighbours | packet.BlockUpdateNetwork | packet.BlockUpdatePriority})
			}
			packets = append(packets, pk)
		}
	}
	return packets
}
