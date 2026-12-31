package session

import (
	"math/rand/v2"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (a *blockActions) listenSounds() {
	on(a.session, func(e java.GameEvent) {
		if e.ID == 6 {
			a.send(&packet.PlaySound{SoundName: "random.orb", Position: eyes(a.pos.Pos), Volume: .5, Pitch: .5, LoopCount: -1})
		}
	})
	on(a.session, func(e *packet.ActorEvent) {
		if e.EntityRuntimeID == self && e.EventType == packet.ActorEventFeed && a.budget > 0 && !a.dead {
			a.budget--
			a.send(&packet.ActorEvent{EntityRuntimeID: self, EventType: e.EventType, EventData: e.EventData})
		}
	})
}

func (a *blockActions) horn(hand byte) {
	if a.clock < a.hornReady {
		return
	}
	instrument := a.handView(hand).MetadataValue
	if instrument > 7 {
		return
	}
	a.send(&packet.LevelSoundEvent{SoundType: "horn_call" + string(rune('0'+instrument)), EntityType: "minecraft:player", Position: eyes(a.pos.Pos), ExtraData: -1})
}

// Bedrock skips the animation if Java has already removed the last totem.
func (a *actors) equipmentEvent(v *actor, event byte) bool {
	pos := v.motion.Position
	if v.Runtime == self {
		pos = eyes(a.pos.Pos)
	}
	switch {
	case event >= 47 && event <= 52 || event == 65:
		a.send(&packet.LevelSoundEvent{SoundType: packet.SoundEventBreak, Position: pos, ExtraData: -1})
	case event == 35:
		id, _ := items.JavaID("minecraft:totem_of_undying")
		temporary := v.Runtime == self && a.held(false).ID != id && a.held(true).ID != id
		if temporary {
			totem, _ := a.itemContext().Bedrock(items.Stack{ID: id, Count: 1}, 1)
			a.send(&packet.InventoryContent{WindowID: p.WindowIDOffHand, Content: []p.ItemInstance{totem}})
		}
		a.send(&packet.PlaySound{SoundName: "random.totem", Position: pos, Volume: 1, Pitch: .95 + rand.Float32()*.1, LoopCount: -1}, &packet.ActorEvent{EntityRuntimeID: v.Runtime, EventType: packet.ActorEventTalismanActivate})
		if temporary {
			a.send(&packet.InventoryContent{WindowID: p.WindowIDOffHand, Content: []p.ItemInstance{a.inventory.player[45].view}})
		}
	default:
		return false
	}
	return true
}
