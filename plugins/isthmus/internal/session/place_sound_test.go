package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestInteractionSounds(t *testing.T) {
	for _, tc := range []struct{ name, prop, val, sound string }{
		{"oak_door", "open", "true", "door.open"}, {"oak_trapdoor", "open", "true", "trapdoor.open"}, {"oak_fence_gate", "open", "true", "fence_gate.open"}, {"stone_button", "powered", "true", "button.click_on"},
	} {
		old, _ := world.DefaultState("minecraft:" + tc.name)
		c := model.BlockChange{State: world.WithProperty(old, tc.prop, tc.val)}
		pk, ok := interactionSound("", old, c).(*packet.LevelSoundEvent)
		if !ok || pk.SoundType != tc.sound || pk.ExtraData != int32(world.NetworkID(c.State)) {
			t.Fatal(tc, pk)
		}
	}
	for _, tc := range []struct{ item, old, next, sound string }{
		{"water_bucket", "air", "water", "bucket.empty.water"}, {"bucket", "lava", "air", "bucket.fill.lava"}, {"diamond_hoe", "dirt", "farmland", "item.use.on"}, {"diamond_shovel", "grass_block", "dirt_path", "item.use.on"}, {"flint_and_steel", "air", "fire", "ignite"}, {"stone", "air", "stone", "place"},
	} {
		old, _ := world.DefaultState("minecraft:" + tc.old)
		next, _ := world.DefaultState("minecraft:" + tc.next)
		pk, ok := interactionSound("minecraft:"+tc.item, old, model.BlockChange{State: next}).(*packet.LevelSoundEvent)
		if !ok || pk.SoundType != tc.sound {
			t.Fatal(tc, pk)
		}
	}
}
func TestConfirmedPlaceSound(t *testing.T) {
	a := testBlocks()
	rules := bedrockRules{t: t}
	count := 0
	a.writePacket = func(pk packet.Packet) error { rules.check(pk); count++; return nil }
	a.sounds = []pendingSound{{seq: a.next(), item: "minecraft:stone"}}
	a.confirmSound(model.BlockChange{})
	a.confirmSound(model.BlockChange{State: 2})
	if count != 0 {
		t.Fatal("refusal played sound")
	}
	a.confirmSound(model.BlockChange{State: 1})
	a.confirmSound(model.BlockChange{State: 1})
	if count != 1 {
		t.Fatal(count)
	}
	a.sounds = []pendingSound{{seq: a.next(), item: "minecraft:stone"}}
	a.ack(a.seq)
	a.confirmSound(model.BlockChange{State: 1})
	if count != 1 {
		t.Fatal("late sound")
	}
}
