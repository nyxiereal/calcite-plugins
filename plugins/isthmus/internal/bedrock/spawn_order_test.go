package bedrock

import (
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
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
