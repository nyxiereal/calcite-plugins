package world

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/df-mc/dragonfly/server/block/cube"
	dragonfly "github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func javaTag(t testing.TB, m compound) []byte {
	t.Helper()
	full, err := nbt.MarshalEncoding(m, nbt.BigEndian)
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte{10}, full[3:]...)
}

func chunkTags(t *testing.T, col model.Column, h ActorHooks) []compound {
	t.Helper()
	pk := EncodeWithActors(col, overworld, registry, h)
	br := dragonfly.DefaultBlockRegistry
	br.Finalize()
	buf := bytes.NewBuffer(pk.RawPayload)
	if _, err := chunk.NetworkDecodeBuffer(decoderRegistry{br, mode.air()}, buf, 24, cube.Range{-64, 319}); err != nil {
		t.Fatal(err)
	}
	return readActors(t, buf)
}

func testState(name string) uint32 { return facts.Blocks["minecraft:"+name].Default }

func TestStateActors(t *testing.T) {
	col := model.Column{Pos: model.ChunkPos{X: -2, Z: -3}, Sections: []model.Section{{}}}
	names := []string{"red_bed", "blue_bed", "potted_poppy", "potted_oak_sapling", "cauldron", "piston", "note_block", "blue_banner", "copper_golem_statue", "shulker_box"}
	changes := make([]model.BlockChange, len(names))
	for i, name := range names {
		id := testState(name)
		col.Sections[0].Blocks.Set(i, id)
		changes[i] = model.BlockChange{Pos: model.BlockPos{X: -32 + int32(i), Y: -64, Z: -48}, State: id}
	}
	tags := chunkTags(t, col, ActorHooks{})
	if len(tags) != len(names) {
		t.Fatalf("got %d actors for %d blocks", len(tags), len(names))
	}
	updates := SectionUpdates(changes, overworld)
	for i, color := range []byte{14, 11} {
		packets := BlockUpdate(changes[i], overworld)
		for _, n := range []compound{tags[i], packets[2].(*packet.BlockActorData).NBTData, updates[i+1].(*packet.BlockActorData).NBTData} {
			if n["color"] != color || n["x"] != int32(-32+i) || n["y"] != int32(-64) || n["z"] != int32(-48) {
				t.Fatalf("bad bed %v", n)
			}
		}
	}
	if obj(tags[2]["PlantBlock"])["name"] == obj(tags[3]["PlantBlock"])["name"] || tags[4]["PotionId"] != int16(-1) || tags[5]["id"] != "PistonArm" || tags[6]["id"] != "Music" || tags[7]["Base"] != int32(4) {
		t.Fatal(tags)
	}
	colors, plants, poses, rotations, faces := map[byte]bool{}, map[string]bool{}, map[int32]bool{}, map[float32]bool{}, map[byte]bool{}
	for _, a := range facts.Actors {
		pk := actorPacket(model.BlockPos{}, a, nil, ActorHooks{})
		if pk == nil {
			continue
		}
		n := pk.NBTData
		switch a.Kind {
		case "bed":
			colors[n["color"].(byte)] = true
		case "flower_pot":
			if o := obj(n["PlantBlock"]); o != nil {
				plants[fmt.Sprint(o)] = true
			}
		case "copper_golem_statue":
			poses[n["Pose"].(int32)] = true
		case "skull":
			if rotation, ok := n["Rotation"].(float32); ok {
				rotations[rotation] = true
			}
		case "shulker_box":
			faces[n["facing"].(byte)] = true
		}
	}
	if len(colors) != 16 || len(plants) != 39 || len(poses) != 4 || len(rotations) != 16 || len(faces) != 6 {
		t.Fatalf("beds %d plants %d poses %d rotations %d faces %d", len(colors), len(plants), len(poses), len(rotations), len(faces))
	}
}

