package session

import (
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestMouseoverLifecycle(t *testing.T) {
	a, sent := recordingActors(t)
	a.installPrompts()
	a.add(42, uuid.New(), 92, 0, java.Position{}, 0, false)
	a.flush()
	*sent = nil
	hover := func(id uint64) {
		a.dispatch(&packet.Interact{ActionType: packet.InteractActionMouseOverEntity, TargetEntityRuntimeID: id})
	}
	hover(44)
	a.dispatch(tick{})
	a.sneaking = true
	a.dispatch(tick{})
	id, _ := items.JavaID("minecraft:lead")
	a.inventory.player[45].stack = items.Stack{ID: id, Count: 1}
	a.dispatch(tick{})
	if hand, _ := a.entityClick(&p.UseItemOnEntityTransactionData{TargetEntityRuntimeID: 44}); hand != 1 {
		t.Fatal("wrong hand")
	}
	hover(0)
	hover(44)
	a.remove(a.all[42], true)
	a.dispatch(tick{})
	var tags []any
	for _, pk := range *sent {
		if data, ok := pk.(*packet.SetActorData); ok && data.EntityRuntimeID == self {
			tags = append(tags, data.EntityMetadata[p.EntityDataKeyInteractText])
		}
	}
	expected := []string{"action.interact.ride.boat", "", "action.interact.leash", "", "action.interact.leash", ""}
	if len(tags) != len(expected) {
		t.Fatal(tags)
	}
	for i, key := range expected {
		if tags[i] != key {
			t.Fatal(tags)
		}
	}
}
