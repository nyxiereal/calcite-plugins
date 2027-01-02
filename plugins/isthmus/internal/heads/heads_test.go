package heads

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type fakeCache struct {
	skin     protocol.Skin
	requests []string
	pending  []chan protocol.Skin
}

func (c *fakeCache) Request(_ context.Context, key string) <-chan protocol.Skin {
	ch := make(chan protocol.Skin, 1)
	c.requests = append(c.requests, key)
	if c.skin.SkinData != nil {
		ch <- c.skin
	} else {
		c.pending = append(c.pending, ch)
	}
	return ch
}

func floorHead(model.BlockPos) (uint32, bool) { return world.DefaultState("minecraft:player_head") }

func TestPlaced(t *testing.T) {
	var pkts []packet.Packet
	cache := &fakeCache{skin: skin.Default()}
	m := New(t.Context(), cache, func(pk packet.Packet) { pkts = append(pkts, pk) })
	pos := model.BlockPos{X: -1, Y: -4, Z: 5}
	profile := map[string]any{"properties": []any{nil, map[string]any{"name": "textures", "value": "value"}}}
	m.Place(pos, Texture{Property: Textures(profile)})
	wall := func(model.BlockPos) (uint32, bool) { return world.DefaultState("minecraft:player_wall_head") }
	m.Tick(model.Vec3{}, wall)
	if len(pkts) != 3 || len(cache.requests) != 1 || cache.requests[0] != "value" {
		t.Fatal(pkts, cache.requests)
	}
	add := pkts[0].(*packet.PlayerList).Entries[0]
	player := pkts[1].(*packet.AddPlayer)
	remove := pkts[2].(*packet.PlayerList).Entries[0]
	if add.UUID != remove.UUID || add.UUID != player.UUID || remove.ActionType != protocol.PlayerListActionRemove || add.EntityUniqueID != int64(player.EntityRuntimeID) || player.AbilityData.EntityUniqueID != add.EntityUniqueID || add.EntityUniqueID < 1<<52 {
		t.Fatal("mismatched entity bindings")
	}
	if player.Yaw != 180 || player.Position[0] != -.5 || player.Position[1] != -3.75 || player.Position[2] != 5.75 {
		t.Fatal(player)
	}
	if !json.Valid(add.Skin.SkinGeometry) || !bytes.Contains(add.Skin.SkinGeometry, []byte("geometry.isthmus.skull")) || !bytes.Equal(add.Skin.SkinData[:4096], cache.skin.SkinData[:4096]) {
		t.Fatal("wrong geometry or UV data")
	}
	var buf bytes.Buffer
	for _, pk := range pkts {
		pk.Marshal(protocol.NewWriter(&buf, 0))
	}
	if buf.Len() > 10<<10 {
		t.Fatal("budget exceeded", buf.Len())
	}
	t.Logf("placed head: %d uncompressed payload bytes in three packets, %d bytes for %d heads", buf.Len(), buf.Len()*maxHeads, maxHeads)
	m.Place(pos, Texture{Property: "value"})
	m.Tick(model.Vec3{}, wall)
	if len(pkts) != 3 {
		t.Fatal("duplicate spawn")
	}
	m.Refresh()
	m.Tick(model.Vec3{}, floorHead)
	if len(pkts) != 7 || pkts[3].(*packet.RemoveActor).EntityUniqueID != add.EntityUniqueID || pkts[5].(*packet.AddPlayer).Position[1] != -4 {
		t.Fatal("head did not rotate")
	}
	m.Unload(model.ChunkPos{X: -1})
	m.Tick(model.Vec3{}, floorHead)
	if len(m.placed) != 0 || len(pkts) != 8 || m.bytes != 0 {
		t.Fatal("stale head")
	}
}

func TestNearest(t *testing.T) {
	c := &fakeCache{skin: skin.Default()}
	active := map[int64]bool{}
	m := New(t.Context(), c, func(pk packet.Packet) {
		switch p := pk.(type) {
		case *packet.AddPlayer:
			active[int64(p.EntityRuntimeID)] = true
		case *packet.RemoveActor:
			delete(active, p.EntityUniqueID)
		}
	})
	m.Place(model.BlockPos{X: 33}, Texture{Property: "out of range"})
	for i := range 160 {
		m.Place(model.BlockPos{X: int32(i % 16), Z: int32(i / 16)}, Texture{Property: "near"})
	}
	eye := model.Vec3{X: .5, Y: .5, Z: .5}
	m.Tick(eye, floorHead)
	if len(active) != 4 || m.placed[model.BlockPos{}].runtime == 0 {
		t.Fatal("tick limit or ordering")
	}
	for range 31 {
		m.Tick(eye, floorHead)
	}
	if len(active) != 128 || len(c.requests) != 128 || m.placed[model.BlockPos{X: 15, Z: 9}].runtime != 0 {
		t.Fatal("visibility cap", len(active))
	}
	m.Tick(model.Vec3{X: 65.5, Y: .5, Z: .5}, floorHead)
	if len(active) != 1 || c.requests[128] != "out of range" {
		t.Fatal("distance limit")
	}
	m.Reset(true)
	if len(active) != 0 || len(m.placed) != 161 {
		t.Fatal("same-world reset")
	}
	m.Reset(false)
	if len(m.placed) != 0 || m.bytes != 0 {
		t.Fatal("reset")
	}
}