func TestJavaActors(t *testing.T) {
	seen := map[string]bool{}
	for i, s := range states {
		a := facts.Actors[s.actor]
		if a.Kind == "" || a.Type < 0 || seen[a.Kind] {
			continue
		}
		seen[a.Kind] = true
		if facts.Types[a.Type] != a.Kind {
			t.Fatal("wrong actor registry ID")
		}
		be := model.BlockEntity{Type: uint32(a.Type), NBT: javaTag(t, compound{"CustomName": "test"})}
		pk := BlockEntityData(be, uint32(i), overworld, ActorHooks{})
		if a.Kind == "test_block" || a.Kind == "test_instance_block" {
			if pk != nil {
				t.Fatal("Java test block")
			}
			continue
		}
		if pk == nil || pk.NBTData["CustomName"] != "test" {
			t.Fatalf("missing %s", a.Kind)
		}
		raw, err := nbt.Marshal(pk.NBTData)
		if err != nil {
			t.Fatal(a.Kind, err)
		}
		var decoded compound
		if err = nbt.Unmarshal(raw, &decoded); err != nil || decoded["id"] != actorNames[a.Kind] {
			t.Fatal(a.Kind, err)
		}
		be.Type = math.MaxUint32
		if BlockEntityData(be, uint32(i), overworld, ActorHooks{}) != nil {
			t.Fatal("stale update")
		}
	}
	if len(seen) != 49 {
		t.Fatalf("tested %d Java types", len(seen))
	}
}

func TestActorContent(t *testing.T) {
	col := model.Column{Sections: []model.Section{{}}}
	skull := false
	h := ActorHooks{
		Skull:    func(p model.BlockPos, m compound) { skull = m["name"] == "player" && p.X == 1 },
		Item:     func(m compound) compound { return compound{"Name": m["id"], "Count": byte(1)} },
		EntityID: func(id [4]int32) (int64, bool) { return int64(id[2]), true },
	}
	add := func(id uint32, n compound) {
		i := len(col.BlockEntities)
		col.Sections[0].Blocks.Set(i, id)
		be := model.BlockEntity{Pos: model.BlockPos{X: int32(i), Y: -64}, Type: uint32(facts.Actors[states[id].actor].Type), NBT: javaTag(t, n)}
		col.BlockEntities = append(col.BlockEntities, be)
	}
	item := compound{"id": "minecraft:potato", "Slot": byte(2)}
	add(testState("oak_hanging_sign"), compound{"front_text": compound{"messages": []compound{{"text": "Hi", "extra": []string{"!"}}}, "color": "red", "has_glowing_text": byte(1)}, "back_text": compound{"messages": []string{"Bye"}, "color": "blue"}, "is_waxed": byte(1)})
	add(testState("player_head"), compound{"profile": compound{"name": "player"}})
	add(testState("campfire"), compound{"Items": []compound{item}, "CookingTimes": [4]int32{0, 0, 8, 0}})
	add(testState("vault"), compound{"shared_data": compound{"display_item": item}})
	add(testState("conduit"), compound{"Target": [4]int32{0, 1, 91, 3}})
	add(testState("red_banner"), compound{"patterns": []compound{{"pattern": "minecraft:cross", "color": "black"}}})
	add(testState("beacon"), compound{"primary_effect": "minecraft:speed"})
	for id, s := range states {
		a := facts.Actors[s.actor]
		if a.Name == "chest" && a.Props["facing"] == "north" && a.Props["type"] == "left" {
			add(uint32(id), compound{"CustomName": "pair"})
			break
		}
	}
	tags := chunkTags(t, col, h)
	if len(tags) != 8 {
		t.Fatal(tags)
	}
	f, b := obj(tags[0]["FrontText"]), obj(tags[0]["BackText"])
	if f["Text"] != "Hi!" || b["Text"] != "Bye" || f["SignTextColor"] == b["SignTextColor"] || f["IgnoreLighting"] != byte(1) || tags[0]["IsWaxed"] != byte(1) {
		t.Fatal(tags[0])
	}
	if !skull || tags[2]["ItemTime3"] != int32(8) || obj(tags[2]["Item3"])["Name"] != "minecraft:potato" || obj(tags[3]["display_item"])["Name"] != "minecraft:potato" || tags[4]["Target"] != int64(91) {
		t.Fatal(tags)
	}
	if tags[5]["Base"] != int32(1) || obj(list(tags[5]["Patterns"])[0])["Pattern"] != "cr" || tags[6]["primary"] != int32(1) || tags[7]["pairx"] != int32(8) || tags[7]["CustomName"] != "pair" {
		t.Fatal(tags)
	}
}

