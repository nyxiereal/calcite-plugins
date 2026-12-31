package session

import (
	"bytes"
	"fmt"
	"math"
	"testing"

	"github.com/google/uuid"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// One checker per Bedrock client. A recipe delta depends on every preceding
// packet, including the last full clear and any open container.
type bedrockRules struct {
	overworldSections         uint32
	t                         testing.TB
	buf                       bytes.Buffer
	creative, screen, furnace bool
	window                    byte
	listed                    map[uuid.UUID]bool
	recipes                   map[uint32]bool
	objectives                map[string]string
	formID                    uint32
}

func (r *bedrockRules) write(pk packet.Packet) error {
	r.check(pk)
	return nil
}

func (r *bedrockRules) check(pk packet.Packet) {
	r.t.Helper()
	if err := r.validate(pk); err != nil {
		r.t.Errorf("%T: %v", pk, err)
	}
	r.buf.Reset()
	pk.Marshal(p.NewWriter(&r.buf, 0))
}

func device(id int32) bool {
	return id == int32(p.DeviceUnknown) || id >= int32(p.DeviceAndroid) && id <= int32(p.DeviceLinux)
}

func (r *bedrockRules) validate(pk packet.Packet) error {
	switch v := pk.(type) {
	case *packet.PlayerList:
		if r.listed == nil {
			r.listed = make(map[uuid.UUID]bool)
		}
		for _, e := range v.Entries {
			if e.ActionType == p.PlayerListActionRemove {
				delete(r.listed, e.UUID)
				continue
			}
			if e.ActionType != p.PlayerListActionAdd || !device(e.BuildPlatform) {
				return fmt.Errorf("player action %d platform %d", e.ActionType, e.BuildPlatform)
			}
			r.listed[e.UUID] = true
		}
	case *packet.AddPlayer:
		if !device(v.BuildPlatform) || !r.listed[v.UUID] {
			return fmt.Errorf("player missing list entry or invalid platform %d", v.BuildPlatform)
		}
	case *packet.SetDisplayObjective:
		// Geyser Scoreboard removes the old objective before reusing a slot.
		if r.objectives == nil {
			r.objectives = make(map[string]string)
		}
		if r.objectives[v.DisplaySlot] != "" {
			return fmt.Errorf("replaced active scoreboard %q", v.DisplaySlot)
		}
		r.objectives[v.DisplaySlot] = v.ObjectiveName
	case *packet.RemoveObjective:
		for slot, name := range r.objectives {
			if name == v.ObjectiveName {
				delete(r.objectives, slot)
			}
		}
	case *packet.ModalFormRequest:
		r.formID = v.FormID
	case *packet.CreativeContent:
		// Geyser ItemRegistryPopulator skips empty groups.
		groups := make([]bool, len(v.Groups))
		ids := make(map[uint32]bool, len(v.Items))
		for _, item := range v.Items {
			if ids[item.CreativeItemNetworkID] || uint64(item.GroupIndex) >= uint64(len(groups)) {
				return fmt.Errorf("duplicate creative ID or unknown group")
			}
			ids[item.CreativeItemNetworkID] = true
			groups[item.GroupIndex] = true
		}
		for i, ok := range groups {
			if !ok {
				return fmt.Errorf("creative group %d has no items", i)
			}
		}
		r.creative = true
	case *packet.ContainerOpen:
		if !r.creative {
			return fmt.Errorf("opened inventory before creative catalogue")
		}
		r.window, r.screen = v.WindowID, true
	case *packet.ContainerClose:
		if v.WindowID == r.window || v.WindowID == 255 {
			r.screen = false
		}
	case *packet.UnlockedRecipes:
		if len(v.Recipes) == 0 {
			return fmt.Errorf("empty recipe unlock")
		}
	case *packet.CraftingData:
		return r.crafting(v)
	case *packet.UpdateTrade:
		if v.TradeTier < 0 {
			return fmt.Errorf("negative trade tier")
		}
	case *packet.ChunkRadiusUpdated:
		// GeyserSession caps render distance at 96 for mobile clients.
		if v.ChunkRadius <= 0 || v.ChunkRadius > 96 {
			return fmt.Errorf("radius %d", v.ChunkRadius)
		}
	case *packet.BlockActorData:
		if v.NBTData["id"] == "EndGateway" {
			if pos, ok := v.NBTData["ExitPortal"].([]int32); !ok || len(pos) != 3 {
				return fmt.Errorf("end gateway has no exit coordinates")
			}
		}
	case *packet.DimensionData:
		for _, def := range v.Definitions {
			if def.Name != "minecraft:overworld" {
				continue
			}
			if def.MinimumY < -512 || def.MinimumY > -64 || def.HeightRange < 384 || def.HeightRange > 1024 || def.MinimumY+def.HeightRange > 512 || def.MinimumY+def.HeightRange < 320 || def.HeightRange%16 != 0 || def.MinimumY%16 != 0 {
				return fmt.Errorf("invalid Overworld range %d + %d", def.MinimumY, def.HeightRange)
			}
			r.overworldSections = uint32(def.HeightRange / 16)
		}
	case *packet.LevelChunk:
		if v.Dimension < 0 || v.Dimension > 2 || v.SubChunkCount > [3]uint32{max(24, r.overworldSections), 8, 16}[v.Dimension] {
			return fmt.Errorf("dimension %d with %d sections", v.Dimension, v.SubChunkCount)
		}
	case *packet.MovePlayer:
		for _, n := range []float32{v.Position[0], v.Position[1], v.Position[2], v.Pitch, v.Yaw, v.HeadYaw} {
			if math.IsNaN(float64(n)) || math.IsInf(float64(n), 0) {
				return fmt.Errorf("non-finite player movement")
			}
		}
	}
	return nil
}

func (r *bedrockRules) crafting(v *packet.CraftingData) error {
	if v.ClearRecipes {
		if r.screen {
			return fmt.Errorf("recipe clear with a screen open")
		}
		r.recipes = nil
		r.furnace = false
	}
	if r.recipes == nil {
		r.recipes = make(map[uint32]bool)
	}
	var duplicate bool
	add := func(id uint32) { duplicate = duplicate || r.recipes[id]; r.recipes[id] = true }
	for _, x := range v.ShapedRecipes {
		add(x.RecipeNetworkID)
	}
	for _, x := range v.ShapelessRecipes {
		add(x.RecipeNetworkID)
		if len(x.Input) == 0 || len(x.Output) == 0 {
			return fmt.Errorf("empty shapeless recipe")
		}
		if x.Block == "furnace" {
			r.furnace = true
		}
	}
	for _, x := range v.SmithingTransformRecipes {
		add(x.RecipeNetworkID)
	}
	for _, x := range v.SmithingTrimRecipes {
		add(x.RecipeNetworkID)
	}
	for _, x := range v.MultiRecipes {
		add(x.RecipeNetworkID)
	}
	if duplicate {
		return fmt.Errorf("duplicate recipe network ID")
	}
	if !r.furnace {
		return fmt.Errorf("missing shapeless furnace recipe")
	}
	return nil
}

func TestBedrockRules(t *testing.T) {
	for _, pk := range []packet.Packet{
		&packet.PlayerList{Entries: []p.PlayerListEntry{{BuildPlatform: 0}}},
		&packet.AddPlayer{BuildPlatform: math.MaxInt32},
		&packet.UnlockedRecipes{},
		&packet.ContainerOpen{},
		&packet.CreativeContent{Groups: []p.CreativeGroup{{}}},
		&packet.CraftingData{ClearRecipes: true},
		&packet.UpdateTrade{TradeTier: -1},
		&packet.ChunkRadiusUpdated{ChunkRadius: 97},
		&packet.BlockActorData{NBTData: map[string]any{"id": "EndGateway"}},
		&packet.LevelChunk{Dimension: 1, SubChunkCount: 24},
	} {
		if err := new(bedrockRules).validate(pk); err == nil {
			t.Errorf("accepted invalid %T", pk)
		}
	}
}

func TestDeclaredHeight(t *testing.T) {
	r := bedrockRules{t: t}
	col := &packet.LevelChunk{SubChunkCount: 64}
	if r.validate(col) == nil {
		t.Fatal("accepted extended terrain before DimensionData")
	}
	r.check(&packet.DimensionData{Definitions: []p.DimensionDefinition{{Name: "minecraft:overworld", MinimumY: -512, HeightRange: 1024}}})
	r.check(col)
}
