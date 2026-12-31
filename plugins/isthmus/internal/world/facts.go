package world

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"math"
	"slices"
	"strings"

	dragonfly "github.com/df-mc/dragonfly/server/world"
	_ "github.com/df-mc/dragonfly/server/world/biome"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world/data"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

//go:embed facts.json.gz
var rawFacts []byte
var facts data.Table
var toolIndex = map[string]int{}

func init() {
	r, err := gzip.NewReader(bytes.NewReader(rawFacts))
	if err != nil {
		panic(err)
	}
	defer r.Close()
	if err = json.NewDecoder(r).Decode(&facts); err != nil {
		panic(err)
	}
	if len(facts.States) != stateCount {
		panic("wrong world facts version")
	}
	for i, name := range facts.Tools {
		toolIndex[strings.TrimPrefix(name, "minecraft:")] = i
	}
	for i, s := range facts.States {
		states[i].actor = s.Actor
	}
}

// DefaultState returns the vanilla Java state for a namespaced block name.
func DefaultState(name string) (uint32, bool) {
	b, ok := facts.Blocks[name]
	return b.Default, ok
}

// NetworkID returns the primary block ID in the selected StartGame mode.
func NetworkID(id uint32) uint32 { return mode.id(lookup(id).rid) }

// BiomeDefinitions is sent once after StartGame. Gophertunnel sends VoxelShapes itself.
func BiomeDefinitions() *packet.BiomeDefinitionList {
	defs, names := dragonfly.BiomeDefinitions()
	return &packet.BiomeDefinitionList{BiomeDefinitions: defs, StringList: names}
}

func VoxelShapes() protocol.VoxelShapes { return dragonfly.VoxelShapes() }

type Box = data.Box
type SoundGroup = data.Sounds

// CollisionBoxes returns read-only local boxes for vanilla's empty collision
// context. Dynamic entities such as an extending piston need a separate check.
func CollisionBoxes(id uint32, pos model.BlockPos) []Box { return boxes(id, pos, false) }

// OutlineBoxes returns the local shape used for block selection and ray casts.
func OutlineBoxes(id uint32, pos model.BlockPos) []Box { return boxes(id, pos, true) }

func boxes(id uint32, pos model.BlockPos, outline bool) []Box {
	if id >= stateCount {
		id = 1
	}
	s := facts.States[id]
	shape := s.Collision
	if outline {
		shape = s.Outline
	}
	boxes := facts.Shapes[shape]
	p := &facts.Profiles[s.Profile]
	if len(boxes) == 0 || p.Horizontal == 0 || pos.X == 0 && pos.Z == 0 {
		return boxes
	}
	// Java computes the X product as a signed int before widening to long.
	seed := int64(pos.X*3129871) ^ int64(pos.Z)*116129781
	seed = (seed*seed*42317861 + seed*11) >> 16
	draw := func(n uint) float64 { return float64(float32((seed>>n)&15) / 15) }
	delta := func(n uint) float64 { return min(p.Horizontal, max(-p.Horizontal, (draw(n)-0.5)*0.5)) + p.Horizontal }
	dx, dy, dz := delta(0), draw(4)*p.Vertical, delta(8)
	out := slices.Clone(boxes)
	for i := range out {
		for _, j := range []int{0, 3} {
			out[i][j] += dx
			out[i][j+1] += dy
			out[i][j+2] += dz
		}
	}
	return out
}

type BlockInfo struct {
	BlockID                                       int32
	Name                                          string
	Hardness                                      float32
	RequiresTool, ConsumesClick, RequiresMayBuild bool
	Sounds                                        SoundGroup
}

func Info(id uint32) BlockInfo {
	if id >= stateCount {
		return BlockInfo{Hardness: -1}
	}
	p := &facts.Profiles[facts.States[id].Profile]
	block := facts.States[id].BlockID
	return BlockInfo{int32(block), facts.Names[block], p.Hardness, p.Requires, p.Use, p.Build, p.Sounds}
}

// ToolRule returns vanilla mining speed and whether this tool permits drops.
// Unknown tools use the empty-hand rule.
func ToolRule(id uint32, tool string) (speed float32, drops bool) {
	if id >= stateCount {
		return 0, false
	}
	p := &facts.Profiles[facts.States[id].Profile]
	i, ok := toolIndex[strings.TrimPrefix(tool, "minecraft:")]
	if !ok {
		return 1, !p.Requires
	}
	v := facts.Rules[p.Rule][i]
	if v < 0 {
		return -v, !p.Requires
	}
	return v, true
}

// MiningRule uses Java block registry IDs. Tag names include the namespace.
type MiningRule struct {
	Blocks          []int32
	Tag             string
	Speed           *float32
	CorrectForDrops *bool
}