func TestActorLimits(t *testing.T) {
	id := testState("oak_sign")
	for _, bad := range [][]byte{{10, 9, 0, 0, 8, 127, 255, 255, 255}, {10, 11, 0, 0, 255, 255, 255, 255}, bytes.Repeat([]byte{10, 0, 0}, 80), make([]byte, maxActorBytes+1)} {
		if BlockEntityData(model.BlockEntity{Type: 7, NBT: bad}, id, overworld, ActorHooks{}) != nil {
			t.Fatal("bad NBT accepted")
		}
	}
	deep := []byte{10, 8, 0, 1, 'x', 0, 6, 0xed, 0xa0, 0xbd, 0xed, 0xb8, 0x80, 0}
	if n, ok := readActor(deep); !ok || n["x"] != "\U0001f600" {
		t.Fatal("modified UTF-8")
	}
	col := signs(t, 512, "")
	large := javaTag(t, compound{"CustomName": strings.Repeat("x", 2048)})
	for i := range col.BlockEntities {
		col.BlockEntities[i].NBT = large
	}
	if pk := Encode(col, overworld, registry); len(pk.RawPayload) > MaxPayload {
		t.Fatal("oversized chunk")
	}
	if got := len(chunkTags(t, col, ActorHooks{})); got == 0 || got >= 512 {
		t.Fatalf("unexpected actor count %d", got)
	}
}

func FuzzActor(f *testing.F) {
	f.Add(uint32(6891), javaTag(f, compound{"front_text": compound{"messages": []string{"abc"}}}))
	f.Add(uint32(5543), []byte{10, 9, 0, 0, 10, 127, 255, 255, 255})
	f.Add(uint32(math.MaxUint32), []byte{10, 0})
	f.Fuzz(func(t *testing.T, id uint32, b []byte) {
		a := facts.Actors[lookup(id).actor]
		if a.Kind == "" {
			id = 6891
			a = facts.Actors[states[id].actor]
		}
		pk := BlockEntityData(model.BlockEntity{Type: uint32(a.Type), NBT: b}, id, overworld, ActorHooks{})
		if pk != nil {
			raw, err := nbt.Marshal(pk.NBTData)
			if err != nil || len(raw) > maxActorBytes {
				t.Fatal(err)
			}
		}
	})
}

func signs(t testing.TB, count int, text string) model.Column {
	col := terrain()
	raw := javaTag(t, compound{"front_text": compound{"messages": []string{text, "line 2", "line 3", "line 4"}, "color": "blue", "has_glowing_text": byte(1)}, "back_text": compound{"messages": []string{"back"}}})
	for i := range count {
		col.Sections[8].Blocks.Set(i, 6892)
		col.BlockEntities = append(col.BlockEntities, model.BlockEntity{Pos: model.BlockPos{X: int32(i % 16), Y: int32(64 + i/256), Z: int32(i / 16 % 16)}, Type: 7, NBT: raw})
	}
	return col
}

func BenchmarkSigns(b *testing.B) {
	col := signs(b, 256, "Welcome to the server")
	size := len(Encode(col, overworld, registry).RawPayload)
	b.ReportAllocs()
	for b.Loop() {
		Encode(col, overworld, registry)
	}
	b.ReportMetric(float64(size), "payload-B")
}

func TestActorLookups(t *testing.T) {
	if !Waterlogged(16002) || Waterlogged(16003) || Waterlogged(math.MaxUint32) {
		t.Fatal("water layer")
	}
	id := testState("trial_spawner")
	const ticks = int64(1 << 35)
	be := model.BlockEntity{Type: uint32(facts.Actors[lookup(id).actor].Type), NBT: javaTag(t, compound{"next_mob_spawns_at": ticks})}
	if pk := BlockEntityData(be, id, overworld, ActorHooks{}); pk == nil || pk.NBTData["next_mob_spawns_at"] != ticks {
		t.Fatal("truncated trial spawner timer")
	}
}
