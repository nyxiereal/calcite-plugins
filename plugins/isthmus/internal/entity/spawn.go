package entity

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"math"
)

type Motion struct {
	Position, Velocity  mgl32.Vec3
	Pitch, Yaw, HeadYaw float32
}

func (m Motion) valid() bool {
	for i, x := range m.Position {
		if !(x >= -3.2e7 && x <= 3.2e7) || !finite(m.Velocity[i]) {
			return false
		}
	}
	return finite(m.Pitch) && finite(m.Yaw) && finite(m.HeadYaw)
}

func (t Type) Transform(m Motion, translation mgl32.Vec3) Motion {
	m.Position = m.Position.Add(translation)
	m.Position[1] += t.Offset
	if t.BoatVariant >= 0 {
		m.Yaw += 90
		m.HeadYaw = m.Yaw
		m.Pitch = 0
	}
	if t.Offset == .35 {
		m.Yaw = 180 - m.Yaw
		m.HeadYaw = m.Yaw
	}
	return m
}

type painting struct {
	title         string
	width, height int
}

func (v Snapshot) painting(id IDs, pos mgl32.Vec3) *packet.AddPainting {
	art, ok := paintings[v.Painting]
	if !ok {
		art = paintings["kebab"]
	}
	a, b, y := float32(.5), float32(.5), float32(.5)
	if art.width%2 == 0 {
		a = 1
		b = 0
	}
	if art.height%2 == 0 {
		y = 1
	}
	const lo, hi = 1.0 / 32, 31.0 / 32
	dir := pick(v.Direction, 0, 0, 2, 0, 1, 3)
	offset := [4]mgl32.Vec3{{a, y, lo}, {hi, y, a}, {b, y, hi}, {lo, y, b}}[dir]
	return &packet.AddPainting{EntityUniqueID: id.Unique, EntityRuntimeID: id.Runtime, Position: pos.Add(offset), Direction: dir, Title: art.title}
}

// Spawn takes Bedrock motion after Transform. A nil packet means the actor must wait
// for metadata, an item mapping, or the separate frame block update.
func (v Snapshot) Spawn(id IDs, uid uuid.UUID, m Motion, ctx items.Context) packet.Packet {
	if !m.valid() || id.Runtime == 0 || v.Identifier == "" {
		return nil
	}
	switch v.Identifier {
	case "minecraft:frame", "minecraft:glow_frame":
		return nil
	case "minecraft:painting":
		return v.painting(id, m.Position)
	case "minecraft:item":
		if v.Item.Count <= 0 {
			return nil
		}
		item, err := ctx.Bedrock(v.Item, 1)
		if err != nil || item.Stack.NetworkID == 0 {
			return nil
		}
		return &packet.AddItemActor{EntityRuntimeID: id.Runtime, EntityUniqueID: id.Unique, Item: item, Position: m.Position, Velocity: m.Velocity, EntityMetadata: v.Metadata}
	case "minecraft:player":
		return &packet.AddPlayer{UUID: uid, BuildPlatform: int32(p.DeviceUnknown), Username: v.Profile.Name, EntityRuntimeID: id.Runtime, Position: m.Position, Velocity: m.Velocity, Pitch: m.Pitch, Yaw: m.Yaw, HeadYaw: m.HeadYaw, EntityMetadata: v.Metadata, AbilityData: p.AbilityData{EntityUniqueID: id.Unique, Layers: []p.AbilityLayer{{Type: p.AbilityLayerTypeBase, WalkSpeed: p.AbilityBaseWalkSpeed, FlySpeed: p.AbilityBaseFlySpeed}}}}
	case "minecraft:falling_block":
		if _, ok := v.Metadata[p.EntityDataKeyVariant]; !ok {
			return nil
		}
	}
	return &packet.AddActor{EntityUniqueID: id.Unique, EntityRuntimeID: id.Runtime, EntityType: v.Identifier, Position: m.Position, Velocity: m.Velocity, Pitch: m.Pitch, Yaw: m.Yaw, HeadYaw: m.HeadYaw, BodyYaw: m.Yaw, EntityMetadata: v.Metadata, EntityProperties: v.Properties}
}

