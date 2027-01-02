// Package java connects one verified Bedrock player to Calcite over Java protocol 779.
package java

import (
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

// Events are sent as values. The receiver owns each Chunk.Column.
type Event interface{}

type DeathLocation struct {
	Dimension string
	Pos       model.BlockPos
}

// Joined also starts a fresh play session after Reconfiguring. Replace the old
// entity ID and registries, and call PlayerLoaded again once terrain is ready.
type Joined struct {
	LastDeath                      *DeathLocation
	ReducedDebug, ImmediateRespawn bool
	Sequence                       uint64
	EntityID                       int32
	Dimension                      model.Dimension
	Registries                     model.Registries
	GameMode, ViewDistance         int32
}
type Respawn struct {
	LastDeath *DeathLocation
	Sequence  uint64
	Dimension model.Dimension
	GameMode  int32
	KeepData  byte
}
type Reconfiguring struct{}
type Chunk struct{ Column *model.Column }
type Unload struct{ Pos model.ChunkPos }
type ViewCenter struct{ Pos model.ChunkPos }
type ViewDistance struct{ Distance int32 }
type BlockEntityUpdate struct{ Entity model.BlockEntity }
type Blocks struct{ Changes []model.BlockChange }

// Position and Rotation are absolute. The client has already confirmed the teleport.
type Position struct {
	Sequence uint64
	Velocity model.Vec3
	Pos      model.Vec3
	Rotation model.Rotation
}
type Health struct {
	Health     float32
	Food       int32
	Saturation float32
}
type Death struct {
	EntityID int32
	Message  string
}
type GameMode struct{ Mode int32 }
type Abilities struct {
	Invulnerable, Flying, MayFly, InstantBuild bool
	FlyingSpeed, WalkingSpeed                  float32
}
type Time struct {
	GameTime int64
	Clocks   []Clock
}
type Clock struct {
	Name          string
	ID            int32
	Ticks         int64
	Partial, Rate float32
}
type Weather struct {
	Raining       bool
	Rain, Thunder float32
}

// Sender is empty for system messages. Text excludes the sender prefix.
type Chat struct {
	Component, SenderComponent, Target any
	Type                               string
	Sender, Text                       string
	Overlay                            bool
}

// PlayerInfo includes the latest values of fields omitted in a partial update.
type PlayerInfo struct {
	Textures, TextureSignature   string
	UUID                         uuid.UUID
	Name, DisplayName            string
	GameMode, Latency, ListOrder int32
	Listed, ShowHat              bool
}
type PlayerRemove struct{ UUID uuid.UUID }
type PlayerSpawn struct {
	EntityID int32
	UUID     uuid.UUID
	Position
	HeadYaw float32
}
type PlayerMove struct {
	EntityID int32
	Position
	HeadYaw            float32
	OnGround, Teleport bool
	Forced             bool // a real teleport, not a routine position update
}
type EntityRemove struct{ EntityID int32 }
type Disconnect struct{ Reason, Phase string }
type ResourcePack struct {
	ID       uuid.UUID
	Required bool
	Prompt   string
}

// Deprecated: use ResourcePack. The client now handles both responses.
type RequiredPack struct {
	ID     uuid.UUID
	Prompt string
}
type Cookie struct {
	Key  string
	Data []byte
}
type Transfer struct {
	Cookies map[string][]byte
	Host    string
	Port    int32
}
