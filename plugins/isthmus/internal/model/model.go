// Package model holds the types the bridge's packages exchange. It imports none of them.
package model

import "github.com/google/uuid"

// SectionBlocks is the number of blocks in one 16x16x16 section.
const SectionBlocks = 4096

// Vec3 is a position in blocks. Java positions are at the player's feet.
type Vec3 struct{ X, Y, Z float64 }

// Rotation is in degrees, with Java's meaning of yaw and pitch.
type Rotation struct{ Yaw, Pitch float32 }

// ChunkPos is a column's position in chunks.
type ChunkPos struct{ X, Z int32 }

// BlockPos is a block's position in the world.
type BlockPos struct{ X, Y, Z int32 }

// Property holds a Java profile property, including its original signature when present.
type Property struct{ Name, Value, Signature string }

// Identity describes a Bedrock login. Only Xbox-authenticated logins are verified.
type Identity struct {
	Verified bool
	XUID     uint64
	Gamertag string
	// UUID and Name are the Java profile. They match Floodgate's, so existing players keep their data.
	UUID       uuid.UUID
	Name       string
	Properties []Property
	// Address is the player's IP address, without a port.
	Address string
}

// HeightRange includes MinY and excludes MaxY.
type HeightRange struct{ MinY, MaxY int32 }

// Dimension describes the Java dimension a player is in.
type Dimension struct {
	Overworld  HeightRange // Bounds agreed before Bedrock StartGame. MaxY is exclusive.
	NetherRoof bool        // Map Nether terrain to the Bedrock End so Y 128 through 255 are available.
	Name       string      // such as "minecraft:overworld"
	MinY       int32
	Height     int32
	// Skybox is the dimension type's skybox: "overworld", "none" (as in the Nether) or "end". Empty if unknown.
	Skybox string
}

// Section holds Java's 16x16x16 block and biome IDs, indexed y<<8|z<<4|x.
// The receiver of a Column owns its sections and may edit them in place.
type Section struct {
	Blocks, Biomes Palette
}

// Biome samples the centre of a 4x4x4 Bedrock biome cell, indexed y<<4|z<<2|x.
func (s *Section) Biome(i int) uint32 {
	return s.Biomes.At((i>>4)<<10 | (i&12)<<4 | (i&3)<<2 | 0x222)
}

// Column is a decoded Java chunk. Sections run upwards from Dimension.MinY.
type Column struct {
	Pos           ChunkPos
	Sections      []Section
	BlockEntities []BlockEntity
}

// BlockEntity is a chest, sign, head or other block with data of its own.
type BlockEntity struct {
	Pos  BlockPos
	Type uint32 // Java's block entity type ID
	NBT  []byte // Java's network NBT as received, already checked for size and depth
}

// BlockChange is one changed block, with its Java state ID.
type BlockChange struct {
	Pos   BlockPos
	State uint32
}

type JukeboxSong struct {
	Sound       string
	Description any
}

type BiomeClimate struct {
	Temperature, Downfall float32
	Rain                  bool
	Water                 int32 // ARGB, zero when the Java registry omitted a colour.
}

// Registries holds what Java's configuration phase says about the IDs in a Column. Block state IDs are
// fixed by the Java version, biome IDs are not.
type Registries struct {
	Overworld    HeightRange // Union of Java dimension types with an Overworld sky.
	Jukebox      []JukeboxSong
	Biomes       []string // name by ID
	Climates     map[uint32]BiomeClimate
	CustomBiomes map[uint32]uint16 // Java ID to a biome announced to this Bedrock client.
	// Names lists every synchronised registry's entries by ID, such as Names["minecraft:cat_variant"].
	Names map[string][]string
	// Tags holds registry IDs by registry and tag, such as Tags["minecraft:block"]["minecraft:logs"].
	// A tag update during play comes as a new map, so a map is never changed once sent.
	Tags map[string]map[string][]int32
}