var itemNames = func() map[int32]string {
	result := map[int32]string{}
	for _, entry := range items.Registry() {
		result[int32(entry.RuntimeID)] = entry.Name
	}
	return result
}()

// Frame places a temporary Bedrock block. Restore the actual Java block on removal.
func (v Snapshot) Frame(pos p.BlockPos, runtime uint32, ctx items.Context) []packet.Packet {
	name := "ItemFrame"
	if v.Identifier == "minecraft:glow_frame" {
		name = "GlowItemFrame"
	} else if v.Identifier != "minecraft:frame" {
		return nil
	}
	tag := map[string]any{"id": name, "x": pos[0], "y": pos[1], "z": pos[2], "isMovable": byte(1), "ItemRotation": float32(v.Rotation&7) * 45}
	if item, err := ctx.Bedrock(v.Item, 1); err == nil && item.Stack.Count > 0 {
		stack := item.Stack
		if key := itemNames[stack.NetworkID]; key != "" {
			data := map[string]any{"Count": byte(stack.Count), "Name": key, "Damage": int16(stack.MetadataValue)}
			if stack.NBTData != nil {
				data["tag"] = stack.NBTData
			}
			tag["Item"] = data
			tag["ItemDropChance"] = float32(1)
		}
	}
	return []packet.Packet{&packet.UpdateBlock{Position: pos, NewBlockRuntimeID: runtime, Flags: packet.BlockUpdateNetwork}, &packet.BlockActorData{Position: pos, NBTData: tag}}
}

func (part Part) Spawn(pos mgl32.Vec3) *packet.AddActor {
	m := p.NewEntityMetadata()
	m[p.EntityDataKeyWidth] = part.Width
	m[p.EntityDataKeyHeight] = part.Height
	flag(m, p.EntityDataFlagInvisible, true)
	flag(m, p.EntityDataFlagFireImmune, true)
	flag(m, p.EntityDataFlagSilent, true)
	return &packet.AddActor{EntityType: "minecraft:armor_stand", Position: pos, EntityUniqueID: part.Unique, EntityRuntimeID: part.Runtime, EntityMetadata: m}
}

// Dragon keeps the last 17 ticks of body angles for the independently hittable segments.
type Dragon struct {
	history     [17]struct{ yaw, y float32 }
	initialized bool
}

func (d *Dragon) Positions(pos mgl32.Vec3, yaw float32, phase int32) [8]mgl32.Vec3 {
	h := d.history[:]
	copy(h[1:], h)
	h[0].yaw = yaw
	h[0].y = pos[1]
	if !d.initialized {
		for i := range h {
			h[i] = h[0]
		}
		d.initialized = true
	}
	sin, cos := math.Sincos(float64(yaw) * math.Pi / 180)
	x, z := float32(sin), float32(cos)
	sy, cy := math.Sincos(float64(h[5].y-h[10].y) * math.Pi / 18)
	tilt, flat := float32(sy), float32(cy)
	duck := h[5].y - pos[1]
	if phase >= 5 && phase <= 7 || phase == 10 {
		duck = -1
	}
	var out [8]mgl32.Vec3
	for i, length := range [2]float32{6.5, 5.5} {
		out[i] = pos.Add(mgl32.Vec3{x * flat * length, tilt*length + duck, -z * flat * length})
	}
	out[2] = pos.Add(mgl32.Vec3{x * .5, 0, -z * .5})
	for i := range 3 {
		target := h[12+2*i]
		length := float32(2 * (i + 1))
		a, b := math.Sincos(float64(yaw+target.yaw-h[5].yaw) * math.Pi / 180)
		out[i+3] = pos.Add(mgl32.Vec3{-(float32(a)*length + x*1.5) * flat, target.y - h[5].y - (length+1.5)*tilt + 1.5, (float32(b)*length + z*1.5) * flat})
	}
	out[6] = pos.Add(mgl32.Vec3{z * 4.5, 2, x * 4.5})
	out[7] = pos.Add(mgl32.Vec3{-z * 4.5, 2, -x * 4.5})
	return out
}
func (s *State) DragonPhase() int32 { return s.integer("PHASE") }
