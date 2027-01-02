package session

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func testBlocks() *blockActions {
	s := &session{}
	s.joined.Dimension = model.Dimension{Height: 16}
	s.inventory = &inventory{session: s}
	s.inventory.menu = &s.inventory.own
	col := &model.Column{Sections: []model.Section{{}}}
	s.terrain.columns = map[model.ChunkPos]*model.Column{{}: col}
	s.pos.Pos = model.Vec3{X: .5, Y: 1, Z: .5}
	col.Sections[0].Blocks.Set(0, 1)
	return &blockActions{session: s, predictions: make(map[model.BlockPos]int32), budget: 24}
}

func TestDigSpeed(t *testing.T) {
	a := testBlocks()
	d := &excavation{digTarget: digTarget{state: 1}, rule: world.Mining{Tool: "diamond_pickaxe", Efficiency: 2}}
	base := a.speed(d)
	if math.Abs(float64(base-13.0/45)) > 1e-6 {
		t.Fatal(base)
	}
	a.miningEffect(java.MobEffect{Effect: 2, Duration: 2})
	a.miningEffect(java.MobEffect{Effect: 3, Amplifier: 1, Duration: 2})
	a.miningEffect(java.MobEffect{Effect: 28, Amplifier: 1, Duration: 2})
	if math.Abs(float64(a.speed(d)-base*1.4*.09)) > 1e-6 {
		t.Fatal("effects")
	}
	a.mineTick()
	a.mineTick()
	if a.speed(d) != base {
		t.Fatal("effect didn't expire")
	}
	a.terrain.set(model.BlockChange{Pos: model.BlockPos{Y: 2}, State: 89}, 0)
	a.pos.Pos.Y = 1.2
	if math.Abs(float64(a.speed(d)-base/25)) > 1e-6 {
		t.Fatal("water and air")
	}
}

func TestDigRejectsUnloadedOrUnreachable(t *testing.T) {
	a := testBlocks()
	for _, at := range []model.BlockPos{{X: 8}, {X: -1}, {X: math.MaxInt32}, {Y: -1}} {
		if _, ok := a.target(at); ok {
			t.Fatal(at)
		}
		a.action(p.PlayerActionStartBreak, bedPos(at), 1)
	}
	a.pos.Pos.X = math.NaN()
	if _, ok := a.target(model.BlockPos{}); ok {
		t.Fatal("NaN")
	}
	for range 500 {
		a.action(p.PlayerActionStartBreak, p.BlockPos{}, -1)
	}
	if a.seq != 0 || a.budget != 0 {
		t.Fatal(a.seq, a.budget)
	}
}

func TestCumulativeAck(t *testing.T) {
	a := testBlocks()
	pos := model.BlockPos{X: 18}
	first := a.next()
	a.predict(pos)
	second := a.next()
	a.predict(pos)
	a.ack(first)
	if a.predictions[pos] != second {
		t.Fatal("older ack consumed new prediction")
	}
	a.ack(second)
	if len(a.predictions) != 0 {
		t.Fatal("ack failed")
	}
	for i := range 500 {
		a.next()
		a.predict(model.BlockPos{X: int32(i)})
	}
	if len(a.predictions) > 128 {
		t.Fatal("unbounded predictions")
	}
}

func TestCrackRate(t *testing.T) {
	for _, tc := range []struct {
		duration uint64
		stage    int32
		ticks    int
	}{{1, 1, 6}, {3, 5, 6}, {5, 8, 6}, {90, 6, 150}} {
		c := cracks{start: 10, tick: 9 + tc.duration, stage: tc.stage}
		if got := math.Round(1 / float64(c.rate())); math.Abs(got-float64(tc.ticks)) > float64(tc.ticks)/10+1 {
			t.Errorf("%v predicts %.0f ticks", tc, got)
		}
	}
}

