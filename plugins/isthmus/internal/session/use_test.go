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
	for _, item := range []string{"oak_boat", "water_bucket", "trident", "fishing_rod", "glass_bottle", "bow", "brush", "apple", "golden_apple", "snowball", "blue_egg", "wind_charge", "experience_bottle", "written_book", "ender_eye", "red_bundle", "iron_boots", "elytra"} {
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
	if rayUse("minecraft:ender_eye", world.Info(testBlock(t, "end_portal_frame")), false) {
		t.Fatal("eye on a portal frame")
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
	// A client tick restart must not underflow and suppress the next click.
	key.tick = 1
	if a.duplicate(key, true) {
		t.Fatal("blocked click after tick restart")
	}
}

func TestBurstClicksAndSwingsUseClientTick(t *testing.T) {
	a := testBlocks()
	a.clock = 50
	a.clientTick = 100
	if a.duplicate(interaction{tick: a.inputTick(), face: 5}, false) {
		t.Fatal("dropped first click")
	}
	// Same server tick, three client ticks later in a catch-up burst.
	a.clientTick = 103
	if a.duplicate(interaction{tick: a.inputTick(), face: -1}, false) {
		t.Fatal("dropped air click in burst")
	}
	a.clientTick = 107
	if a.duplicate(interaction{tick: a.inputTick(), face: 5}, true) {
		t.Fatal("dropped held click in burst")
	}
	var q swingQueue
	if !q.accept(100, armSwing{miss: true}) {
		t.Fatal("dropped first swing")
	}
	if !q.accept(101, armSwing{miss: true}) {
		t.Fatal("dropped next client-tick swing")
	}
	// Backwards jump after dimension change or respawn must not leave next stuck.
	if !q.accept(1, armSwing{miss: true}) {
		t.Fatal("blocked swing after tick restart")
	}
	if q.accept(1, armSwing{animate: true}) || q.pending {
		t.Fatal("duplicate animate after restart")
	}
	if q.accept(0, armSwing{animate: true}) || !q.pending {
		t.Fatal("blocked animate after backwards jump")
	}
	// Near uint64 max must not wrap.
	q = swingQueue{}
	if !q.accept(math.MaxUint64, armSwing{miss: true}) || q.accept(math.MaxUint64, armSwing{miss: true}) {
		t.Fatal("max uint64 swing handling failed")
	}
}

func TestInvalidUse(t *testing.T) {
	a := testBlocks()
	a.writePacket = (&bedrockRules{t: t}).write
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

func testBlock(t *testing.T, name string) uint32 {
	t.Helper()
	id, ok := world.DefaultState("minecraft:" + name)
	if !ok {
		t.Fatal(name)
	}
	return id
}

func testComponentID(t *testing.T, name string) int32 {
	t.Helper()
	for id := range int32(512) {
		if items.ComponentName(id) == name {
			return id
		}
	}
	t.Fatalf("missing component %s", name)
	return 0
}

func TestRecentHeldStackIDs(t *testing.T) {
	inv := testInventory()
	slot := &inv.player[36]
	stoneID, _ := items.JavaID("minecraft:stone")
	swordID, _ := items.JavaID("minecraft:diamond_sword")
	dmgType := testComponentID(t, "minecraft:damage")
	nameType := testComponentID(t, "minecraft:custom_name")

	// Count decrement from the server keeps the previous stack ID valid.
	inv.set(slot, items.Stack{ID: stoneID, Count: 64}, 0)
	first := slot.view
	inv.set(slot, items.Stack{ID: stoneID, Count: 63}, 0)
	if !slot.matchesHeld(first) {
		t.Fatal("rejected delayed click after count decrement")
	}
	// A player swap to a smaller stack of the same item must not keep the old ID.
	inv.set(slot, items.Stack{ID: stoneID, Count: 32}, -1)
	if slot.matchesHeld(first) {
		t.Fatal("accepted old ID after player swap")
	}
	// A server replacement with a larger stack of the same item must not keep the old ID.
	swapped := slot.view
	inv.set(slot, items.Stack{ID: stoneID, Count: 64}, 0)
	if slot.matchesHeld(swapped) {
		t.Fatal("accepted old ID after larger stack replacement")
	}

	// Durability wear on an otherwise identical tool keeps the old ID.
	tag := items.Component{Type: nameType, Data: []byte{8, 0, 1, 'A'}}
	inv.set(slot, items.Stack{ID: swordID, Count: 1, Added: []items.Component{tag}}, 0)
	fresh := slot.view
	inv.set(slot, items.Stack{ID: swordID, Count: 1, Added: []items.Component{tag, {Type: dmgType, Data: []byte{1}}}}, 0)
	if !slot.matchesHeld(fresh) {
		t.Fatal("rejected delayed hit after first durability tick")
	}
	usedOnce := slot.view
	inv.set(slot, items.Stack{ID: swordID, Count: 1, Added: []items.Component{tag, {Type: dmgType, Data: []byte{2}}}}, 0)
	if !slot.matchesHeld(fresh) || !slot.matchesHeld(usedOnce) {
		t.Fatal("rejected delayed hit after second durability tick")
	}
	// Replacing with a sword that has different components must reject the old ID.
	inv.set(slot, items.Stack{ID: swordID, Count: 1, Added: []items.Component{{Type: nameType, Data: []byte{8, 0, 1, 'B'}}, {Type: dmgType, Data: []byte{3}}}}, 0)
	if slot.matchesHeld(usedOnce) {
		t.Fatal("accepted old ID after component change")
	}
	// Replacing with a less-damaged sword of the same type must reject the old ID.
	worn := slot.view
	inv.set(slot, items.Stack{ID: swordID, Count: 1, Added: []items.Component{{Type: nameType, Data: []byte{8, 0, 1, 'B'}}, {Type: dmgType, Data: []byte{1}}}}, 0)
	if slot.matchesHeld(worn) {
		t.Fatal("accepted old ID after fresher sword swap")
	}
}
