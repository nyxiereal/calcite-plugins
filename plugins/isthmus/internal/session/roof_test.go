package session

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestNetherRoof(t *testing.T) {
	var changes []int32
	var fog [][]string
	rules := bedrockRules{t: t}
	s := session{started: true, spawned: true, writePacket: func(pk packet.Packet) error {
		rules.check(pk)

		switch v := pk.(type) {
		case *packet.ChangeDimension:
			changes = append(changes, v.Dimension)
		case *packet.PlayerFog:
			fog = append(fog, v.Stack)
		}
		return nil
	}}
	s.config.NetherRoofWorkaround = true
	nether := model.Dimension{Name: "minecraft:the_nether", Height: 256}
	s.handle(java.Joined{Dimension: nether})
	s.enterWorld()
	if len(changes) != 1 || changes[0] != 2 || len(fog) != 1 || len(fog[0]) != 1 || fog[0][0] != "minecraft:fog_hell" {
		t.Fatal(changes, fog)
	}
	change := model.BlockChange{Pos: model.BlockPos{Y: 255}, State: 1}
	if len(world.BlockUpdate(change, s.joined.Dimension)) == 0 || len(world.BlockUpdate(change, nether)) != 0 {
		t.Fatal("roof update")
	}
	s.handle(java.Respawn{Dimension: model.Dimension{Name: "minecraft:the_end", Height: 256}})
	s.enterWorld()
	if len(changes) != 3 || changes[1] != 0 || changes[2] != 2 || len(fog) != 2 || len(fog[1]) != 0 {
		t.Fatal(changes, fog)
	}
}
