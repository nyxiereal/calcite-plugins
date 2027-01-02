package session

import (
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/heads"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestClearActorPreview(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		kind     uint32
	}{
		{"minecraft:spawner", "MobSpawner", 9}, {"minecraft:structure_block", "StructureBlock", 21},
	} {
		s := testBlocks().session
		state, _ := world.DefaultState(tc.name)
		s.terrain.set(model.BlockChange{State: state}, 0)
		var sent []packet.Packet
		rules := bedrockRules{t: t}
		s.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
		s.updateActor(java.BlockEntityUpdate{Entity: model.BlockEntity{Type: tc.kind, NBT: []byte{10, 0}}})
		if len(sent) != 3 || sent[0].(*packet.UpdateBlock).NewBlockRuntimeID != world.NetworkID(0) || sent[1].(*packet.UpdateBlock).NewBlockRuntimeID != world.NetworkID(state) || sent[2].(*packet.BlockActorData).NBTData["id"] != tc.id {
			t.Fatal(tc.name, sent)
		}
	}
}

func TestStructureOutline(t *testing.T) {
	s := testBlocks().session
	state, _ := world.DefaultState("minecraft:structure_block")
	s.terrain.set(model.BlockChange{State: state}, 0)
	for size, want := range map[int32]int{0: 3, 2: 1} {
		var sent []packet.Packet
		rules := bedrockRules{t: t}
		s.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
		b, err := nbt.MarshalEncoding(map[string]any{"sizeX": size, "sizeY": int32(0), "sizeZ": int32(0), "name": "house", "mode": "SAVE"}, nbt.BigEndian)
		if err != nil {
			t.Fatal(err)
		}
		s.updateActor(java.BlockEntityUpdate{Entity: model.BlockEntity{Type: 21, NBT: append([]byte{10}, b[3:]...)}})
		if len(sent) != want {
			t.Fatal(size, sent)
		}
	}
}

func TestPistonIntArray(t *testing.T) {
	arm := pistonMotion{blocks: []model.BlockChange{{Pos: model.BlockPos{X: 1, Y: -44, Z: 3}}}}
	for step, want := range map[int]any{0: [3]int32{1, -44, 3}, 3: [0]int32{}} {
		arm.step = step
		b, err := nbt.Marshal(arm.arm().NBTData)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err = nbt.Unmarshal(b, &got); err != nil || !reflect.DeepEqual(got["AttachedBlocks"], want) {
			t.Fatalf("step %d: %T %v %v", step, got["AttachedBlocks"], got, err)
		}
	}
}

func TestCachedHeadOwner(t *testing.T) {
	s := testBlocks().session
	cache, err := skin.New("")
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	s.skins = cache
	owner := uuid.UUID{0: 2, 15: 1}
	cache.RememberHead(owner, skin.Default())
	s.handlers = make(map[reflect.Type][]func(any))
	var seen skullProfile
	on(s, func(e skullProfile) { seen = e })
	s.actorHooks().Skull(model.BlockPos{}, map[string]any{"id": []int32{2 << 24, 0, 0, 1}})
	if seen.owner != owner {
		t.Fatal(seen.owner)
	}
	want := heads.Texture{Pixels: cache.Head(owner)}
	if want.Pixels == "" || s.headTexture(seen.texture, seen.owner) != want || s.headTexture("java", owner) != (heads.Texture{Property: "java"}) {
		t.Fatal("wrong profile precedence")
	}
	id, _ := items.JavaID("minecraft:player_head")
	raw := append([]byte{0, 0, 1}, owner[:]...)
	raw = append(raw, 0, 0, 0, 0, 0)
	stack := items.Stack{ID: id, Count: 1, Added: []items.Component{{Type: 73, Data: raw}}}
	if s.helmetTexture(stack) != want {
		t.Fatal("missing helmet texture")
	}
	s.config.Unverified = true
	if s.helmetTexture(stack) != (heads.Texture{}) {
		t.Fatal("unverified session used cache")
	}
}

func TestPushedPiston(t *testing.T) {
	arm := pistonMotion{extending: true, face: 5}
	state, _ := world.DefaultState("minecraft:sticky_piston")
	moved := arm.moved(model.BlockChange{Pos: model.BlockPos{X: 1, Y: -44, Z: 3}, State: state})
	entity, ok := moved.NBTData["movingEntity"].(map[string]any)
	if !ok || entity["id"] != "PistonArm" || entity["Sticky"] != byte(1) || entity["x"] != int32(2) || entity["y"] != int32(-44) {
		t.Fatal(moved)
	}
	if arm.moved(model.BlockChange{State: 1}).NBTData["movingEntity"] != nil {
		t.Fatal("unexpected stone actor")
	}
}

func TestPotWobble(t *testing.T) {
	s := testBlocks().session
	state, _ := world.DefaultState("minecraft:decorated_pot")
	s.terrain.set(model.BlockChange{State: state}, 0)
	b, err := nbt.MarshalEncoding(map[string]any{"sherds": []string{"minecraft:angler_pottery_sherd"}}, nbt.BigEndian)
	if err != nil {
		t.Fatal(err)
	}
	s.terrain.columns[model.ChunkPos{}].BlockEntities = []model.BlockEntity{{Type: 41, NBT: append([]byte{10}, b[3:]...)}}
	rules := bedrockRules{t: t}
	var sent []packet.Packet
	s.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
	for i := range 3 {
		s.blockEvent(java.BlockEvent{BlockID: world.Info(state).BlockID, Action: 1, Param: byte(i)}, nil)
	}
	if len(sent) != 2 {
		t.Fatal(sent)
	}
	for i, pk := range sent {
		n := pk.(*packet.BlockActorData).NBTData
		if n["animation"] != byte(2-i) || n["sherds"].([]string)[0] != "minecraft:angler_pottery_sherd" {
			t.Fatal(n)
		}
	}
}

func TestPostponedBlockArrivesBeforeItsText(t *testing.T) {
	s := testBlocks().session
	state, _ := world.DefaultState("minecraft:oak_sign")
	s.terrain.set(model.BlockChange{State: state}, 0)
	s.terrain.pendingBlocks = map[model.BlockPos]uint32{{}: state}
	var sent []packet.Packet
	rules := bedrockRules{t: t}
	s.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
	s.updateActor(java.BlockEntityUpdate{Entity: model.BlockEntity{Type: 7, NBT: []byte{10, 0}}})
	if len(sent) < 2 || len(s.terrain.pendingBlocks) != 0 {
		t.Fatal(sent)
	}
	block, ok := sent[0].(*packet.UpdateBlock)
	if _, text := sent[len(sent)-1].(*packet.BlockActorData); !ok || !text || block.NewBlockRuntimeID != world.NetworkID(state) {
		t.Fatal(sent)
	}
}
