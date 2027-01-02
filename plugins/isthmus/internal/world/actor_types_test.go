package world

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

func TestActorRenderer(t *testing.T) {
	h := ActorHooks{Render: func(v any) string { return "translated " + plainText(v) }}
	makeTag := func(name string, tag compound) compound {
		return actorPacket(model.BlockPos{}, facts.Actors[lookup(testState(name)).actor], tag, h).NBTData
	}
	c := makeTag("command_block", compound{"CustomName": "test", "LastOutput": "output"})
	s := makeTag("oak_sign", compound{"front_text": compound{"messages": []any{"first"}}})
	if c["CustomName"] != "translated test" || c["LastOutput"] != "translated output" || obj(s["FrontText"])["Text"] != "translated first" {
		t.Fatal(c, s)
	}
}

func TestGatewayExit(t *testing.T) {
	id := testState("end_gateway")
	for _, tc := range []struct {
		tag  compound
		want []int32
	}{
		{nil, []int32{0, 0, 0}},
		{compound{"ExitPortal": compound{"X": int32(-7), "Y": int32(90), "Z": int32(3)}}, []int32{-7, 90, 3}},
		{compound{"exit_portal": [3]int32{6, 7, 8}}, []int32{6, 7, 8}},
		{compound{"exit_portal": [2]int32{6, 7}}, []int32{0, 0, 0}},
	} {
		if tc.tag == nil {
			tc.tag = compound{}
		}
		tc.tag["Age"] = int64(1<<35 + 19)
		be := model.BlockEntity{Type: uint32(facts.Actors[lookup(id).actor].Type), NBT: javaTag(t, tc.tag)}
		pk := BlockEntityData(be, id, overworld, ActorHooks{})
		raw, err := nbt.Marshal(pk.NBTData)
		if err != nil {
			t.Fatal(err)
		}
		var out compound
		if err = nbt.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		exit, _ := out["ExitPortal"].([]int32)
		if out["Age"] != int32(19) || len(exit) != 3 {
			t.Fatal(out)
		}
		for i, v := range exit {
			if v != tc.want[i] {
				t.Fatal(out)
			}
		}
	}
}

func TestActorProperties(t *testing.T) {
	for _, tc := range []struct{ name, key string }{{"note_block", "note"}, {"piston", "facing"}, {"player_wall_head", "facing"}, {"player_head", "rotation"}} {
		id := testState(tc.name)
		p := ActorProperties(id)
		if p[tc.key] == "" {
			t.Fatalf("no %s on %s", tc.key, tc.name)
		}
		delete(p, tc.key)
		if ActorProperties(id)[tc.key] == "" {
			t.Fatal("changed the table")
		}
	}
	tag := MovingBlock(89)
	if tag["name"] != "minecraft:water" || obj(tag["states"])["liquid_depth"] != int32(0) {
		t.Fatal(tag)
	}
	delete(obj(tag["states"]), "liquid_depth")
	if obj(MovingBlock(89)["states"])["liquid_depth"] == nil || MovingBlock(math.MaxUint32)["name"] != "minecraft:info_update" {
		t.Fatal("wrong moving block")
	}
}

func TestActorWriteBound(t *testing.T) {
	var b actorBuffer
	if writeActor(&b, compound{"large": strings.Repeat("x", maxActorBytes)}) || b.Len() > maxActorBytes {
		t.Fatal("unbounded actor")
	}
}

