package bedrock

import (
	"context"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestLoginProperties(t *testing.T) {
	schema := &packet.SyncActorProperty{}
	got := loginPackets(minecraft.GameData{}, []packet.Packet{schema})
	if _, ok := got[2].(*packet.StartGame); !ok || got[3] != schema {
		t.Fatal("properties must follow StartGame")
	}
	if _, ok := got[4].(*packet.ItemRegistry); !ok {
		t.Fatal("missing registry after properties")
	}
}

// Gophertunnel requests 16. The published radius can exceed that, while
// the bridge must only ask Java for 16 even if the server allows more.
func TestSpawnWithSmallerRadius(t *testing.T) {
	l := testListener(t, 27502, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		p, err := l.Accept()
		if err == nil {
			err = p.StartJavaGame(ctx, minecraft.GameData{EntityRuntimeID: 1, EntityUniqueID: 1, WorldName: "Flat", ChunkRadius: 24}, nil)
		}
		if err == nil && p.ChunkRadius() != 16 {
			t.Errorf("Java radius %d", p.ChunkRadius())
		}
		if err == nil {
			err = p.WritePacket(flatChunk())
		}
		if err == nil {
			err = p.Spawn()
		}
		result <- err
	}()
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "Local Test"}}
	c, err := d.DialContextNetwork(ctx, clientNetwork(t), "http://"+l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := c.DoSpawnContext(ctx); err != nil {
		t.Fatal(err)
	}
	if radius := c.GameData().ChunkRadius; radius != 25 {
		t.Fatalf("Bedrock radius %d", radius)
	}
}
