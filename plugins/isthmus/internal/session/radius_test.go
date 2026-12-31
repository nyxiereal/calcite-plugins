package session

import (
	"testing"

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