func TestLateResponses(t *testing.T) {
	cache := new(fakeCache)
	var sent []packet.Packet
	m := New(t.Context(), cache, func(pk packet.Packet) { sent = append(sent, pk) })
	m.Place(model.BlockPos{}, Texture{Property: "old"})
	m.Tick(model.Vec3{}, floorHead)
	m.Remove(model.BlockPos{})
	cache.pending[0] <- skin.Default()
	m.Tick(model.Vec3{}, floorHead)
	base := skin.Default()
	id := uuid.New()
	m.Wear(id, base, Texture{Property: "old"})
	m.Wear(id, base, Texture{Property: "new"})
	cache.pending[1] <- skin.Default()
	m.Tick(model.Vec3{}, floorHead)
	if len(sent) != 0 {
		t.Fatal("late result rendered")
	}
	head := skin.Default()
	head.SkinData[0] = 255
	cache.pending[2] <- head
	m.Tick(model.Vec3{}, floorHead)
	after := sent[0].(*packet.PlayerSkin)
	if after.UUID != id || after.Skin.SkinData[0] != 255 || base.SkinData[0] == 255 || after.Skin.SkinID == base.SkinID || !bytes.Equal(after.Skin.SkinData[4096:], base.SkinData[4096:]) {
		t.Fatal("head overlay damaged base skin")
	}
	m.Wear(id, base, Texture{Property: ""})
	if len(sent) != 2 || sent[1].(*packet.PlayerSkin).Skin.SkinID != base.SkinID {
		t.Fatal("skin not restored")
	}
	m.Wear(id, base, Texture{Property: "late"})
	m.Forget(id)
	cache.pending[3] <- head
	m.Tick(model.Vec3{}, floorHead)
	if len(sent) != 2 {
		t.Fatal("despawned player got skin")
	}
}

func TestHDAndInvalidProfiles(t *testing.T) {
	base := skin.Default()
	base.SkinImageWidth, base.SkinImageHeight = 128, 128
	base.SkinData = make([]byte, 128*128*4)
	base.CapeData = make([]byte, 64*32*4)
	base.CapeImageWidth, base.CapeImageHeight = 64, 32
	head := skin.Default()
	got := wear(base, head)
	if got.SkinData[0] != head.SkinData[0] || got.SkinData[4] != head.SkinData[0] || got.SkinData[128*4] != head.SkinData[0] || len(got.CapeData) == 0 {
		t.Fatal("failed to scale 128px skin")
	}
	for _, p := range []any{nil, 5, []any{map[string]any{"name": "textures", "value": strings.Repeat("x", 16385)}}, []any{map[string]any{"name": "other", "value": "ignored"}}} {
		if Textures(map[string]any{"properties": p}) != "" {
			t.Fatal("accepted invalid texture")
		}
	}
}

func TestWornGeometry(t *testing.T) {
	for _, arm := range []uint8{protocol.ArmSizeWide, protocol.ArmSizeSlim} {
		base := skin.Default()
		base.ArmSize = arm
		got := wear(base, skin.Default())
		if !json.Valid(got.SkinGeometry) || !bytes.Contains(got.SkinResourcePatch, []byte("geometry.isthmus.worn")) || (arm == protocol.ArmSizeSlim) != bytes.Contains(got.SkinGeometry, []byte(`"size":[3,12,4]`)) {
			t.Fatal("wrong arm width", arm)
		}
		base.SkinGeometry = bytes.ReplaceAll(got.SkinGeometry, []byte("geometry.isthmus.worn"), []byte("geometry.example"))
		base.SkinResourcePatch = []byte(`{"geometry":{"default":"geometry.example"}}`)
		if !bytes.Equal(wear(base, skin.Default()).SkinGeometry, base.SkinGeometry) {
			t.Fatal("replaced a custom model")
		}
	}
}

