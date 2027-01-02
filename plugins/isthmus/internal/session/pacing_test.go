package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestTerrainPacing(t *testing.T) {
	s := testBlocks().session
	s.ready = true
	c := &s.terrain
	c.replay = make(map[model.ChunkPos]bool)
	c.radius = 15
	clear(c.columns)
	rules := bedrockRules{t: t}
	var got []int32
	s.writePacket = func(pk packet.Packet) error {
		rules.check(pk)
		got = append(got, pk.(*packet.LevelChunk).Position[0])
		return nil
	}
	queue := func(x int32) {
		s.queueColumn(java.Chunk{Column: &model.Column{Pos: model.ChunkPos{X: x}, Sections: []model.Section{{}}}})
	}
	for x := int32(12); x >= 0; x-- {
		queue(x)
	}
	queue(5)
	s.unloadColumn(java.Unload{Pos: model.ChunkPos{X: 1}})
	if len(got) != 0 {
		t.Fatal("sent a column before drain", got)
	}
	s.drainTerrain()
	if len(got) != 8 || len(c.replay) != 4 {
		t.Fatal(got)
	}
	for i, x := range got {
		if i == 0 && x != 0 || i > 0 && x != int32(i+1) {
			t.Fatal(got)
		}
	}
	s.unloadColumn(java.Unload{Pos: model.ChunkPos{X: 10}})
	s.drainTerrain()
	if len(got) != 11 || got[9] != 11 || got[10] != 12 {
		t.Fatal(got)
	}
	queue(2)
	s.unloadColumn(java.Unload{Pos: model.ChunkPos{X: 2}})
	if len(got) != 12 || got[11] != 2 {
		t.Fatal("failed to clear a replaced column", got)
	}
}
func TestBatchPressure(t *testing.T) {
	c := terrain{batches: 2}
	if c.batchRate(33, 0) != 0 || c.batchRate(0, 256<<10+1) != 0 || c.batches != 2 {
		t.Fatal("ack under pressure")
	}
	if c.batchRate(32, 256<<10) != 1 || c.batchRate(0, 0) != 8 || c.batches != 0 {
		t.Fatal("did not recover")
	}
}

func TestPositionWhileWaitingForGround(t *testing.T) {
	d := driveSession(t, &java.Client{})
	d.join()
	d.handle(java.Position{Pos: model.Vec3{Y: 64}})
	pos := model.ChunkPos{X: 1}
	d.handle(java.Chunk{Column: &model.Column{Pos: pos, Sections: make([]model.Section, 24)}})
	d.drainTerrain()
	if d.ready {
		t.Fatal("spawned without the first target's ground")
	}
	d.handle(java.Position{Pos: model.Vec3{X: 16, Y: 64}})
	if !d.ready || d.err != nil {
		t.Fatalf("still waiting on already sent ground: %v", d.err)
	}
}

func TestBacklogPriorityAndBlockCoalescing(t *testing.T) {
	d := driveSession(t, &java.Client{})
	d.join()
	d.spawn()
	// Add a distant chunk that is already sent.
	farChunk := model.ChunkPos{X: 2, Z: 0}
	d.handle(java.Chunk{Column: &model.Column{Pos: farChunk, Sections: make([]model.Section, 24)}})
	d.drainTerrain()

	backlogged := true
	d.backloggedFn = func() bool { return backlogged }
	var sent []packet.Packet
	d.writePacket = func(pk packet.Packet) error {
		d.rules.check(pk)
		sent = append(sent, pk)
		return nil
	}

	// Distant block toggles under backlog coalesce instead of replaying every intermediate state.
	farPos := model.BlockPos{X: 35, Y: 10, Z: 2}
	for i := uint32(1); i <= 50; i++ {
		d.handle(java.Blocks{Changes: []model.BlockChange{{Pos: farPos, State: i % 2}}})
	}
	// Nearby block change (within 8 blocks) still sends immediately so player predictions answer.
	nearPos := model.BlockPos{X: 2, Y: 64, Z: 2}
	d.handle(java.Blocks{Changes: []model.BlockChange{{Pos: nearPos, State: 1}}})
	// Health and chat still send immediately under backlog; particles and distant sounds drop.
	d.handle(java.Health{Health: 15, Food: 18, Saturation: 4})
	d.handle(java.Particles{Data: []byte{0}, Count: 10})
	d.handle(java.Sound{Name: "minecraft:entity.cow.ambient", EntityID: -1, Volume: 1, Pitch: 1})

	var sawNearBlock, sawFarBlock, sawHealth, sawParticle, sawSound bool
	for _, pk := range sent {
		switch v := pk.(type) {
		case *packet.UpdateBlock:
			if v.Position == bedPos(nearPos) {
				sawNearBlock = true
			}
			if v.Position == bedPos(farPos) {
				sawFarBlock = true
			}
		case *packet.UpdateAttributes:
			sawHealth = true
		case *packet.LevelEvent:
			sawParticle = true
		case *packet.PlaySound:
			sawSound = true
		}
	}
	if !sawNearBlock || !sawHealth || sawFarBlock || sawParticle || sawSound {
		t.Fatalf("backlog gating wrong: near=%v far=%v health=%v particle=%v sound=%v", sawNearBlock, sawFarBlock, sawHealth, sawParticle, sawSound)
	}

	// When backlog clears, the 50 distant toggles collapse into one update with the final state.
	sent = nil
	backlogged = false
	d.drainTerrain()
	var farUpdates int
	for _, pk := range sent {
		if u, ok := pk.(*packet.UpdateBlock); ok && u.Position == bedPos(farPos) && u.Layer == 0 {
			farUpdates++
		}
	}
	if farUpdates != 1 {
		t.Fatalf("expected 1 collapsed distant block update, got %d", farUpdates)
	}

	// A replacement chunk must clear pending block updates in that chunk so no stale update follows it.
	backlogged = true
	d.handle(java.Blocks{Changes: []model.BlockChange{{Pos: farPos, State: 1}}})
	d.handle(java.Chunk{Column: &model.Column{Pos: farChunk, Sections: make([]model.Section, 24)}})
	if _, ok := d.terrain.pendingBlocks[farPos]; ok {
		t.Fatal("pending block survived a newer chunk for the same column")
	}
}

func TestActorFlushPriorityOrder(t *testing.T) {
	a, sent := recordingActors(t)
	// Spawn three mobs: far moving (id 10), near moving (id 11), and far with metadata/state update (id 12).
	a.add(10, [16]byte{1}, 103, 0, java.Position{Pos: model.Vec3{X: 50}}, 0, false)
	a.add(11, [16]byte{2}, 103, 0, java.Position{Pos: model.Vec3{X: 5}}, 0, false)
	a.add(12, [16]byte{3}, 103, 0, java.Position{Pos: model.Vec3{X: 60}}, 0, false)
	a.flush()
	*sent = nil

	a.move(java.EntityMove{EntityID: 10, Position: java.Position{Pos: model.Vec3{X: 51}}})
	a.move(java.EntityMove{EntityID: 11, Position: java.Position{Pos: model.Vec3{X: 6}}})
	a.all[12].metadata = true
	a.dirty[a.all[12]] = true

	// Allow only 2 actors to publish before backlogged() trips.
	a.flushPending(func() bool { return len(*sent) >= 2 })
	if a.dirty[a.all[12]] {
		t.Fatal("stateful actor (metadata) was not prioritized")
	}
	if a.dirty[a.all[11]] {
		t.Fatal("nearby moving actor was not prioritized over far moving actor")
	}
	if !a.dirty[a.all[10]] {
		t.Fatal("expected far moving actor to stay deferred under backlog")
	}
}
