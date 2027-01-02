package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A client on a slow link names an item by the request that made it, even after Java moved it about.
func TestRequestLinkSurvivesDip(t *testing.T) {
	i := testInventory()
	slot := &i.player[10]
	planks := func(n int32) items.Stack { return items.Stack{ID: 75, Count: n} }
	i.set(slot, planks(8), -17)
	id := slot.view.StackNetworkID
	for _, dip := range []int32{4, 0} {
		i.set(slot, planks(dip), 0)
		i.set(slot, planks(8), 0)
		if slot.request != -17 || slot.view.StackNetworkID != id {
			t.Fatalf("after a dip to %d: request %d, id %d", dip, slot.request, slot.view.StackNetworkID)
		}
	}
	i.set(slot, planks(0), 0)
	i.set(slot, items.Stack{ID: 175, Count: 8}, 0)
	if slot.request == -17 {
		t.Fatal("another item took over the link")
	}
}

func TestRequestsWaitForRecipe(t *testing.T) {
	i, _ := windowTest(t)
	i.budget = 64
	i.menu.pending = &pendingCraft{request: -3, ttl: 20}
	i.requests([]p.ItemStackRequest{{RequestID: -5}})
	if len(i.deferred) != 1 {
		t.Fatal("a request sent during a recipe was dropped")
	}
	i.cancelCraft()
	if len(i.deferred) != 0 || i.menu.pending != nil {
		t.Fatal("requests outlived their recipe")
	}
}
