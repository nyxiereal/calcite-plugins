package heads

import (
	"bytes"
	"fmt"
	"strconv"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The cube covers the vanilla skull without replacing its selection box.
const geometry = `{"format_version":"1.12.0","minecraft:geometry":[{
 "description":{"identifier":"geometry.isthmus.skull","texture_width":64,"texture_height":64,"visible_bounds_width":1,"visible_bounds_height":1,"visible_bounds_offset":[0,0.25,0]},
 "bones":[{"name":"head","pivot":[0,4,0],"cubes":[
 {"origin":[-4,0,-4],"size":[8,8,8],"inflate":0.25,"uv":[0,0]},
 {"origin":[-4,0,-4],"size":[8,8,8],"inflate":0.75,"uv":[32,0]}]}]}]}`

// Java treats a completely opaque overlay on a legacy skin as unused.
func headPixels(head protocol.Skin) []byte {
	pixels := head.SkinData
	if head.SkinImageHeight != 32 || len(pixels) != 64*32*4 {
		return pixels
	}
	for y := range 32 {
		for x := 32; x < 64; x++ {
			if pixels[(y*64+x)*4+3] < 128 {
				return pixels
			}
		}
	}
	pixels = bytes.Clone(pixels[:64*16*4])
	for y := range 16 {
		clear(pixels[(y*64+32)*4 : (y*64+64)*4])
	}
	return pixels
}

func skull(head protocol.Skin) protocol.Skin {
	if head.PersonaSkin || len(head.SkinData) < 64*16*4 {
		return protocol.Skin{}
	}
	s := protocol.Skin{SkinImageWidth: 64, SkinImageHeight: 32, SkinData: make([]byte, 64*32*4),
		SkinResourcePatch: []byte(`{"geometry":{"default":"geometry.isthmus.skull"}}`), SkinGeometry: []byte(geometry)}
	copy(s.SkinData[:64*16*4], headPixels(head))
	out, err := skin.FromBedrock(s)
	if err != nil {
		return protocol.Skin{}
	}
	// Only the server's fixed model and copied face pixels may pass trusted-only filtering.
	out.Trusted = protocol.Option(true)
	return out
}

func metadata(h *placed) protocol.EntityMetadata {
	meta := protocol.NewEntityMetadata()
	meta[protocol.EntityDataKeyScale] = float32(1.12)
	if h.stand != nil {
		meta[protocol.EntityDataKeyScale] = h.pose.Scale
	}
	meta[protocol.EntityDataKeyWidth] = float32(.001)
	meta[protocol.EntityDataKeyHeight] = float32(.001)
	if !h.revealAt.IsZero() {
		meta.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagInvisible)
	}
	return meta
}

func (m *Manager) spawn(h *placed, head protocol.Skin) {
	body := skull(head)
	if body.SkinData == nil {
		h.runtime = 0
		h.failed = true
		return
	}
	p := h.pos
	origin := mgl32.Vec3{float32(p.X) + .5, float32(p.Y), float32(p.Z) + .5}
	props := world.ActorProperties(h.state)
	rotation, _ := strconv.Atoi(props["rotation"])
	yaw := float32((rotation+8)%16) * 22.5
	if dir := props["facing"]; dir != "" {
		origin[1] += .25
		switch dir {
		case "north":
			origin[2] += .25
			yaw = 180
		case "south":
			origin[2] -= .25
			yaw = 0
		case "west":
			origin[0] += .25
			yaw = 90
		case "east":
			origin[0] -= .25
			yaw = 270
		}
	}
	// Keep the actor at the block surface so the client samples daylight.
	pitch := float32(0)
	if h.stand != nil {
		origin, yaw, pitch = h.pose.Position, h.pose.Yaw, h.pose.Pitch
	}
	id := uuid.New()
	unique := int64(h.runtime)
	h.revealAt = time.Now().Add(loading)
	meta := metadata(h)
	m.send(&packet.PlayerList{Entries: []protocol.PlayerListEntry{{ActionType: protocol.PlayerListActionAdd, BuildPlatform: int32(protocol.DeviceUnknown), UUID: id, EntityUniqueID: unique, Skin: body}}})
	m.send(&packet.AddPlayer{UUID: id, BuildPlatform: int32(protocol.DeviceUnknown), EntityRuntimeID: h.runtime, Position: origin, Pitch: pitch, Yaw: yaw, HeadYaw: yaw, EntityMetadata: meta, AbilityData: protocol.AbilityData{EntityUniqueID: unique, Layers: []protocol.AbilityLayer{{Type: protocol.AbilityLayerTypeBase, Abilities: protocol.AbilityCount - 1}}}})
	m.send(&packet.PlayerList{Entries: []protocol.PlayerListEntry{{ActionType: protocol.PlayerListActionRemove, UUID: id}}})
}

