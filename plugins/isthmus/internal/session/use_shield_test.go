package session

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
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
	rules := bedrockRules{t: t}
	a.writePacket = func(x packet.Packet) error { rules.check(x); pk = x.(*packet.ClientStartItemCooldown); return nil }
	for _, tc := range []struct{ group, category string }{{"minecraft:shield", "shield"}, {"minecraft:goat_horn", "goat_horn"}, {"minecraft:ender_pearl", "minecraft:ender_pearl"}} {
		a.cooldown(java.Cooldown{Group: tc.group, Ticks: 10})
		if pk.Category != tc.category || pk.Duration != 10 || a.shieldReady != 50 || a.using.item != 0 {
			t.Fatal(pk, a.shieldReady, a.using)
		}
	}
}

func TestShieldNeedsSneakOutsideScaffolding(t *testing.T) {
	a := testBlocks()
	id, _ := items.JavaID("minecraft:shield")
	a.inventory.player[36].stack = items.Stack{ID: id, Count: 1}
	a.use(p.UseItemTransactionData{ActionType: p.UseItemActionClickAir}, a.pos.Rotation)
	a.startUsing(a.pos.Rotation)
	scaffold, _ := world.DefaultState("minecraft:scaffolding")
	a.terrain.set(model.BlockChange{Pos: model.BlockPos{Y: 1}, State: scaffold}, 0)
	a.shield(true)
	if a.seq != 0 || a.using.item != 0 || a.lastUse != nil {
		t.Fatal(a.using)
	}
}