func TestDigEffects(t *testing.T) {
	a := testBlocks()
	var events []*packet.LevelEvent
	rules := bedrockRules{t: t}
	a.writePacket = func(pk packet.Packet) error {
		rules.check(pk)
		events = append(events, pk.(*packet.LevelEvent))
		return nil
	}
	for face := range byte(6) {
		d := &excavation{digTarget: digTarget{state: 1, face: face, pos: model.BlockPos{Y: 3}}}
		a.destroyEffects(d)
		if len(events) != 2 || events[0].EventType != packet.LevelEventParticlesCrackBlockDown+int32(face) || events[1].EventType != packet.LevelEventParticlesDestroyBlock || events[1].Position[1] != 3 || events[1].EventData != int32(world.NetworkID(1)) {
			t.Fatal(events)
		}
		events = nil
	}
}

func TestPredictedDigWaitsForFullProgress(t *testing.T) {
	a := testBlocks()
	a.java = new(java.Client)
	first, second := model.BlockPos{}, model.BlockPos{X: 1}
	a.terrain.set(model.BlockChange{Pos: second, State: 1}, 0)
	rules := bedrockRules{t: t}
	var restored []p.BlockPos
	a.writePacket = func(pk packet.Packet) error {
		rules.check(pk)
		if u, ok := pk.(*packet.UpdateBlock); ok && u.Layer == 0 {
			restored = append(restored, u.Position)
		}
		return nil
	}
	a.action(p.PlayerActionStartBreak, bedPos(first), 1)
	for range 104 {
		a.mineTick()
	}
	a.action(p.PlayerActionPredictDestroyBlock, bedPos(first), 1)
	a.action(p.PlayerActionStopBreak, bedPos(first), 1)
	a.action(p.PlayerActionContinueDestroyBlock, bedPos(second), 1)
	a.action(p.PlayerActionStopBreak, bedPos(second), 1)
	for range 44 {
		a.mineTick()
	}
	if a.seq != 1 || len(restored) != 0 || a.dig == nil || a.dig.pos != first {
		t.Fatalf("tick 149: sequence %d, restored %v, dig %+v", a.seq, restored, a.dig)
	}
	a.mineTick()
	if a.predictions[first] != 2 || len(restored) != 0 {
		t.Fatalf("tick 150: predictions %v, restored %v", a.predictions, restored)
	}
	a.mineTick()
	if a.seq != 3 || a.dig == nil || a.dig.pos != second || a.dig.progress != float64(a.dig.rate) {
		t.Fatalf("next block did not start with one swing: %+v", a.dig)
	}
	a.ack(2)
	if len(restored) != 1 || restored[0] != bedPos(first) {
		t.Fatalf("Java refused the first break, restored %v", restored)
	}
	a.action(p.PlayerActionAbortBreak, bedPos(second), -1)
	if a.dig != nil || len(restored) != 2 || restored[1] != bedPos(second) {
		t.Fatalf("abort restored %v", restored)
	}
}