type ToolComponent struct {
	DefaultSpeed float32
	Rules        []MiningRule
}

type Mining struct {
	// A non-nil component replaces the named item's vanilla tool rules.
	Component                                *ToolComponent
	BlockTags                                map[string][]int32
	Tool                                     string
	Efficiency, Haste, Fatigue, ConduitPower uint8 // Levels, zero if absent.
	Underwater, AquaAffinity, Airborne       bool
}

// Rule resolves speed and drop permission independently, in component order.
func (m Mining) Rule(id uint32) (float32, bool) {
	if m.Component == nil || id >= stateCount {
		return ToolRule(id, m.Tool)
	}
	info := Info(id)
	var speed *float32
	var correct *bool
	for _, r := range m.Component.Rules {
		if !slices.Contains(r.Blocks, info.BlockID) && (r.Tag == "" || !slices.Contains(m.BlockTags[r.Tag], info.BlockID)) {
			continue
		}
		if speed == nil {
			speed = r.Speed
		}
		if correct == nil {
			correct = r.CorrectForDrops
		}
		if speed != nil && correct != nil {
			break
		}
	}
	value := m.Component.DefaultSpeed
	if speed != nil {
		value = *speed
	}
	if !(value >= 0 && value <= math.MaxFloat32) {
		value = 0
	}
	return value, !info.RequiresTool || correct != nil && *correct
}

// BreakProgress returns the fraction mined per Java tick with vanilla attributes.
func BreakProgress(id uint32, m Mining) float32 {
	h := Info(id).Hardness
	if h < 0 {
		return 0
	}
	if h == 0 {
		return 1
	}
	speed, drops := m.Rule(id)
	if speed > 1 && m.Efficiency != 0 {
		level := float32(m.Efficiency)
		speed += level*level + 1
	}
	speed *= 1 + float32(max(m.Haste, m.ConduitPower))*0.2
	if m.Fatigue != 0 {
		speed *= float32(math.Pow(0.3, float64(m.Fatigue)))
	}
	if m.Underwater && !m.AquaAffinity {
		speed *= 0.2
	}
	if m.Airborne {
		speed /= 5
	}
	if drops {
		return speed / h / 30
	}
	return speed / h / 100
}

// BreakTicks counts Java ticks, with 0 for instant and -1 for unreachable.
func BreakTicks(id uint32, m Mining) int {
	progress := BreakProgress(id, m)
	if progress >= 1 {
		return 0
	}
	if progress <= 0 {
		return -1
	}
	ticks := math.Ceil(float64(1 / progress))
	if ticks >= math.MaxInt {
		return -1
	}
	return int(ticks)
}

// ScaffoldBottom checks for an unsupported scaffold's thin lower platform.
func ScaffoldBottom(id uint32) bool {
	b := facts.Blocks["minecraft:scaffolding"]
	return id >= b.Base+b.Values["distance"]["1"] && id < b.Base+b.Values["bottom"]["false"]
}

// Property returns the Java state property, or "" if the state or key is unknown.
func Property(id uint32, key string) string {
	b := facts.Blocks[Info(id).Name]
	values := b.Values[key]
	if len(values) == 0 {
		return ""
	}
	stride := uint32(stateCount)
	for _, delta := range values {
		if delta > 0 {
			stride = min(stride, delta)
		}
	}
	offset := (id - b.Base) / stride % uint32(len(values)) * stride
	for value, delta := range values {
		if delta == offset {
			return value
		}
	}
	return ""
}

// WithProperty preserves all other properties and ignores unknown keys or values.
func WithProperty(id uint32, key, value string) uint32 {
	values := facts.Blocks[Info(id).Name].Values[key]
	next, ok := values[value]
	if !ok {
		return id
	}
	return id - values[Property(id, key)] + next
}

// PistonMovable excludes blocks that Java breaks, leaves behind or only pushes forward.
func PistonMovable(id uint32, pushing bool) bool {
	if id >= stateCount || Collision(id) != Solid {
		return false
	}
	info := Info(id)
	switch info.Name {
	case "minecraft:obsidian", "minecraft:crying_obsidian", "minecraft:respawn_anchor", "minecraft:reinforced_deepslate", "minecraft:piston_head":
		return false
	case "minecraft:piston", "minecraft:sticky_piston":
		return Property(id, "extended") == "false"
	}
	s := facts.States[id]
	if info.Hardness < 0 || s.Actor != 0 && facts.Actors[s.Actor].Type >= 0 {
		return false
	}
	switch facts.Profiles[s.Profile].Push {
	case "PUSH":
		return pushing
	case "PUSH_PULL", "IGNORE_ENTITY":
		return true
	}
	return false
}
