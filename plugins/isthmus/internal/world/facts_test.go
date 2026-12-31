package world

import (
	dragonfly "github.com/df-mc/dragonfly/server/world"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"testing"
)

func TestFacts(t *testing.T) {
	for id := range uint32(stateCount) {
		p := Info(id)
		if p.Name == "" || p.Hardness < -1 {
			t.Fatalf("bad facts for %d", id)
		}
		if (Collision(id) == Solid) != (len(CollisionBoxes(id, model.BlockPos{})) > 0) {
			t.Fatalf("collision for %d", id)
		}
		_ = OutlineBoxes(id, model.BlockPos{X: -123, Z: 456})
	}
	if got := CollisionBoxes(5543, model.BlockPos{}); len(got) != 1 || got[0] != (Box{.0625, 0, .0625, .9375, .875, .9375}) {
		t.Fatalf("chest %v", got)
	}
	if CollisionBoxes(19465, model.BlockPos{X: 1, Z: 5})[0] == CollisionBoxes(19465, model.BlockPos{})[0] {
		t.Fatal("bamboo offset ignored")
	}
	if !Info(5543).ConsumesClick || Info(1).Sounds.Break != "minecraft:block.stone.break" {
		t.Fatal("missing use or sound hint")
	}
	if len(VoxelShapes().Shapes) == 0 || len(BiomeDefinitions().BiomeDefinitions) == 0 {
		t.Fatal("missing startup packets")
	}
	for name, id := range biomeIDs {
		if _, ok := dragonfly.BiomeByID(int(id)); !ok {
			t.Errorf("%s missing biome %d", name, id)
		}
	}
	for sky, id := range map[string]int32{"overworld": 0, "none": 1, "end": 2, "": 0} {
		if DimensionID(model.Dimension{Name: "custom:sky", Skybox: sky}) != id {
			t.Fatal(sky)
		}
	}
}

func TestMining(t *testing.T) {
	pick := Mining{Tool: "minecraft:diamond_pickaxe"}
	if BreakTicks(1, pick) != 6 || BreakTicks(1, Mining{}) != 150 || BreakTicks(88, pick) != -1 || BreakTicks(4926, pick) != 0 {
		t.Fatal("wrong break times")
	}
	if speed, ok := ToolRule(4925, "iron_pickaxe"); ok || speed != 6 {
		t.Fatalf("iron pickaxe on obsidian %g %t", speed, ok)
	}
	boosted := Mining{Tool: "diamond_pickaxe", Efficiency: 5, Haste: 2}
	if BreakTicks(1, boosted) != 0 {
		t.Fatal("haste and efficiency")
	}
	slowed := Mining{Tool: "diamond_pickaxe", Fatigue: 2, Underwater: true, Airborne: true}
	if got := BreakProgress(1, slowed); got < .00063999 || got > .00064001 {
		t.Fatalf("fatigue and environment %g", got)
	}
	yes, no, fast := true, false, float32(10)
	pick.Component = &ToolComponent{DefaultSpeed: 2, Rules: []MiningRule{
		{Blocks: []int32{1}, CorrectForDrops: &no},
		{Tag: "plugin:custom", Speed: &fast, CorrectForDrops: &yes},
	}}
	pick.BlockTags = map[string][]int32{"plugin:custom": {1}}
	if v, ok := pick.Rule(1); v != 10 || ok {
		t.Fatal("ordered tool override")
	}
	if v, _ := pick.Rule(4925); v != 2 {
		t.Fatal("custom default speed")
	}
}

func TestDefaultState(t *testing.T) {
	for name, block := range facts.Blocks {
		id, ok := DefaultState(name)
		if !ok || id != block.Default || Info(id).Name != name {
			t.Fatalf("%s maps to %d", name, id)
		}
	}
	if id, ok := DefaultState("minecraft:chest"); !ok || id != 5544 {
		t.Fatalf("default chest %d", id)
	}
	for _, name := range []string{"", "chest", "custom:chest"} {
		if _, ok := DefaultState(name); ok {
			t.Fatalf("unexpected block %q", name)
		}
	}
}

func TestProperty(t *testing.T) {
	for name, b := range facts.Blocks {
		for key, values := range b.Values {
			for want, delta := range values {
				if got := Property(b.Base+delta, key); got != want {
					t.Fatalf("%s %s: %q, want %q", name, key, got, want)
				}
			}
		}
	}
	if Property(^uint32(0), "open") != "" || Property(1, "unknown") != "" {
		t.Fatal("unexpected property")
	}
}

func TestWithProperty(t *testing.T) {
	id := testState("oak_door")
	upper := WithProperty(id, "half", "upper")
	open := WithProperty(upper, "open", "true")
	if Property(open, "half") != "upper" || Property(open, "open") != "true" || WithProperty(open, "open", "false") != upper || WithProperty(id, "half", "unknown") != id || WithProperty(id, "missing", "north") != id || WithProperty(^uint32(0), "open", "true") != ^uint32(0) {
		t.Fatal(id, upper, open)
	}
}

func TestPistonMovable(t *testing.T) {
	for _, name := range []string{"obsidian", "respawn_anchor", "reinforced_deepslate", "chest", "piston_head", "oak_sign", "torch", "bedrock", "air"} {
		id := testState(name)
		if PistonMovable(id, true) || PistonMovable(id, false) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"stone", "slime_block", "honey_block", "piston", "sticky_piston", "oak_slab"} {
		id := testState(name)
		if !PistonMovable(id, true) || !PistonMovable(id, false) {
			t.Fatal(name)
		}
	}
	id := testState("white_glazed_terracotta")
	if !PistonMovable(id, true) || PistonMovable(id, false) || PistonMovable(WithProperty(testState("piston"), "extended", "true"), true) || PistonMovable(^uint32(0), true) {
		t.Fatal("push rules")
	}
}
