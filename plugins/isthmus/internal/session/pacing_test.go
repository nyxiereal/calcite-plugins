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
