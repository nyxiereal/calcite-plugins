package session

import (
	"math"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestUseRouting(t *testing.T) {
	stone := world.Info(1)
	for _, item := range []string{"oak_boat", "water_bucket", "trident", "fishing_rod", "glass_bottle", "bow", "brush", "apple", "golden_apple"} {
		name := "minecraft:" + item
		if !rayUse(name, stone, false) || rayUse(name, world.Info(5543), false) || !rayUse(name, world.Info(5543), true) {
			t.Fatal(name)
		}
	}
	for _, item := range []string{"bone_meal", "flint_and_steel", "stone", "powder_snow_bucket", "pig_spawn_egg", "firework_rocket"} {
		if rayUse("minecraft:"+item, stone, false) {
			t.Fatal(item)
		}
	}
	if !rayUse("minecraft:pig_spawn_egg", world.Info(89), false) {
		t.Fatal("egg on water")
	}
	for i, pos := range []model.BlockPos{{Y: -1}, {Y: 1}, {Z: -1}, {Z: 1}, {X: -1}, {X: 1}} {
		if got := adjacent(model.BlockPos{}, int32(i)); got != pos {
			t.Fatal(got)
		}
	}
	rot := aim(model.Vec3{Y: 1}, java.BlockHit{Pos: model.BlockPos{X: 1}})
	if rot.Pitch != 45 || rot.Yaw != -90 {
		t.Fatal(rot)
	}
}

func TestBridgeAndRepeatedClick(t *testing.T) {
	a := testBlocks()
	key := interaction{face: 5}
	if a.duplicate(key, false) || !a.duplicate(key, false) {
		t.Fatal("duplicate initial click")
	}
	key.tick++
	if !a.duplicate(key, true) {
		t.Fatal("duplicate simulation")
	}
	key.pos.X++
	if a.duplicate(key, true) {
		t.Fatal("lost next bridge placement")
	}
	air := key
	air.face = -1
	if !a.duplicate(air, false) {
		t.Fatal("duplicate air click")
	}
	key.tick += 4
	if a.duplicate(key, true) {
		t.Fatal("lost held click")
	}
}

func TestInvalidUse(t *testing.T) {
	a := testBlocks()
	for _, u := range []p.UseItemTransactionData{
		{Hand: 2}, {BlockFace: 6}, {BlockPosition: p.BlockPos{8, 0, 0}}, {BlockPosition: p.BlockPos{-1, 0, 0}},
		{Position: [3]float32{0, float32(math.NaN())}}, {ClickedPosition: [3]float32{float32(math.Inf(1))}},
		{ClickedPosition: [3]float32{1.6}}, {HotBarSlot: 9},
	} {
		a.use(u, model.Rotation{})
	}
	if a.seq != 0 || a.lastUse != nil {
		t.Fatal("invalid interaction accepted")
	}
}

func TestSwingOrder(t *testing.T) {
	for _, touch := range []bool{false, true} {
		var q swingQueue
		animate := armSwing{animate: true}
		miss := armSwing{miss: true, touch: touch}
		if !touch && q.accept(1, animate) {
			t.Fatal("premature swing")
		}
		if !q.accept(1, miss) || q.pending || q.accept(1, miss) {
			t.Fatal(q)
		}
		for tick := uint64(1); tick <= 3; tick++ {
			if q.accept(tick, animate) || q.pending {
				t.Fatal(tick)
			}
		}
		if q.accept(4, animate) || !q.pending || !q.accept(5, armSwing{}) || q.pending {
			t.Fatal(q)
		}
	}
}
func TestPiercingWeapon(t *testing.T) {
	id, ok := items.JavaID("minecraft:diamond_spear")
	if !ok || !piercingWeapon(items.Stack{ID: id, Count: 1}) || piercingWeapon(items.Stack{}) {
		t.Fatal(id)
	}
}

func TestCompassTargets(t *testing.T) {
	var l lodestones
	at := items.Lodestone{Dimension: "minecraft:the_nether", X: 12, Y: -22, Z: -4}
	if l.track(at) != 1 || l.track(at) != 1 || len(l.targets) != 1 {
		t.Fatal(l)
	}
	if data := l.lookup(1).Payload; data["dim"] != int32(1) || data["id"] != "0x00000001" || data["pos"].([]int32)[1] != -22 {
		t.Fatal(data)
	}
	for _, id := range []int32{-1, 0, 2, math.MaxInt32} {
		if len(l.lookup(id).Payload) != 0 {
			t.Fatal(id)
		}
	}
}
func TestStaleCrossbow(t *testing.T) {
	loaded := p.ItemStack{NBTData: map[string]any{"chargedItem": map[string]any{"Count": byte(1)}}}
	if !staleCrossbow(loaded, p.ItemStack{}) || staleCrossbow(loaded, loaded) || staleCrossbow(p.ItemStack{}, loaded) {
		t.Fatal("crossbow charge check")
	}
}
