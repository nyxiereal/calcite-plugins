package session

import (
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func networkItem(name string) int32 {
	id, _ := items.JavaID("minecraft:" + name)
	v, _ := (items.Context{}).Bedrock(items.Stack{ID: id, Count: 1}, 1)
	return v.Stack.NetworkID
}

var shieldID, eyeID = networkItem("shield"), networkItem("ender_eye")

func (a *actors) useFlags(v *actor, meta p.EntityMetadata) {
	hand, using := v.state.UseHand()
	if !using {
		return
	}
	var held p.ItemStack
	if v.Runtime == self {
		slot := 36 + a.heldSlot()
		if hand == entity.OffHand {
			slot = 45
		}
		held = a.inventory.player[slot].view.Stack
	} else if v.equipment != nil {
		held = v.equipment[hand].Stack
	}
	applyUseFlags(meta, held)
}

func applyUseFlags(meta p.EntityMetadata, held p.ItemStack) {
	if held.NetworkID == shieldID {
		meta.SetFlag(p.EntityDataKeyFlagsTwo, p.EntityDataFlagBlocking-64)
	}
	if held.NetworkID == shieldID || held.NetworkID == eyeID || held.NBTData["chargedItem"] != nil {
		meta.UnsetFlag(p.EntityDataKeyFlags, p.EntityDataFlagUsingItem)
	}
}

func (a *blockActions) cooldown(e java.Cooldown) {
	if len(e.Group) > 256 || e.Ticks < 0 {
		return
	}
	switch e.Group {
	case "minecraft:shield", "minecraft:goat_horn":
		e.Group = strings.TrimPrefix(e.Group, "minecraft:")
	}
	switch e.Group {
	case "shield":
		a.shieldReady = a.clock + uint64(e.Ticks)
		if e.Ticks > 0 && a.using.shield {
			a.using = activeUse{}
		}
	case "goat_horn":
		a.hornReady = a.clock + uint64(e.Ticks)
	}
	a.send(&packet.ClientStartItemCooldown{Category: e.Group, Duration: e.Ticks})
}