// Compare decoded wire values. Numeric equality alone would miss a byte in
// place of an int or TAG_Int_Array in place of TAG_List.
func TestBedrockActorTypes(t *testing.T) {
	h := ActorHooks{
		Item:        func(v compound) compound { return compound{"Name": str(v["id"]), "Count": byte(1), "Damage": int16(0)} },
		EntityID:    func(v [4]int32) (int64, bool) { return int64(v[3]), true },
		SpawnEntity: func(string) (string, float32, float32) { return "minecraft:zombie_pigman", .6, 1.95 },
	}
	stone := compound{"id": "minecraft:stone", "Slot": byte(2)}
	stack := compound{"Name": "minecraft:stone", "Count": byte(1), "Damage": int16(0)}
	spawn := compound{"entity": compound{"id": "minecraft:zombified_piglin"}}
	side := compound{"Text": "", "IgnoreLighting": byte(0)}
	for _, tc := range []struct {
		name, id string
		in, want compound
	}{
		{"oak_sign", "Sign", nil, compound{"FrontText": side, "BackText": side, "IsWaxed": byte(0)}},
		{"oak_hanging_sign", "HangingSign", compound{"front_text": compound{"messages": []any{strings.Repeat("W", 18)}, "color": "black"}}, compound{"FrontText": compound{"Text": "WWWWWWWWW", "IgnoreLighting": byte(0), "SignTextColor": int32(-16777216)}, "BackText": side, "IsWaxed": byte(0)}},
		{"oak_shelf", "Shelf", compound{"Items": []any{stone}}, compound{"Items": []any{emptyItem(), emptyItem(), stack}}},
		{"campfire", "Campfire", compound{"Items": []any{stone}}, compound{"Item3": stack}},
		{"suspicious_gravel", "BrushableBlock", compound{"item": stone, "hit_direction": int8(-1)}, compound{}},
		{"suspicious_sand", "BrushableBlock", compound{"item": stone, "hit_direction": int8(3)}, compound{"item": compound{"Name": "minecraft:stone", "Count": byte(1)}, "brush_direction": byte(3), "brush_count": int32(0), "type": "suspicious_sand"}},
		{"decorated_pot", "DecoratedPot", compound{"sherds": compound{"back": compound{"id": "minecraft:heart_pottery_sherd"}, "right": compound{"id": "minecraft:brick", "components": compound{"minecraft:provides_pottery_pattern": "minecraft:skull"}}}}, compound{"sherds": []any{"minecraft:heart_pottery_sherd", "minecraft:brick", "minecraft:skull_pottery_sherd", "minecraft:brick"}}},
		{"beacon", "Beacon", compound{"primary": int32(-1), "secondary_effect": "minecraft:speed"}, compound{"primary": int32(0), "secondary": int32(1), "Levels": int32(0)}},
		{"command_block", "CommandBlock", nil, compound{"CustomName": "", "Command": "", "LastOutput": "", "LastExecution": int64(0), "SuccessCount": int32(0), "auto": byte(0), "TrackOutput": byte(0), "powered": byte(0), "conditionMet": byte(0), "conditionalMode": byte(0), "UpdateLastExecution": byte(0)}},
		{"structure_block", "StructureBlock", compound{"mode": "LOAD", "sizeX": int32(8), "sizeZ": int32(4), "mirror": "FRONT_BACK", "rotation": "CLOCKWISE_90", "integrity": float32(.75)}, compound{"data": int32(2), "dataField": "", "structureName": "", "rotation": byte(1), "mirror": byte(1), "seed": int64(0), "integrity": float32(.75), "xStructureSize": int32(8), "yStructureSize": int32(0), "zStructureSize": int32(4), "xStructureOffset": int32(-3), "yStructureOffset": int32(0), "zStructureOffset": int32(-7), "isPowered": byte(0), "ignoreEntities": byte(0), "showBoundingBox": byte(0)}},
		{"spawner", "MobSpawner", compound{"SpawnData": spawn, "Delay": int16(77)}, compound{"Delay": int16(77), "EntityIdentifier": "minecraft:zombified_piglin", "DisplayEntityWidth": float32(.6), "DisplayEntityHeight": float32(1.95), "DisplayEntityScale": float32(1), "isMovable": byte(1)}},
		{"trial_spawner", "TrialSpawner", compound{"spawn_data": spawn}, compound{"spawn_data": compound{"TypeId": "minecraft:zombie_pigman", "Weight": int32(1)}}},
		{"trial_spawner", "TrialSpawner", nil, compound{}},
		{"vault", "Vault", compound{"shared_data": compound{"connected_players": []any{[]int32{0, 0, 0, 42}}}}, compound{"display_item": emptyItem(), "connected_players": []int64{42}, "connected_particle_range": float32(4.5)}},
		{"sticky_piston", "PistonArm", nil, compound{"Sticky": byte(1), "State": byte(0), "NewState": byte(0), "Progress": float32(0), "LastProgress": float32(0), "isMovable": byte(0)}},
		{"copper_golem_statue", "CopperGolemStatue", nil, compound{"Pose": int32(0), "isMovable": byte(0)}},
		{"player_head", "Skull", nil, compound{"Rotation": float32(0)}},
		{"player_wall_head", "Skull", nil, compound{}},
		{"shulker_box", "ShulkerBox", nil, compound{"facing": byte(1)}},
		{"red_banner", "Banner", nil, compound{"Base": int32(1)}},
		{"potent_sulfur", "PotentSulfurBlock", nil, compound{"countdown": int32(0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := facts.Actors[lookup(testState(tc.name)).actor]
			p := actorPacket(model.BlockPos{X: 1, Y: -4, Z: 5}, a, tc.in, h)
			if p == nil {
				t.Fatal("missing actor")
			}
			b, err := nbt.Marshal(p.NBTData)
			if err != nil {
				t.Fatal(err)
			}
			var got compound
			if err = nbt.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			tc.want["id"], tc.want["x"], tc.want["y"], tc.want["z"] = tc.id, int32(1), int32(-4), int32(5)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestChestLead(t *testing.T) {
	for _, side := range []string{"left", "right"} {
		id := WithProperty(testState("trapped_chest"), "type", side)
		n := actorPacket(model.BlockPos{}, facts.Actors[lookup(id).actor], nil, ActorHooks{}).NBTData
		if side == "right" && n["pairlead"] != int32(1) || side == "left" && n["pairlead"] != nil {
			t.Fatal(n)
		}
	}
}

func TestJigsawJoint(t *testing.T) {
	for orientation, want := range map[string]string{"north_up": "aligned", "up_north": "rollable", "down_east": "rollable"} {
		id := WithProperty(testState("jigsaw"), "orientation", orientation)
		n := actorPacket(model.BlockPos{}, facts.Actors[lookup(id).actor], nil, ActorHooks{}).NBTData
		if n["joint"] != want {
			t.Fatal(orientation, n)
		}
	}
}

func TestOminousBanner(t *testing.T) {
	var layers []any
	for i, p := range []string{"rhombus", "stripe_bottom", "stripe_center", "border", "stripe_middle", "half_horizontal", "circle", "border"} {
		color := []string{"cyan", "light_gray", "gray", "light_gray", "black", "light_gray", "light_gray", "black"}[i]
		layers = append(layers, compound{"pattern": p, "color": color})
	}
	n := actorPacket(model.BlockPos{}, facts.Actors[lookup(testState("white_banner")).actor], compound{"patterns": layers}, ActorHooks{}).NBTData
	if n["Type"] != int32(1) || n["Patterns"] != nil {
		t.Fatal(n)
	}
}

func TestSignWrap(t *testing.T) {
	for _, tc := range []struct {
		in, out [4]string
		hanging bool
	}{
		{[4]string{"abcdefghij klmnop", "next"}, [4]string{"abcdefghij", "klmnop", "next"}, false},
		{[4]string{"abcdefghij ABC", "next"}, [4]string{"abcdefghij", "ABC", "next"}, true},
		{[4]string{"AAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBBB"}, [4]string{"AAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBB", "B"}, false},
		{[4]string{"", "x", "y", strings.Repeat("W", 18)}, [4]string{"", "x", "y", "WWWWWWWWWW"}, true},
	} {
		if got := WrapSign(tc.in, tc.hanging); got != tc.out {
			t.Fatal(got, tc.out)
		}
	}
}

// The client crashes on a lectern that has a book but doesn't say which.
func TestLecternBook(t *testing.T) {
	seen := 0
	for id := range uint32(len(facts.States)) {
		a := facts.Actors[lookup(id).actor]
		if a.Kind != "lectern" {
			continue
		}
		pk := BlockEntityData(model.BlockEntity{Type: uint32(a.Type)}, id, overworld, ActorHooks{})
		if pk == nil {
			t.Fatal(id)
		}
		_, book := pk.NBTData["book"]
		if has := a.Props["has_book"] == "true"; book != has || (pk.NBTData["hasBook"] == byte(1)) != has || (pk.NBTData["totalPages"] == int32(0)) == has {
			t.Fatal(pk.NBTData)
		}
		seen++
	}
	if seen != 16 {
		t.Fatal(seen)
	}
}
