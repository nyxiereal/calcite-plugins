package session

import (
	"errors"
	"slices"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type inventoryRequest struct {
	*inventory
	clickPlan
	id            int32
	refs          map[int]items.Slot
	creativeSlot  int
	creativeStack items.Stack
	before        bool
	command       func() error
	wait          *pendingCraft
	touched       map[int]items.Stack // slots that changed while the request waited
	consumed      map[int]int32
	consuming     map[int]int32
}

func (i *inventory) plan(id int32) *inventoryRequest {
	m := i.menu
	slots := make([]items.Stack, len(m.slots))
	for n, slot := range m.slots {
		slots[n] = slot.stack
	}
	return &inventoryRequest{inventory: i, clickPlan: clickPlan{layout: m.layout, slots: slots, ctx: &i.ctx}, id: id, refs: make(map[int]items.Slot), creativeSlot: -1}
}

func (r *inventoryRequest) resolve(ref p.StackRequestSlotInfo) int {
	if _, dynamic := ref.Container.DynamicContainerID.Value(); dynamic {
		return -1
	}
	slot := items.Slot{Container: ref.Container.ContainerID, Index: ref.Slot}
	n := r.clickPlan.cursor()
	if slot.Container != p.ContainerCursor {
		lookup := slot
		if lookup.Container == p.ContainerBarrel {
			lookup.Container = p.ContainerLevelEntity
		}
		j, ok := r.layout.Java(lookup)
		if !ok {
			return -1
		}
		n = j
	} else if slot.Index != 0 {
		return -1
	}
	current := r.menu.slots[n]
	id := ref.StackNetworkID
	// A furnace changes its own slots. The client can't have seen the newest count yet.
	cooked := id > 0 && cooking(slot.Container) && slices.Contains(current.cooked[:], id)
	if id != current.view.StackNetworkID && !cooked && !(id < 0 && (id == current.request || id == r.id && (r.consuming[n] > 0 || !equalStack(current.stack, r.slots[n])))) {
		return -1
	}
	r.refs[n] = slot
	return n
}

func cooking(container byte) bool {
	switch container {
	case p.ContainerFurnaceIngredient, p.ContainerFurnaceFuel, p.ContainerFurnaceResult, p.ContainerSmokerIngredient, p.ContainerBlastFurnaceIngredient, p.ContainerBrewingStandFuel:
		return true
	}
	return false
}

// cookedCount adjusts an amount to what the furnace holds by now. The client meant the whole stack it saw.
func (r *inventoryRequest) cookedCount(ref p.StackRequestSlotInfo, n int, count int32) int32 {
	have := r.slots[n].Count
	if ref.StackNetworkID == r.menu.slots[n].view.StackNetworkID || !cooking(ref.Container.ContainerID) {
		return count
	}
	if ref.Container.ContainerID == p.ContainerFurnaceResult && count != (have+1)/2 {
		return have // Java can't leave part of the output behind.
	}
	return min(count, have)
}

func (i *inventory) requests(batch []p.ItemStackRequest) {
	if len(batch) > 64 {
		i.err = errors.New("too many inventory requests")
		return
	}
	if len(batch) == 0 {
		return
	}
	if (i.menu.pending != nil || i.refreshing()) && len(i.deferred)+len(batch) <= 64 {
		// The client doesn't wait for one recipe before it asks for the next. Don't plan from a half-told window either.
		i.deferred = append(i.deferred, batch...)
		return
	}
	reply := &packet.ItemStackResponse{}
	refresh := false
	for _, req := range batch {
		response := p.ItemStackResponse{RequestID: req.RequestID, Status: p.ItemStackResponseStatusError}
		if !i.blocked() && !i.dead && i.joined.GameMode != 3 && len(req.Actions) > 0 && len(req.Actions) <= 64 && i.budget > 0 {
			i.budget--
			r := i.plan(req.RequestID)
			if r.apply(req) && r.commit(&response) {
				if r.wait != nil {
					continue
				}
				response.Status = p.ItemStackResponseStatusOK
			}
		}
		if response.Status != p.ItemStackResponseStatusOK {
			refresh = true
		}
		reply.Responses = append(reply.Responses, response)
	}
	if len(reply.Responses) > 0 {
		i.send(reply)
	}
	if refresh {
		i.sync()
	}
}

func (r *inventoryRequest) apply(req p.ItemStackRequest) bool {
	if len(req.Actions) == 0 || r.menu.pending != nil {
		return false
	}
	if len(req.Actions) > 1 {
		if src, _, _, ok := transferAction(req.Actions[0]); ok && src.Container.ContainerID == p.ContainerFurnaceResult {
			return r.splitFurnace(req.Actions)
		}
	}
	if handled, ok := r.bundleRequest(req.Actions); handled {
		return ok
	}
	switch req.Actions[0].(type) {
	case *p.CraftRecipeStackRequestAction, *p.AutoCraftRecipeStackRequestAction, *p.CraftRecipeOptionalStackRequestAction, *p.CraftGrindstoneRecipeStackRequestAction, *p.CraftLoomRecipeStackRequestAction, *p.CraftNonImplementedStackRequestAction, *p.BeaconPaymentStackRequestAction:
		return r.craft(req)
	}
	var creative uint32
	for j, action := range req.Actions {
		switch a := action.(type) {
		case *p.CraftCreativeStackRequestAction:
			if j != 0 || r.joined.GameMode != 1 || r.menu.id != 0 || !r.creative[a.CreativeItemNetworkID] {
				return false
			}
			creative = a.CreativeItemNetworkID
		case *p.TakeStackRequestAction:
			if creative != 0 && j != len(req.Actions)-1 || !r.transfer(a.Source, a.Destination, int32(a.Count), creative) {
				return false
			}
		case *p.PlaceStackRequestAction:
			if creative != 0 && j != len(req.Actions)-1 || !r.transfer(a.Source, a.Destination, int32(a.Count), creative) {
				return false
			}
		case *p.SwapStackRequestAction:
			src, b := r.resolve(a.Source), r.resolve(a.Destination)
			if creative != 0 || src < 0 || b < 0 || !r.swap(src, b) {
				return false
			}
		case *p.DropStackRequestAction:
			if creative != 0 {
				if j != len(req.Actions)-1 || r.creativeSlot >= 0 || a.Source.Container.ContainerID != p.ContainerCreatedOutput || a.Source.Slot != 50 || a.Count == 0 {
					return false
				}
				preset, ok := r.inventory.ctx.CreativePreset(creative)
				if !ok {
					return false
				}
				preset.Count = min(preset.MaxCount(), int32(a.Count))
				r.command = func() error { return r.java.CreativeSlot(-1, preset) }
				return true
			}
			n := r.resolve(a.Source)
			if len(req.Actions) != 1 || n < 0 || !r.drop(n, int32(a.Count)) {
				return false
			}
		case *p.DestroyStackRequestAction:
			n := r.resolve(a.Source)
			if creative != 0 {
				if n < 5 || n >= r.clickPlan.cursor() || r.creativeSlot >= 0 || int32(a.Count) != r.slots[n].Count || j != len(req.Actions)-2 {
					return false
				}
				var dst p.StackRequestSlotInfo
				switch next := req.Actions[j+1].(type) {
				case *p.TakeStackRequestAction:
					dst = next.Destination
				case *p.PlaceStackRequestAction:
					dst = next.Destination
				default:
					return false
				}
				if r.resolve(dst) != n {
					return false
				}
				r.slots[n] = items.Stack{}
				continue
			}
			if len(req.Actions) != 1 || r.joined.GameMode != 1 || r.menu.id != 0 || n < 5 || a.Count == 0 || int32(a.Count) > r.slots[n].Count {
				return false
			}
			if n == r.clickPlan.cursor() {
				tmp := r.scratch(-1)
				if tmp < 0 || !r.move(n, tmp, int32(a.Count)) {
					return false
				}
				n = tmp
			}
			split(&r.slots[n], int32(a.Count))
			r.creativeSlot, r.creativeStack = n, r.slots[n]
		case *p.MineBlockStackRequestAction:
			if len(req.Actions) != 1 || a.HotbarSlot != r.selected || a.StackNetworkID != r.player[36+r.selected].view.StackNetworkID {
				return false
			}
			return true
		case *p.CraftResultsDeprecatedStackRequestAction:
			if creative == 0 {
				return false
			}
		default:
			return false
		}
	}
	return len(r.clicks) > 0 || r.creativeSlot >= 0
}

func transferAction(action p.StackRequestAction) (src, dst p.StackRequestSlotInfo, count byte, ok bool) {
	switch a := action.(type) {
	case *p.TakeStackRequestAction:
		return a.Source, a.Destination, a.Count, true
	case *p.PlaceStackRequestAction:
		return a.Source, a.Destination, a.Count, true
	}
	return
}

// Java cannot put a remainder back into the furnace output.
func (r *inventoryRequest) splitFurnace(actions []p.StackRequestAction) bool {
	src, _, _, _ := transferAction(actions[0])
	n := r.resolve(src)
	if n < 0 {
		return false
	}
	var count int32
	for _, a := range actions {
		_, _, amount, ok := transferAction(a)
		if !ok || amount == 0 {
			return false
		}
		count += int32(amount)
	}
	extra := r.cookedCount(src, n, count) - count
	if extra < 0 {
		return false
	}
	count += extra
	if count != r.slots[n].Count && count != (r.slots[n].Count+1)/2 || !r.take(n, count) {
		return false
	}
	for j, a := range actions {
		from, to, amount, _ := transferAction(a)
		dest, part := r.resolve(to), int32(amount)
		if j == len(actions)-1 {
			part += extra
		}
		if r.resolve(from) != n || dest < 0 || dest == r.clickPlan.cursor() || !r.place(dest, part) {
			return false
		}
	}
	return true
}

func (r *inventoryRequest) transfer(src, dest p.StackRequestSlotInfo, count int32, creative uint32) bool {
	to := r.resolve(dest)
	if to < 0 || count <= 0 {
		return false
	}
	if creative != 0 {
		if r.creativeSlot != -1 || src.Container.ContainerID != p.ContainerCreatedOutput || src.Slot != 50 || to < 5 {
			return false
		}
		item, ok := r.inventory.ctx.CreativePreset(creative)
		if !ok {
			return false
		}
		count = min(count, item.MaxCount())
		item.Count = count
		if count <= 0 || !r.accepts(to, item) {
			return false
		}
		if to == r.clickPlan.cursor() {
			tmp := r.scratch(-1)
			if tmp < 0 || r.slots[to].Count != 0 {
				return false
			}
			r.creativeSlot, r.creativeStack, r.before = tmp, item, true
			r.slots[tmp] = item
			return r.take(tmp, count)
		}
		if old := r.slots[to]; old.Count != 0 {
			if !compatible(old, item) || old.Count+count > item.MaxCount() {
				return false
			}
			item.Count += old.Count
		}
		r.slots[to] = item
		r.creativeSlot, r.creativeStack = to, item
		return true
	}
	from := r.resolve(src)
	return from >= 0 && r.move(from, to, r.cookedCount(src, from, count))
}

func (r *inventoryRequest) commit(response *p.ItemStackResponse) bool {
	if len(r.clicks) > r.budget || r.creativeStack.PreviewOnly() {
		return false
	}
	r.budget -= len(r.clicks)
	send := func(err error) bool { r.forward(err); return err == nil }
	if r.command != nil && !send(r.command()) {
		return false
	}
	if r.before && !send(r.java.CreativeSlot(int16(r.creativeSlot), r.creativeStack)) {
		return false
	}
	for _, k := range r.clicks {
		k.ContainerID, k.StateID = r.menu.id, r.menu.state
		if !send(r.java.ContainerClick(k)) {
			return false
		}
	}
	if !r.before && r.creativeSlot >= 0 && !send(r.java.CreativeSlot(int16(r.creativeSlot), r.creativeStack)) {
		return false
	}
	if r.wait != nil {
		r.menu.pending = r.wait
		if len(r.clicks) > 0 {
			r.menu.quiet = time.Now().Add(time.Second)
		}
		for n, s := range r.wait.filled {
			r.set(r.menu.slots[n], s, r.id)
		}
		return true
	}
	for n := range r.consumed {
		r.menu.slots[n].request = r.id
	}
	changed := false
	for n, s := range r.slots {
		slot := r.menu.slots[n]
		if _, touched := r.touched[n]; !r.set(slot, s, r.id) && (!touched || r.menu.gridSlot(n)) {
			continue
		}
		changed = changed || r.hand(slot)
		ref, ok := r.refs[n]
		if !ok {
			ref, _ = r.menu.bedSlot(n)
		}
		appendResponse(response, ref, slot.view)
		if slot.contents != nil {
			r.send(slot.contents)
		}
	}
	if changed {
		r.dispatch(heldChanged{})
	}
	return true
}

func appendResponse(response *p.ItemStackResponse, ref items.Slot, v p.ItemInstance) {
	n := slices.IndexFunc(response.ContainerInfo, func(c p.StackResponseContainerInfo) bool { return c.Container.ContainerID == ref.Container })
	if n < 0 {
		n = len(response.ContainerInfo)
		response.ContainerInfo = append(response.ContainerInfo, p.StackResponseContainerInfo{Container: p.FullContainerName{ContainerID: ref.Container}})
	}
	entry := &response.ContainerInfo[n]
	display, _ := v.Stack.NBTData["display"].(map[string]any)
	name, _ := display["Name"].(string)
	damage, _ := v.Stack.NBTData["Damage"].(int32)
	entry.SlotInfo = append(entry.SlotInfo, p.StackResponseSlotInfo{DurabilityCorrection: min(32767, max(0, damage)), Slot: ref.Index, HotbarSlot: ref.Index, Count: byte(v.Stack.Count), StackNetworkID: v.StackNetworkID, CustomName: name})
}
