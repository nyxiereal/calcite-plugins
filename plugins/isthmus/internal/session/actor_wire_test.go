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

func TestClearSpawnerPreview(t *testing.T) {
	s := testBlocks().session
	state, _ := world.DefaultState("minecraft:spawner")
	s.terrain.set(model.BlockChange{State: state}, 0)
	var sent []packet.Packet
	s.writePacket = func(pk packet.Packet) error { sent = append(sent, pk); return nil }
	s.updateActor(java.BlockEntityUpdate{Entity: model.BlockEntity{Type: 9, NBT: []byte{10, 0}}})
	if len(sent) != 3 || sent[0].(*packet.UpdateBlock).NewBlockRuntimeID != world.NetworkID(0) || sent[1].(*packet.UpdateBlock).NewBlockRuntimeID != world.NetworkID(state) || sent[2].(*packet.BlockActorData).NBTData["id"] != "MobSpawner" {
		t.Fatal(sent)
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