func TestProfileUpdate(t *testing.T) {
	profile := map[string]any{"name": "Test", "properties": []map[string]any{{"name": "textures", "value": "original", "signature": "example"}}}
	raw, err := nbt.MarshalEncoding(map[string]any{"profile": profile}, nbt.BigEndian)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := floorHead(model.BlockPos{})
	dim := model.Dimension{MinY: -64, Height: 384}
	be := model.BlockEntity{Type: 16, NBT: append([]byte{10}, raw[3:]...)}
	var changes []string
	hook := world.ActorHooks{Skull: func(_ model.BlockPos, p map[string]any) { changes = append(changes, Textures(p)) }}
	world.BlockEntityData(be, head, dim, hook)
	be.NBT = []byte{10, 0}
	world.BlockEntityData(be, head, dim, hook)
	if len(changes) != 2 || changes[0] != "original" || changes[1] != "" {
		t.Fatal(changes)
	}
}

func TestSkinTrust(t *testing.T) {
	java := skin.Default()
	local, err := skin.FromBedrock(java)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		s       protocol.Skin
		trusted bool
	}{
		{skull(java), true}, {wear(local, java), false}, {wear(java, java), true}, {wear(java, local), false},
	} {
		if got, ok := tc.s.Trusted.Value(); !ok || got != tc.trusted {
			t.Fatalf("skin trust = %v, want %v", got, tc.trusted)
		}
	}
}

func TestBedrockFace(t *testing.T) {
	cache := &fakeCache{}
	var sent []packet.Packet
	m := New(t.Context(), cache, func(pk packet.Packet) { sent = append(sent, pk) })
	face := Texture{Pixels: strings.Repeat("x", 64*16*4)}
	m.Place(model.BlockPos{}, face)
	m.Wear(uuid.New(), skin.Default(), face)
	m.Tick(model.Vec3{}, floorHead)
	if len(cache.requests) != 0 || len(sent) != 4 {
		t.Fatal("unexpected requests or packets", cache.requests, len(sent))
	}
	for i, s := range []protocol.Skin{sent[0].(*packet.PlayerSkin).Skin, sent[1].(*packet.PlayerList).Entries[0].Skin} {
		trusted, ok := s.Trusted.Value()
		if !ok || trusted != (i == 1) || string(s.SkinData[:4096]) != face.Pixels {
			t.Fatal("incorrect face pixels or trust level")
		}
	}
}

func TestLegacyHat(t *testing.T) {
	legacy := protocol.Skin{SkinImageWidth: 64, SkinImageHeight: 32, SkinData: bytes.Repeat([]byte{55, 22, 44, 255}, 64*32)}
	for _, s := range []protocol.Skin{skull(legacy), wear(skin.Default(), legacy)} {
		if !bytes.Contains(s.SkinGeometry, []byte(`"texture_height":64`)) {
			t.Fatal("Bedrock expands legacy skins to 64 rows before sampling UVs")
		}
		for y := range 16 {
			row := s.SkinData[y*256:][:256]
			if !bytes.Equal(row[:128], legacy.SkinData[:128]) || !bytes.Equal(row[128:], make([]byte, 128)) {
				t.Fatal("legacy hat obscured the face")
			}
		}
	}
	if legacy.SkinData[255] != 255 {
		t.Fatal("changed the cached texture")
	}
	legacy.SkinData[255] = 0
	if !bytes.Equal(skull(legacy).SkinData[:4096], legacy.SkinData[:4096]) {
		t.Fatal("removed a real hat")
	}
}

func TestStandEquipment(t *testing.T) {
	var sent []packet.Packet
	c := &fakeCache{skin: skin.Default()}
	m := New(t.Context(), c, func(pk packet.Packet) { sent = append(sent, pk) })
	pose := Pose{Yaw: 180, Scale: 1.16}
	equip := func() { m.Stand(3, Texture{Property: "head"}, func() Pose { return pose }) }
	equip()
	m.Tick(model.Vec3{}, nil)
	add := sent[1].(*packet.AddPlayer)
	if add.Yaw != pose.Yaw || add.EntityMetadata[protocol.EntityDataKeyScale] != pose.Scale {
		t.Fatal("stand pose")
	}
	pose.Position[0] = 1
	pose.Yaw = 45
	equip()
	m.Tick(model.Vec3{}, nil)
	move := sent[3].(*packet.MovePlayer)
	if move.EntityRuntimeID != add.EntityRuntimeID || move.Yaw != 45 || move.Position[0] != 1 || len(c.requests) != 1 {
		t.Fatal("stand did not move with its helmet")
	}
	m.Stand(3, Texture{}, nil)
	m.Tick(model.Vec3{}, nil)
	if len(sent) != 5 || sent[4].(*packet.RemoveActor).EntityUniqueID != int64(add.EntityRuntimeID) || m.bytes != 0 {
		t.Fatal("stale helmet")
	}
}

