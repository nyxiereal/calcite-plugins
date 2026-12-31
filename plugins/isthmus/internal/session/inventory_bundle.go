package session

import (
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Bedrock includes internal reorder operations. Only the transfer across
// the boundary corresponds to a Java click.
func (r *inventoryRequest) bundleRequest(actions []p.StackRequestAction) (handled, valid bool) {
	var dynamic, other p.StackRequestSlotInfo
	var insert bool
	var count int32
	for _, action := range actions {
		var from, to p.StackRequestSlotInfo
		var n byte
		switch a := action.(type) {
		case *p.TakeStackRequestAction:
			from, to, n = a.Source, a.Destination, a.Count
		case *p.PlaceStackRequestAction:
			from, to, n = a.Source, a.Destination, a.Count
		case *p.SwapStackRequestAction:
			from, to = a.Source, a.Destination
		default:
			return handled, false
		}
		src, dst := from.Container.ContainerID == p.ContainerDynamic, to.Container.ContainerID == p.ContainerDynamic
		if !src && !dst {
			return handled, false
		}
		handled = true
		if src && dst {
			continue
		}
		if n == 0 || count != 0 {
			return true, false
		}
		count = int32(n)
		insert = dst
		dynamic, other = from, to
		if insert {
			dynamic, other = to, from
		}
	}
	if !handled || count == 0 {
		return handled, false
	}
	id, ok := dynamic.Container.DynamicContainerID.Value()
	if !ok || id == 0 || dynamic.Slot >= 64 {
		return true, false
	}
	n := r.resolve(other)
	if n < 0 {
		return true, false
	}
	for index, slot := range r.menu.slots {
		if slot.contents == nil || uint32(slot.view.StackNetworkID) != id || index == n {
			continue
		}
		stacks, err := r.inventory.ctx.BundleContents(slot.stack)
		if err != nil {
			return true, false
		}
		if insert {
			return true, r.insertBundle(index, n, count, stacks)
		}
		selected := len(stacks) - 1 - int(dynamic.Slot)
		if selected < 0 || slot.contents.Content[dynamic.Slot].StackNetworkID != dynamic.StackNetworkID || stacks[selected].Count != count {
			return true, false
		}
		return true, r.extractBundle(index, n, selected, stacks[selected])
	}
	return true, false
}

func bundleSpace(ctx *items.Context, contents []items.Stack, depth int) int32 {
	if depth > 8 {
		return 0
	}
	remaining := int32(64)
	for _, s := range contents {
		switch {
		case bundle(s):
			nested, err := ctx.BundleContents(s)
			if err != nil {
				return 0
			}
			remaining -= 68 - bundleSpace(ctx, nested, depth+1)
		case s.MaxCount() <= 0 || 64%s.MaxCount() != 0:
			return 0
		default:
			remaining -= s.Count * (64 / s.MaxCount())
		}
	}
	return max(0, remaining)
}

func (r *inventoryRequest) insertBundle(index, n int, count int32, stacks []items.Stack) bool {
	cursor := r.clickPlan.cursor()
	src := r.slots[n]
	if src.PreviewOnly() {
		return false
	}
	if bundle(src) {
		// When both sides are bundles Java inserts into the one on the cursor.
		if index != cursor || src.Count != 1 || count != 1 {
			return false
		}
		nested, err := r.inventory.ctx.BundleContents(src)
		if err != nil || 68-bundleSpace(&r.inventory.ctx, nested, 1) > bundleSpace(&r.inventory.ctx, stacks, 0) {
			return false
		}
		r.clicks = append(r.clicks, java.Click{Slot: int16(n)})
		return true
	}
	if src.Count < count || strings.HasSuffix(items.JavaName(src.ID), "shulker_box") || src.MaxCount() <= 0 || 64%src.MaxCount() != 0 {
		return false
	}
	capacity := bundleSpace(&r.inventory.ctx, stacks, 0) / (64 / src.MaxCount())
	if count != min(src.Count, capacity) {
		return false
	}
	if index == cursor {
		// Java reports the new bundle and the resulting source slot.
		r.clicks = append(r.clicks, java.Click{Slot: int16(n)})
		return true
	}
	if n != cursor && !r.take(n, count) {
		return false
	}
	split(&r.slots[cursor], count)
	// The bundle's ordering and components are determined by Java.
	carried, _ := r.inventory.ctx.Hash(r.slots[cursor])
	r.clicks = append(r.clicks, java.Click{Slot: int16(index), Carried: carried})
	return true
}

func (r *inventoryRequest) extractBundle(index, n, selected int, stack items.Stack) bool {
	cursor := r.clickPlan.cursor()
	if !r.accepts(n, stack) {
		return false
	}
	if index == cursor {
		if selected != 0 || r.slots[n].Count != 0 {
			return false
		}
		r.clicks = append(r.clicks, java.Click{Slot: int16(n), Button: 1})
		return true
	}
	if r.slots[cursor].Count != 0 {
		return false
	}
	r.command = func() error { return r.java.SelectBundleItem(int32(index), int32(selected)) }
	r.slots[cursor] = stack
	carried, _ := r.inventory.ctx.Hash(stack)
	r.clicks = append(r.clicks, java.Click{Slot: int16(index), Button: 1, Carried: carried})
	return n == cursor || r.place(n, stack.Count)
}
