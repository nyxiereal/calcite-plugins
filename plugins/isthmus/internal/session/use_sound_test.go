package session

import (
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestOwnerSounds(t *testing.T) {
	a := testBlocks()
	var sent []packet.Packet
	rules := bedrockRules{t: t}
	a.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
	actors := &actors{session: a.session}
	v := &actor{}
	v.Runtime = self
	a.inventory.player[45].view.StackNetworkID = 71
	if !actors.equipmentEvent(v, 35) || len(sent) != 4 || sent[1].(*packet.PlaySound).SoundName != "random.totem" || sent[2].(*packet.ActorEvent).EventType != packet.ActorEventTalismanActivate || sent[3].(*packet.InventoryContent).Content[0].StackNetworkID != 71 {
		t.Fatal(sent)
	}
	sent = nil
	for _, ev := range []byte{47, 48, 49, 50, 51, 52, 65} {
		if !actors.equipmentEvent(v, ev) {
			t.Fatal(ev)
		}
	}
	if len(sent) != 7 || actors.equipmentEvent(v, 9) {
		t.Fatal(sent)
	}
	a.hornReady = 10
	a.horn(0)
	if len(sent) != 7 {
		t.Fatal("horn on cooldown")
	}
	a.clock = 10
	a.inventory.player[36].view.Stack.ItemType = p.ItemType{MetadataValue: 3}
	a.horn(0)
	if sent[7].(*packet.LevelSoundEvent).SoundType != packet.SoundEventGoatCall3 {
		t.Fatal(sent)
	}
}