func TestBurstBudgetsAndChainedDigAndBridge(t *testing.T) {
	a := testBlocks()
	a.java = new(java.Client)
	a.writePacket = func(packet.Packet) error { return nil }
	stone, _ := world.DefaultState("minecraft:stone")
	a.terrain.set(model.BlockChange{Pos: model.BlockPos{X: 1}, State: stone}, 0)
	a.terrain.set(model.BlockChange{Pos: model.BlockPos{X: 2}, State: stone}, 0)

	// No-op ContinueDestroyBlock heartbeats must not consume budget.
	a.action(p.PlayerActionStartBreak, p.BlockPos{0, 0, 0}, 1)
	before := a.budget
	for range 20 {
		a.action(p.PlayerActionContinueDestroyBlock, p.BlockPos{0, 0, 0}, 1)
	}
	if a.budget != before {
		t.Fatalf("heartbeats drained budget: %d -> %d", before, a.budget)
	}

	// Stop and abort actions succeed even with budget == 0, and do not forward when inactive.
	a.budget = 0
	a.using = activeUse{item: 1}
	seqBefore := a.seq
	a.action(p.PlayerActionStopItemUseOn, p.BlockPos{}, 0)
	if a.using.item != 0 || a.seq != seqBefore+1 {
		t.Fatalf("stop item use failed with zero budget: using=%+v seq=%d", a.using, a.seq)
	}
	// Repeating StopItemUseOn when idle must not forward.
	a.action(p.PlayerActionStopItemUseOn, p.BlockPos{}, 0)
	if a.seq != seqBefore+1 {
		t.Fatal("idle StopItemUseOn forwarded to Java")
	}
	// AbortBreak works with budget == 0, and repeats do not forward.
	a.action(p.PlayerActionAbortBreak, p.BlockPos{0, 0, 0}, -1)
	if a.dig != nil || a.seq != seqBefore+2 {
		t.Fatalf("abort failed with zero budget: dig=%+v seq=%d", a.dig, a.seq)
	}
	a.action(p.PlayerActionAbortBreak, p.BlockPos{0, 0, 0}, -1)
	if a.seq != seqBefore+2 {
		t.Fatal("idle AbortBreak forwarded to Java")
	}

	// Chained 3-block predicted digs complete in order.
	a.budget = actionBudgetCap
	a.action(p.PlayerActionStartBreak, p.BlockPos{0, 0, 0}, 1)
	a.action(p.PlayerActionPredictDestroyBlock, p.BlockPos{0, 0, 0}, 1)
	a.action(p.PlayerActionContinueDestroyBlock, p.BlockPos{1, 0, 0}, 1)
	a.action(p.PlayerActionPredictDestroyBlock, p.BlockPos{1, 0, 0}, 1)
	a.action(p.PlayerActionContinueDestroyBlock, p.BlockPos{2, 0, 0}, 1)
	a.action(p.PlayerActionPredictDestroyBlock, p.BlockPos{2, 0, 0}, 1)
	if len(a.queuedDigs) != 2 {
		t.Fatalf("expected 2 queued digs, got %d", len(a.queuedDigs))
	}
	for range 500 {
		a.mineTick()
	}
	if a.predictions[model.BlockPos{X: 0}] == 0 || a.predictions[model.BlockPos{X: 1}] == 0 || a.predictions[model.BlockPos{X: 2}] == 0 {
		t.Fatalf("chained digs did not finish: %v", a.predictions)
	}

	// Chained bridge placements survive >250ms RTT (8 ticks) and still check support/item.
	a = testBlocks()
	a.java = new(java.Client)
	a.writePacket = func(packet.Packet) error { return nil }
	stoneItem, _ := items.JavaID("minecraft:stone")
	a.inventory.set(&a.inventory.player[36], items.Stack{ID: stoneItem, Count: 64}, 0)
	a.predictions[model.BlockPos{X: 1}] = 1
	click := func(x int32) {
		a.clientTick += 4
		a.use(p.UseItemTransactionData{
			ActionType: p.UseItemActionClickBlock, BlockPosition: p.BlockPos{x, 0, 0}, BlockFace: 5,
			HeldItem: a.inventory.player[36].view, ClickedPosition: mgl32.Vec3{1, .5, .5},
			ClientPrediction: p.ClientPredictionSuccess,
		}, model.Rotation{})
	}
	click(1)
	click(2)
	if len(a.bridges) != 2 {
		t.Fatalf("expected 2 queued bridge placements, got %d", len(a.bridges))
	}
	for range 8 {
		a.clock++
		a.continueBridge()
	}
	if len(a.bridges) != 2 {
		t.Fatalf("bridge expired before 400ms RTT: %d", len(a.bridges))
	}
	// Confirm first support block; bridge[0] fires and predicts {2,0,0}, bridge[1] waits.
	delete(a.predictions, model.BlockPos{X: 1})
	a.terrain.set(model.BlockChange{Pos: model.BlockPos{X: 1}, State: stone}, 0)
	a.clock++
	a.continueBridge()
	if len(a.bridges) != 1 || a.predictions[model.BlockPos{X: 2}] == 0 {
		t.Fatalf("first chained bridge did not fire: bridges=%d preds=%v", len(a.bridges), a.predictions)
	}
	// Confirm second support block; bridge[1] fires and predicts {3,0,0}.
	delete(a.predictions, model.BlockPos{X: 2})
	a.terrain.set(model.BlockChange{Pos: model.BlockPos{X: 2}, State: stone}, 0)
	a.clock++
	a.continueBridge()
	if len(a.bridges) != 0 || a.predictions[model.BlockPos{X: 3}] == 0 {
		t.Fatalf("second chained bridge did not fire: bridges=%d preds=%v", len(a.bridges), a.predictions)
	}
}
