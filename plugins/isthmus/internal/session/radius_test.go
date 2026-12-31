package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestJavaViewDistance(t *testing.T) {
	for _, c := range []struct{ requested, server, java, bedrock int }{{3, 10, 3, 6}, {20, 10, 10, 16}, {2, 2, 2, 5}, {96, 96, 96, 96}} {
		rules := bedrockRules{t: t}
		var radius, blocks int
		s := session{writePacket: func(pk packet.Packet) error {
			rules.check(pk)
			switch v := pk.(type) {
			case *packet.ChunkRadiusUpdated:
				radius = int(v.ChunkRadius)
			case *packet.NetworkChunkPublisherUpdate:
				blocks = int(v.Radius)
			}
			return nil
		}}
		s.terrain.requested = c.requested
		s.joined.ViewDistance = int32(c.server)
		s.resize()
		if s.terrain.radius != c.java || radius != c.bedrock || blocks != c.bedrock*16 {
			t.Fatalf("%+v got Java %d Bedrock %d publisher %d", c, s.terrain.radius, radius, blocks)
		}
	}
}

func TestQuickRadiusChange(t *testing.T) {
	d := driveSession(t, &java.Client{})
	d.join()
	d.spawn()
	d.terrain.requested = 10
	d.handle(java.ViewDistance{Distance: 10})
	outer := model.ChunkPos{X: 9}
	col := &model.Column{Pos: outer, Sections: make([]model.Section, 24)}
	d.handle(java.Chunk{Column: col})
	d.drainTerrain()
	d.handle(java.ViewDistance{Distance: 2})
	d.handle(java.ViewCenter{})
	d.handle(java.ViewDistance{Distance: 10})
	if d.terrain.columns[outer] != col || !d.terrain.replay[outer] {
		t.Fatal("lost outer terrain without a Java unload")
	}
	d.handle(java.Unload{Pos: outer})
	if _, ok := d.terrain.columns[outer]; ok || d.terrain.replay[outer] {
		t.Fatal("kept unloaded terrain")
	}
}
