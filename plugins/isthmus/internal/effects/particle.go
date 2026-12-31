package effects

import (
	"encoding/json"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects/wire"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"strings"
)

type particleType struct{ name, bedrock string }

const ParticleCount = int32(len(particles))

// Context resolves world-specific IDs. Unknown block and item mappings suppress the effect.
type Context struct {
	Dimension byte
	Block     func(uint32) uint32
	Item      func(items.Stack) protocol.ItemStack
	Position  func(int32) (mgl32.Vec3, bool)
	Jukebox   []string // Java sound names in configured jukebox_song order
}

type Particle struct {
	ID                 int32
	State              uint32
	Item               items.Stack
	Color, ToColor     uint32
	Power              float32 // Scale, angle, speed or strength, depending on type.
	WaterBlocks, Ticks int32
	Target             mgl32.Vec3
	EntityTarget       bool
	EntityID           int32
	YOffset            float32
}

func (p Particle) Name() string {
	if p.ID < 0 || p.ID >= ParticleCount {
		return ""
	}
	return particles[p.ID].name
}

// DecodeParticle consumes one registry ID and its options, leaving subsequent fields unread.
func DecodeParticle(data []byte) (Particle, int, error) {
	r := wire.Reader{B: data[:min(len(data), 2<<20)]}
	size := len(r.B)
	p := Particle{ID: r.Count(ParticleCount - 1)}
	switch p.Name() {
	case "block", "block_marker", "falling_dust", "dust_pillar", "block_crumble":
		p.State = uint32(r.Count(1 << 24))
	case "geyser", "geyser_plume", "geyser_base", "geyser_poof":
		p.WaterBlocks = int32(r.Uint(4))
		r.Check(p.WaterBlocks >= 0 && p.WaterBlocks <= 4096)
		if p.Name() == "geyser_base" || p.Name() == "geyser_poof" {
			p.Power = r.Float()
		}
	case "dragon_breath", "sculk_charge", "bubble_column_up", "current_down":
		p.Power = r.Float()
	case "dust", "dust_color_transition", "effect", "instant_effect":
		p.Color = uint32(r.Uint(4))
		if p.Name() == "dust_color_transition" {
			p.ToColor = uint32(r.Uint(4))
		}
		p.Power = r.Float()
	case "entity_effect", "tinted_leaves", "flash":
		p.Color = uint32(r.Uint(4))
	case "item":
		stack, n, err := items.Decode(r.B)
		r.Check(err == nil && n > 0)
		r.Take(n)
		p.Item = stack
	case "vibration":
		p.EntityTarget = r.Count(1) == 1
		if p.EntityTarget {
			p.EntityID = r.Int()
			p.YOffset = r.Float()
		} else {
			v := r.Pos()
			for i, x := range v {
				p.Target[i] = float32(x) + .5
			}
		}
		p.Ticks = r.Count(120000)
	case "trail":
		for i := range p.Target {
			p.Target[i] = float32(r.Double())
		}
		p.Color = uint32(r.Uint(4))
		p.Ticks = r.Count(120000)
	case "shriek":
		p.Ticks = r.Count(120000)
	}
	if r.Err != nil {
		return Particle{}, 0, r.Err
	}
	return p, size - len(r.B), nil
}

func level(pos mgl32.Vec3, id, data int32) packet.Packet {
	return &packet.LevelEvent{EventType: id, Position: pos, EventData: data}
}
func generic(id int32, fields map[string]any) packet.Packet {
	b, err := nbt.MarshalEncoding(fields, nbt.NetworkLittleEndian)
	if err != nil || len(b) < 3 {
		return nil
	}
	// LevelEventGeneric omits the enclosing compound and end tag.
	return &packet.LevelEventGeneric{EventID: id, SerialisedEventData: b[2 : len(b)-1]}
}
func vector(v mgl32.Vec3) map[string]any {
	return map[string]any{"type": "vec3", "x": v[0], "y": v[1], "z": v[2]}
}

type variable struct {
	Name  string         `json:"name"`
	Value map[string]any `json:"value"`
}

