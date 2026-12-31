package session

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestUseFlags(t *testing.T) {
	for _, v := range []p.ItemStack{{ItemType: p.ItemType{NetworkID: shieldID}}, {ItemType: p.ItemType{NetworkID: eyeID}}, {NBTData: map[string]any{"chargedItem": map[string]any{}}}} {
		m := p.NewEntityMetadata()
		m.SetFlag(p.EntityDataKeyFlags, p.EntityDataFlagUsingItem)
		applyUseFlags(m, v)
		if m.Flag(p.EntityDataKeyFlags, p.EntityDataFlagUsingItem) || m.Flag(p.EntityDataKeyFlagsTwo, p.EntityDataFlagBlocking-64) != (v.NetworkID == shieldID) {
			t.Fatal(v)
		}
	}
}
func TestShieldCooldown(t *testing.T) {
	a := testBlocks()
	a.clock = 40
	a.using = activeUse{item: 1, shield: true}
	var pk *packet.ClientStartItemCooldown
	a.writePacket = func(x packet.Packet) error { pk = x.(*packet.ClientStartItemCooldown); return nil }
	for _, tc := range []struct{ group, category string }{{"minecraft:shield", "shield"}, {"minecraft:goat_horn", "goat_horn"}, {"minecraft:ender_pearl", "minecraft:ender_pearl"}} {
		a.cooldown(java.Cooldown{Group: tc.group, Ticks: 10})
		if pk.Category != tc.category || pk.Duration != 10 || a.shieldReady != 50 || a.using.item != 0 {
			t.Fatal(pk, a.shieldReady, a.using)
		}
	}
}
