package session

import (
	"slices"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (i *inventory) legacy(e *packet.InventoryTransaction) {
	switch e.TransactionData.(type) {
	case *p.NormalTransactionData, *p.MismatchTransactionData:
	default:
		return
	}
	reply := p.ItemStackResponse{RequestID: e.LegacyRequestID, Status: p.ItemStackResponseStatusError}
	if _, ok := e.TransactionData.(*p.NormalTransactionData); ok && len(e.Actions) == 2 && i.menu.pending == nil && !i.blocked() && !i.dead && i.joined.GameMode != 3 && i.budget > 0 {
		i.budget--
		r := i.plan(e.LegacyRequestID)
		if r.legacyPair(e.Actions[0], e.Actions[1]) && r.commit(&reply) {
			reply.Status = p.ItemStackResponseStatusOK
		}
	}
	if e.LegacyRequestID != 0 {
		i.send(&packet.ItemStackResponse{Responses: []p.ItemStackResponse{reply}})
	}
	if reply.Status != p.ItemStackResponseStatusOK || e.LegacyRequestID == 0 {
		i.sync()
	}
}

func (r *inventoryRequest) legacySlot(a p.InventoryAction) int {
	window, ok := a.WindowID.Value()
	if !ok || window < 0 || a.SourceType != p.InventoryActionSourceContainer {
		return -1
	}
	for n, slot := range r.menu.slots {
		w, index, visible := r.menu.address(n)
		if visible && uint32(window) == w && a.InventorySlot == index {
			old := a.OldItem
			if old.StackNetworkID == 0 || slices.Contains(slot.previous[:], old.StackNetworkID) {
				old.StackNetworkID = slot.view.StackNetworkID
			}
			if _, ok := r.inventory.ctx.Resolve(slot.stack, slot.view.StackNetworkID, old); ok {
				return n
			}
			return -1
		}
	}
	return -1
}
func (r *inventoryRequest) legacyMatch(s items.Stack, v p.ItemInstance) bool {
	expected, err := r.inventory.ctx.Bedrock(s, 1)
	return err == nil && v.Stack.ItemType == expected.Stack.ItemType && v.Stack.Count == expected.Stack.Count && v.Stack.BlockRuntimeID == expected.Stack.BlockRuntimeID
}
func (r *inventoryRequest) legacyPair(a, b p.InventoryAction) bool {
	if a.SourceType == p.InventoryActionSourceWorld || a.OldItem.Stack.Count < a.NewItem.Stack.Count && b.SourceType != p.InventoryActionSourceWorld {
		a, b = b, a
	}
	from := r.legacySlot(a)
	if from < 0 {
		return false
	}
	amount := r.slots[from].Count - int32(a.NewItem.Stack.Count)
	if b.SourceType == p.InventoryActionSourceWorld {
		dropped := r.slots[from]
		dropped.Count = amount
		return amount > 0 && r.legacyMatch(dropped, b.NewItem) && r.drop(from, amount) && r.legacyMatch(r.slots[from], a.NewItem)
	}
	to := r.legacySlot(b)
	if to < 0 || to == from {
		return false
	}
	if r.legacyMatch(r.slots[to], a.NewItem) && r.legacyMatch(r.slots[from], b.NewItem) {
		return r.swap(from, to)
	}
	return r.move(from, to, amount) && r.legacyMatch(r.slots[from], a.NewItem) && r.legacyMatch(r.slots[to], b.NewItem)
}
