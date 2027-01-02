package bedrock

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (p *Player) StartGame(data minecraft.GameData) error {
	ctx, cancel := context.WithTimeout(p.Context(), 30*time.Second)
	defer cancel()
	return p.StartGameContext(ctx, data)
}

// StartGameContext owns the reader until the client requests its view distance.
// The caller sends CreativeContent and the first chunks, then calls Spawn.
func (p *Player) StartGameContext(ctx context.Context, d minecraft.GameData) error {
	return p.startGame(ctx, d, nil, false)
}

// StartJavaGame declares actor properties and keeps the Java view distance separate.
func (p *Player) StartJavaGame(ctx context.Context, d minecraft.GameData, schemas []packet.Packet) error {
	return p.startGame(ctx, d, schemas, true)
}

// PublisherRadius includes the outer corners of the square Java view.
func PublisherRadius(distance int) int32 {
	return int32(math.Min(96, math.Ceil((float64(distance)+1)*math.Sqrt2)))
}

func (p *Player) startGame(ctx context.Context, d minecraft.GameData, schemas []packet.Packet, javaView bool) error {
	if !p.started.CompareAndSwap(false, true) {
		return errors.New("already started")
	}
	stop := context.AfterFunc(ctx, func() { _ = p.Close() })
	defer stop()
	for _, item := range d.Items {
		if item.Name == "minecraft:shield" {
			p.shield.Store(int32(item.RuntimeID))
		}
	}
	if len(d.Dimensions) != 0 {
		if err := p.WritePacket(&packet.DimensionData{Definitions: d.Dimensions}); err != nil {
			return err
		}
	}
	for _, pk := range loginPackets(d, schemas) {
		if err := p.WritePacket(pk); err != nil {
			return err
		}
	}
	for range 32 {
		pk, err := p.ReadPacket()
		if err != nil {
			return err
		}
		req, ok := pk.(*packet.RequestChunkRadius)
		if !ok {
			continue
		}
		if req.ChunkRadius < 1 {
			return errLimit
		}
		radius := min(req.ChunkRadius, 32)
		if d.ChunkRadius > 0 {
			radius = min(radius, d.ChunkRadius)
		}
		published := radius
		if javaView {
			published = PublisherRadius(int(radius))
		}
		if err := p.WritePacket(&packet.ChunkRadiusUpdated{ChunkRadius: published}); err != nil {
			return err
		}
		p.runtimeID = d.EntityRuntimeID
		p.radius.Store(radius)
		return nil
	}
	return errLimit
}

// A slow phone can spend minutes on "Loading Resources". The transport notices a dead client by itself.
const loadLimit = 10 * time.Minute

// Spawn releases the client once the ground is ready. ReadPacket observes
// the acknowledgement without keeping the session from handling other packets.
func (p *Player) Spawn() error {
	return p.spawn(loadLimit)
}

func (p *Player) spawn(timeout time.Duration) error {
	p.spawnMu.Lock()
	defer p.spawnMu.Unlock()
	if p.radius.Load() == 0 {
		return errors.New("Bedrock game has not started")
	}
	if p.spawned {
		return nil
	}
	if err := p.WritePacket(&packet.PlayStatus{Status: packet.PlayStatusPlayerSpawn}); err != nil {
		return err
	}
	p.spawned = true
	timer := time.AfterFunc(timeout, func() {
		p.fail(fmt.Errorf("the client did not finish loading in %s", timeout))
		_ = p.Close()
	})
	p.spawnTimer = timer
	context.AfterFunc(p.Context(), func() { timer.Stop() })
	return nil
}

func startPacket(d minecraft.GameData) *packet.StartGame {
	// Protocol 2259 always uses PlayerAuthInput for movement.
	d.PlayerMovementSettings.ServerAuthoritativeBlockBreaking = true
	if d.BaseGameVersion == "" {
		d.BaseGameVersion = protocol.CurrentVersion
	}
	return &packet.StartGame{
		EntityUniqueID: d.EntityUniqueID, EntityRuntimeID: d.EntityRuntimeID,
		PlayerGameMode: d.PlayerGameMode, PlayerPosition: d.PlayerPosition, Pitch: d.Pitch, Yaw: d.Yaw,
		Difficulty: d.Difficulty, WorldSeed: d.WorldSeed, Dimension: d.Dimension, WorldSpawn: d.WorldSpawn,
		EditorWorldType: d.EditorWorldType, CreatedInEditor: d.CreatedInEditor, ExportedFromEditor: d.ExportedFromEditor,
		PersonaDisabled: d.PersonaDisabled, CustomSkinsDisabled: d.CustomSkinsDisabled, EmoteChatMuted: d.EmoteChatMuted,
		GameRules: d.GameRules, Time: d.Time, DayCycleLockTime: d.DayCycleLockTime,
		Blocks: d.CustomBlocks, UseBlockNetworkIDHashes: d.UseBlockNetworkIDHashes, ServerBlockStateChecksum: d.ServerBlockStateChecksum,
		AchievementsDisabled: true, Generator: 1, MultiPlayerGame: true, MultiPlayerCorrelationID: uuid.NewString(),
		CommandsEnabled: true, WorldName: d.WorldName, LevelID: d.LevelID, WorldGameMode: d.WorldGameMode,
		PlayerMovementSettings: d.PlayerMovementSettings, Hardcore: d.Hardcore,
		XBLBroadcastMode: d.XBLBroadcastMode, PlatformBroadcastMode: d.PlatformBroadcastMode,
		ServerAuthoritativeInventory: d.ServerAuthoritativeInventory, PlayerPermissions: d.PlayerPermissions,
		Experiments: d.Experiments, ClientSideGeneration: d.ClientSideGeneration, ChatRestrictionLevel: d.ChatRestrictionLevel,
		DisablePlayerInteractions: d.DisablePlayerInteractions, BaseGameVersion: d.BaseGameVersion, GameVersion: protocol.CurrentVersion,
		PropertyData:          d.PropertyData,
		ServerJoinInformation: protocol.Option(protocol.ServerJoinInformation{ManagedChatJoinInfo: protocol.Option(protocol.ManagedChatJoinInfo{Enabled: d.ManagedChatEnabled})}),
	}
}

func loginPackets(d minecraft.GameData, schemas []packet.Packet) []packet.Packet {
	packets := []packet.Packet{
		&packet.JigsawStructureData{StructureData: map[string]any{"processors": []map[string]any{}, "template_pools": []map[string]any{}, "jigsaws": []map[string]any{}, "structure_sets": []map[string]any{}}},
		&packet.VoxelShapes{Shapes: d.VoxelShapes.Shapes, NameMap: d.VoxelShapes.NameMap, CustomShapeCount: d.VoxelShapes.CustomShapeCount},
		startPacket(d)}
	packets = append(packets, schemas...)
	return append(packets, &packet.ItemRegistry{Items: d.Items})
}
