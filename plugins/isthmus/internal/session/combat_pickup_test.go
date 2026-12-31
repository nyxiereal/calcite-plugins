package session

import (
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestPickupPackets(t *testing.T) {
	a, sent := recordingActors(t)
	a.add(42, uuid.New(), 50, 0, java.Position{}, 0, false)
	a.flush()
	*sent = nil
	a.pickup(java.Pickup{ItemID: 42, CollectorID: 7})
	a.remove(a.all[42], true)
	if len(*sent) != 2 || (*sent)[0].(*packet.LevelEvent).EventType != packet.LevelEventSoundExperienceOrbPickup || (*sent)[1].(*packet.RemoveActor).EntityUniqueID != 44 {
		t.Fatal(*sent)
	}
	a.add(42, uuid.New(), 74, 0, java.Position{}, 0, false)
	v := a.all[42]
	old := v.IDs
	stack := func(count int32) {
		id, _ := items.JavaID("minecraft:apple")
		b, err := items.Encode(items.Stack{ID: id, Count: count})
		if err != nil {
			t.Fatal(err)
		}
		if err = v.state.Apply(append(append([]byte{8, byte(entity.ITEM_STACK)}, b...), 255)); err != nil {
			t.Fatal(err)
		}
		v.metadata = true
		a.publishActor(v)
	}
	stack(5)
	*sent = nil
	a.pickup(java.Pickup{ItemID: 42, CollectorID: 7, Amount: 2})
	stack(3)
	if len(*sent) != 3 || (*sent)[0].(*packet.TakeItemActor).ItemEntityRuntimeID != 44 || (*sent)[1].(*packet.RemoveActor).EntityUniqueID != 44 {
		t.Fatal(*sent)
	}
	got := (*sent)[2].(*packet.AddItemActor)
	if got.EntityRuntimeID <= 1<<32+1 || got.Item.Stack.Count != 3 || a.ids.Remove(old) || a.owners[v.uuid] != got.EntityUniqueID {
		t.Fatal(got)
	}
	if _, ok := a.ids.Java(old.Runtime); ok {
		t.Fatal("old ID still accepted")
	}
}