// Wear the new face and outer layer without changing the player's arms, body or cape.
func wear(base, head protocol.Skin) protocol.Skin {
	if base.PersonaSkin || head.PersonaSkin || len(head.SkinData) < 64*16*4 {
		return base
	}
	w := int(base.SkinImageWidth)
	if (w != 64 && w != 128) || len(base.SkinData) < w*w {
		return base
	}
	original := base
	pixels := headPixels(head)
	base.SkinData = bytes.Clone(base.SkinData)
	scale := w / 64
	for y := range 16 * scale {
		for x := range w {
			i, j := (y*w+x)*4, (y/scale*64+x/scale)*4
			copy(base.SkinData[i:i+4], pixels[j:j+4])
		}
	}
	// Keep custom geometry intact. Classic skins have a known
	// skeleton, so their skull can sit over the wearer's normal head.
	if w == 64 && base.SkinImageHeight == 64 && bytes.Equal(base.SkinGeometry, []byte("{}")) {
		base.SkinResourcePatch = []byte(`{"geometry":{"default":"geometry.isthmus.worn"}}`)
		base.SkinGeometry = wide
		if base.ArmSize == protocol.ArmSizeSlim {
			base.SkinGeometry = slim
		}
	}
	out, err := skin.FromBedrock(base)
	if err != nil {
		return original
	}
	// Both flags come from the skin package, which strips any client claims.
	trustedBody, _ := original.Trusted.Value()
	trustedHead, _ := head.Trusted.Value()
	out.Trusted = protocol.Option(trustedBody && trustedHead)
	return out
}

var wide, slim = wearer(4), wearer(3)

// Each limb uses the matching base and clothing UV rectangles on a classic skin.
func wearer(arm int) []byte {
	var out bytes.Buffer
	out.WriteString(`{"format_version":"1.12.0","minecraft:geometry":[{
 "description":{"identifier":"geometry.isthmus.worn","texture_width":64,"texture_height":64,"visible_bounds_width":2,"visible_bounds_height":3,"visible_bounds_offset":[0,1.5,0]},
 "bones":[{"name":"root","pivot":[0,0,0]},{"name":"waist","parent":"root","pivot":[0,12,0]}`)
	limb := func(name, parent string, px, py, x, y, z, w, h, d, u, v, outerU, outerV int, inflate float64) {
		fmt.Fprintf(&out, `,{"name":"%s","parent":"%s","pivot":[%d,%d,0],"cubes":[`, name, parent, px, py)
		cube := func(u, v int, size float64) {
			fmt.Fprintf(&out, `{"origin":[%d,%d,%d],"size":[%d,%d,%d],"uv":[%d,%d],"inflate":%g}`, x, y, z, w, h, d, u, v, size)
		}
		cube(u, v, inflate)
		out.WriteByte(',')
		cube(outerU, outerV, inflate+.25)
		out.WriteString("]}")
	}
	limb("body", "waist", 0, 12, -4, 12, -2, 8, 12, 4, 16, 16, 16, 32, 0)
	limb("head", "body", 0, 24, -4, 24, -4, 8, 8, 8, 0, 0, 32, 0, 1.45)
	limb("rightArm", "body", -5, 22, -4-arm, 12, -2, arm, 12, 4, 40, 16, 40, 32, 0)
	limb("leftArm", "body", 5, 22, 4, 12, -2, arm, 12, 4, 32, 48, 48, 48, 0)
	limb("rightLeg", "root", -2, 12, -4, 0, -2, 4, 12, 4, 0, 16, 0, 32, 0)
	limb("leftLeg", "root", 2, 12, 0, 0, -2, 4, 12, 4, 16, 48, 0, 48, 0)
	out.WriteString(`]}]}`)
	return out.Bytes()
}