func TestTrustedSkullUsesOnlyFace(t *testing.T) {
	client, err := skin.FromBedrock(skin.Default())
	if err != nil {
		t.Fatal(err)
	}
	client.SkinResourcePatch = []byte("custom")
	client.SkinGeometry = []byte("custom")
	client.AnimationData = []byte("custom")
	client.CapeData = []byte("custom")
	client.PersonaSkin = true
	if skull(client).SkinData != nil {
		t.Fatal("sampled a persona atlas for a skull")
	}
	client.PersonaSkin = false
	client.PersonaPieces = []protocol.PersonaPiece{{PieceID: "custom"}}
	client.Animations = []protocol.SkinAnimation{{}}
	got := skull(client)
	want := skull(skin.Default())
	if trusted, _ := client.Trusted.Value(); trusted {
		t.Fatal("upgraded client skin")
	}
	if trusted, _ := got.Trusted.Value(); !trusted || got.SkinID != want.SkinID || !bytes.Equal(got.SkinResourcePatch, want.SkinResourcePatch) || !bytes.Equal(got.SkinGeometry, want.SkinGeometry) || len(got.CapeData)+len(got.AnimationData)+len(got.Animations)+len(got.PersonaPieces) != 0 || got.PersonaSkin {
		t.Fatal("client cosmetics reached a trusted skull")
	}
	if skull(protocol.Skin{}).SkinData != nil {
		t.Fatal("empty texture spawned an actor")
	}
}

func TestPersonaWear(t *testing.T) {
	id := uuid.New()
	cache := &fakeCache{}
	var got []protocol.Skin
	m := New(t.Context(), cache, func(pk packet.Packet) { got = append(got, pk.(*packet.PlayerSkin).Skin) })
	base := skin.Default()
	m.Wear(id, base, Texture{Property: "old"})
	base.PersonaSkin = true
	for _, width := range []uint32{64, 128, 256} {
		base.SkinImageWidth, base.SkinImageHeight = width, width
		base.SkinData = make([]byte, width*width*4)
		if look := wear(base, skin.Default()); &look.SkinData[0] != &base.SkinData[0] {
			t.Fatal("overwrote a persona atlas")
		}
		m.Wear(id, base, Texture{Property: "new"})
		m.Wear(id, base, Texture{})
	}
	cache.pending[0] <- skin.Default()
	m.Tick(model.Vec3{}, nil)
	if len(cache.requests) != 1 || len(got) != 1 || !got[0].PersonaSkin {
		t.Fatal("late helmet replaced a persona")
	}
}

func TestHeadScanSkipsSmallMoves(t *testing.T) {
	cache := &fakeCache{}
	var sent []packet.Packet
	m := New(t.Context(), cache, func(pk packet.Packet) { sent = append(sent, pk) })
	headState, _ := world.DefaultState("minecraft:player_head")
	for x := int32(1); x <= 5; x++ {
		m.Place(model.BlockPos{X: x}, Texture{Property: "p"})
	}
	pose := Pose{Position: mgl32.Vec3{2, 0, 0}, Scale: 1}
	m.Stand(9, Texture{Property: "s"}, func() Pose { return pose })
	block := func(model.BlockPos) (uint32, bool) { return headState, true }
	m.Tick(model.Vec3{}, block)
	for _, ch := range cache.pending {
		ch <- skin.Default()
	}
	m.Tick(model.Vec3{}, block)
	m.Tick(model.Vec3{}, block)

	// Moving < 1 block must not re-run selectHeads (m.last stays at origin).
	m.Tick(model.Vec3{X: 0.4}, block)
	if m.last != (model.Vec3{}) {
		t.Fatalf("small move triggered full head scan: last=%v", m.last)
	}
	// Moving the stand still emits MovePlayer without re-scanning placed heads.
	sent = nil
	pose.Yaw = 45
	m.Tick(model.Vec3{X: 0.4}, block)
	if len(sent) != 1 {
		t.Fatalf("expected 1 stand MovePlayer, got %d", len(sent))
	}
	if m.last != (model.Vec3{}) {
		t.Fatalf("stand rotation triggered full placed-head scan: last=%v", m.last)
	}
	// Moving >= 1 block updates m.last via full scan.
	m.Tick(model.Vec3{X: 1.5}, block)
	if m.last != (model.Vec3{X: 1.5}) {
		t.Fatalf("1.5-block move did not rescan: last=%v", m.last)
	}
}