func molang(name string, x any) variable {
	kind := "float"
	if _, ok := x.([]variable); ok {
		kind = "member_array"
	}
	return variable{name, map[string]any{"type": kind, "value": x}}
}
func color(c uint32) variable {
	return molang("variable.color", []variable{molang(".r", float32(c>>16&255)/255), molang(".g", float32(c>>8&255)/255), molang(".b", float32(c&255)/255), molang(".a", 1)})
}
func (c Context) Particle(p Particle, pos mgl32.Vec3) packet.Packet {
	name := p.Name()
	if name == "" || !valid(pos) || !valid(p.Target) || p.Ticks < 0 || p.Ticks > 120000 || p.WaterBlocks < 0 || p.WaterBlocks > 4096 {
		return nil
	}
	target := particles[p.ID].bedrock
	var vars []variable
	const legacy = packet.LevelEventParticleLegacyEvent
	switch name {
	case "block", "block_marker", "block_crumble", "dust_pillar", "falling_dust":
		if c.Block == nil || p.State > 1<<24 {
			return nil
		}
		id := int32(packet.LevelEventParticlesCrackBlock)
		if name == "falling_dust" {
			id = legacy | packet.ParticleTypeFallingDust
		}
		return level(pos, id, int32(c.Block(p.State)))
	case "item":
		if c.Item == nil {
			return nil
		}
		s := c.Item(p.Item)
		return level(pos, legacy|packet.ParticleTypeIconCrack, s.NetworkID<<16|int32(s.MetadataValue&65535))
	case "vibration":
		if p.EntityTarget {
			if c.Position == nil {
				return nil
			}
			v, ok := c.Position(p.EntityID)
			v[1] += p.YOffset
			if !ok || !valid(v) {
				return nil
			}
			p.Target = v
		}
		return generic(packet.LevelEventParticlesVibrationSignal, map[string]any{"origin": vector(pos), "target": vector(p.Target), "speed": float32(20), "timeToLive": float32(p.Ticks) / 20})
	case "trail":
		target = "minecraft:creaking_heart_trail"
		v := p.Target.Sub(pos)
		distance := v.Len()
		if distance > 0 {
			v = v.Mul(1 / distance)
		}
		lifetime := float32(max(1, p.Ticks)) / 20
		vars = []variable{molang("variable.direction", []variable{molang(".x", v[0]), molang(".y", v[1]), molang(".z", v[2])}), color(p.Color), molang("variable.max_lifetime", lifetime), molang("variable.particle_initial_speed", distance/lifetime)}
	case "geyser", "geyser_base", "geyser_poof", "geyser_plume":
		target = "minecraft:" + name
		if name == "geyser" {
			target += "_plume"
		}
		vars = []variable{molang("variable.plume_height", 5*max(1, p.WaterBlocks)), molang("variable.active_time", float32(p.WaterBlocks)/4)}
	case "dust", "dust_color_transition":
		return level(pos, legacy|packet.ParticleTypeFallingDust, int32(p.Color))
	case "entity_effect", "effect", "instant_effect", "tinted_leaves":
		target = "minecraft:mobspell_emitter"
		if name == "tinted_leaves" {
			target = "minecraft:biome_tinted_leaves_particle"
		}
		vars = []variable{color(p.Color)}
	case "elder_guardian":
		return level(pos, packet.LevelEventParticleSoundGuardianGhost, 0)
	case "item_cobweb":
		return level(pos, packet.LevelEventAnimationSpawnCobweb, 0)
	case "item_slime":
		return level(pos, legacy|packet.ParticleTypeSlime, 0)
	case "sculk_charge":
		return level(pos, packet.LevelEventSculkCharge, 0)
	case "sculk_charge_pop":
		return level(pos, packet.LevelEventSculkChargePop, 0)
	case "damage_indicator", "enchanted_hit", "sweep_attack":
		return level(pos, legacy|packet.ParticleTypeCrit, 0)
	case "flash":
		return level(pos, legacy|packet.ParticleTypeFireworksOverlay, int32(p.Color))
	case "nautilus", "underwater":
		return level(pos, legacy|packet.ParticleTypeBubble, 0)
	case "landing_lava":
		return level(pos, legacy|packet.ParticleTypeDripLava, 0)
	case "landing_honey":
		return level(pos, legacy|packet.ParticleTypeDripHoney, 0)
	case "landing_obsidian_tear":
		return level(pos, legacy|packet.ParticleTypeObsidianTear, 0)
	case "ash", "white_ash", "crimson_spore", "warped_spore":
		return level(pos, legacy|packet.ParticleTypeSporeBlossomAmbient, 0)
	case "noxious_gas_cloud":
		return level(pos, legacy|packet.ParticleTypeLargeSmoke, 0)
	}
	if !strings.HasPrefix(target, "minecraft:") {
		return nil
	}
	result := &packet.SpawnParticleEffect{Dimension: c.Dimension, EntityUniqueID: -1, Position: pos, ParticleName: target}
	if len(vars) > 0 {
		b, err := json.Marshal(vars)
		if err != nil {
			return nil
		}
		result.MoLangVariables = protocol.Option(b)
	}
	return result
}
