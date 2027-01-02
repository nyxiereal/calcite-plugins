package session

import (
	"bytes"
	"encoding/binary"
	"slices"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type inventoryMenu struct {
	id, state       int32
	window          byte
	layout          items.Layout
	slots           []*inventorySlot
	title           string
	holder          p.BlockPos
	fake            []p.BlockPos
	entity          int64
	data            [12]int16
	opened, content bool
	retryAt         time.Time
	gridAt          time.Time
	retries         byte
	ping            int64
	properties      uint16
	offers          *java.MerchantOffers
	trades          []java.Trade
	pending         *pendingCraft
	cut             int32     // the stonecutter recipe Java was last told to select
	quiet           time.Time // hide the crafting grid until then, while Java fills and empties it for a recipe
}

func (m *inventoryMenu) gridSlot(n int) bool {
	slot, ok := m.bedSlot(n)
	return ok && (slot.Container == p.ContainerCraftingInput || slot.Container == p.ContainerCraftingOutputPreview)
}

var playerLayout = items.Player()

// An open container and the player's own menu share the same inventory slots.
func (i *inventory) makeMenu(l items.Layout, id int32) inventoryMenu {
	m := inventoryMenu{id: id, layout: l, slots: make([]*inventorySlot, l.Len()+1)}
	for n := range l.Len() {
		slot, ok := l.Bedrock(n)
		if id == 0 {
			m.slots[n] = &i.player[n]
		} else if ok && (slot.Container == p.ContainerInventory || slot.Container == p.ContainerHotBar) {
			j, _ := playerLayout.Java(slot)
			m.slots[n] = &i.player[j]
		} else {
			m.slots[n] = new(inventorySlot)
		}
	}
	m.slots[l.Len()] = &i.cursor
	return m
}

func (i *inventory) target(id int32) *inventoryMenu {
	if id == 0 {
		return &i.own
	}
	if id == i.menu.id {
		return i.menu
	}
	return nil
}

func (i *inventory) next() int32 {
	i.nextID++
	if i.nextID < 1 {
		i.nextID = 1
	}
	return i.nextID
}
func (i *inventory) set(dst *inventorySlot, s items.Stack, request int32) bool {
	if equalStack(dst.stack, s) {
		return false
	}
	id := int32(0)
	lost := dst.lost
	if request != 0 || lost != nil && time.Since(lost.at) > time.Second {
		lost = nil
	}
	if request == 0 && lost == nil && dst.request != 0 && dst.stack.Count != 0 {
		lost = &lostItem{dst.stack, dst.view.StackNetworkID, dst.request, time.Now()}
	}
	switch {
	case s.Count != 0 && lost != nil && equalStack(lost.stack, s):
		id, request, lost = lost.id, lost.request, nil
	case s.Count != 0:
		id = i.next()
	}
	// The original Java stack stays intact even if Bedrock cannot show its components.
	view, err := i.ctx.Bedrock(s, id)
	if err != nil {
		view, _ = i.ctx.Bedrock(items.Stack{ID: s.ID, Count: s.Count}, id)
		delete(view.Stack.NBTData, "bundle_id")
	}
	if dst.contents != nil && i.ready {
		i.send(&packet.ContainerRegistryCleanup{RemovedContainers: []p.FullContainerName{dst.contents.Container}})
	}
	// A burst of Q presses uses the original network ID and decreasing counts.
	var previous, recent, cooked [4]int32
	if request == 0 && s.Count > 0 && dst.stack.Count > 0 && compatible(s, dst.stack) {
		cooked[0] = dst.view.StackNetworkID
		copy(cooked[1:], dst.cooked[:])
	}
	if s.Count > 0 && s.Count < dst.stack.Count && compatible(s, dst.stack) {
		previous[0] = dst.view.StackNetworkID
		copy(previous[1:], dst.previous[:])
		if request == 0 {
			recent[0] = dst.view.StackNetworkID
			copy(recent[1:], dst.recent[:])
			request = dst.request
		}
	} else if request == 0 && durabilityWear(dst.stack, s) {
		recent[0] = dst.view.StackNetworkID
		copy(recent[1:], dst.recent[:])
	}
	*dst = inventorySlot{stack: s, view: view, request: request, previous: previous, recent: recent, cooked: cooked, lost: lost}
	if view.Stack.NBTData["bundle_id"] != nil {
		if stacks, err := i.ctx.BundleContents(s); err == nil {
			ids := make([]int32, len(stacks))
			for j := range ids {
				ids[j] = i.next()
			}
			dst.contents, _ = i.ctx.Bundle(s, id, ids)
		}
		if dst.contents == nil {
			delete(dst.view.Stack.NBTData, "bundle_id")
		}
	}
	return true
}
func (i *inventory) hand(slot *inventorySlot) bool {
	return slot == &i.player[36+i.selected] || slot == &i.player[45]
}

func (s inventorySlot) matchesHeld(reported p.ItemInstance) bool {
	if s.view.Stack.ItemType != reported.Stack.ItemType {
		return false
	}
	id := reported.StackNetworkID
	return id == 0 || id == s.view.StackNetworkID || slices.Contains(s.recent[:], id)
}

func durabilityWear(old, next items.Stack) bool {
	if old.Count <= 0 || old.Count != next.Count || old.ID != next.ID || !slices.Equal(old.Removed, next.Removed) {
		return false
	}
	var oldDmg, nextDmg uint64
	ia, ib := 0, 0
	for {
		for ia < len(old.Added) && items.ComponentName(old.Added[ia].Type) == "minecraft:damage" {
			v, n := binary.Uvarint(old.Added[ia].Data)
			if n <= 0 || n != len(old.Added[ia].Data) {
				return false
			}
			oldDmg = v
			ia++
		}
		for ib < len(next.Added) && items.ComponentName(next.Added[ib].Type) == "minecraft:damage" {
			v, n := binary.Uvarint(next.Added[ib].Data)
			if n <= 0 || n != len(next.Added[ib].Data) {
				return false
			}
			nextDmg = v
			ib++
		}
		if ia == len(old.Added) || ib == len(next.Added) {
			break
		}
		if old.Added[ia].Type != next.Added[ib].Type || !bytes.Equal(old.Added[ia].Data, next.Added[ib].Data) {
			return false
		}
		ia++
		ib++
	}
	return ia == len(old.Added) && ib == len(next.Added) && nextDmg > oldDmg
}

// Java can finish the previous click after Bedrock has already closed the window.
// Only the shared player slots survive the close.
func (i *inventory) closedSlot(id int32, n int, stack items.Stack) {
	if id != i.closedID || id <= 0 {
		return
	}
	slot, ok := i.closedLayout.Bedrock(n)
	if !ok || slot.Container != p.ContainerHotBar && slot.Container != p.ContainerInventory {
		return
	}
	if player, ok := playerLayout.Java(slot); ok {
		i.update(&i.own, player, stack)
	}
}
func (i *inventory) listen() {
	on(i.session, func(e java.ContainerContent) {
		m := i.target(e.ContainerID)
		if m == nil {
			if e.ContainerID == i.closedID && len(e.Items) == i.closedLayout.Len() {
				for n, stack := range e.Items {
					i.closedSlot(e.ContainerID, n, stack)
				}
			}
			return
		}
		if len(e.Items) != m.layout.Len() {
			if m.id != 0 {
				i.forward(i.java.ContainerClose(m.id))
				i.closeMenu(true)
			}
			return
		}
		m.content = true
		m.state = e.StateID
		changed := false
		for n, s := range e.Items {
			if i.set(m.slots[n], s, 0) && i.hand(m.slots[n]) {
				changed = true
			}
		}
		if i.menu == m {
			i.set(&i.cursor, e.Carried, 0)
			if slot, ok := m.layout.Java(items.Slot{Container: p.ContainerCreatedOutput, Index: 50}); ok {
				i.preview(m, slot)
			}
		}
		if i.menu == m && i.ready && !m.opened && m.layout.ContainerType == p.ContainerTypeLectern {
			i.showMenu()
		}
		if changed {
			i.dispatch(heldChanged{})
		}
		i.refreshAt = time.Now()
	})
	on(i.session, func(e java.ContainerSlot) {
		m := i.target(e.ContainerID)
		if m == nil {
			i.closedSlot(e.ContainerID, int(e.Slot), e.Stack)
			return
		}
		if e.Slot < 0 || int(e.Slot) >= m.layout.Len() {
			return
		}
		m.content = true
		m.state = e.StateID
		i.update(m, int(e.Slot), e.Stack)
		i.preview(m, int(e.Slot))
	})
	on(i.session, func(e java.PlayerInventory) {
		if n := playerIndex(e.Slot); n >= 0 {
			i.update(&i.own, n, e.Stack)
		}
	})
	on(i.session, func(e java.CursorItem) { i.update(i.menu, i.menu.layout.Len(), e.Stack) })
	on(i.session, func(e *packet.BlockPickRequest) {
		pos := javaPos(e.Position)
		if _, ok := i.block(pos); ok && inReach(i.pos.Pos, pos, 8) && !i.dead {
			i.forward(i.java.PickBlock(pos, e.AddBlockNBT && i.joined.GameMode == 1))
		}
	})
	on(i.session, func(e *packet.ActorPickRequest) {
		if e.EntityUniqueID >= 2 && e.EntityUniqueID <= 1<<32+1 && !i.dead {
			i.forward(i.java.PickEntity(int32(e.EntityUniqueID-2), e.WithData && i.joined.GameMode == 1))
		}
	})
}

// working says whether Java is still filling the grid for a recipe. The client must not see the steps in between.
// It gets the whole window once the recipe is done or has failed.
func (i *inventory) working() bool { return i.menu.pending != nil && i.menu.pending.filled != nil }

func playerIndex(n int32) int {
	switch {
	case n < 0 || n > 40:
		return -1
	case n < 9:
		return int(n) + 36
	case n < 36:
		return int(n)
	case n == 40:
		return 45
	default:
		return 44 - int(n)
	}
}

func (i *inventory) update(m *inventoryMenu, n int, s items.Stack) {
	slot := m.slots[n]
	if !i.set(slot, s, 0) {
		return
	}
	if i.hand(slot) {
		i.dispatch(heldChanged{})
	}
	if i.ready && !i.blocked() && m == i.menu && n == 0 && m.layout.ContainerType == p.ContainerTypeLectern {
		i.lectern()
	}
	if i.ready && !i.working() && (m == i.menu || n >= 5 && m == &i.own && n < 46) {
		i.sendSlot(m, n)
	}
}

func (m *inventoryMenu) bedSlot(n int) (items.Slot, bool) {
	if n == m.layout.Len() {
		return items.Slot{Container: p.ContainerCursor}, true
	}
	return m.layout.Bedrock(n)
}

func (m *inventoryMenu) address(n int) (uint32, uint32, bool) {
	slot, ok := m.bedSlot(n)
	if !ok {
		return 0, 0, false
	}
	index := uint32(slot.Index)
	switch slot.Container {
	case p.ContainerHotBar, p.ContainerInventory:
		return p.WindowIDInventory, index, true
	case p.ContainerArmor:
		return p.WindowIDArmour, index, true
	case p.ContainerOffhand:
		return p.WindowIDOffHand, 0, true
	case p.ContainerCrafterLevelEntity, p.ContainerLevelEntity, p.ContainerShulkerBox, p.ContainerFurnaceIngredient, p.ContainerFurnaceFuel, p.ContainerFurnaceResult, p.ContainerSmokerIngredient, p.ContainerBlastFurnaceIngredient, p.ContainerBrewingStandFuel, p.ContainerBrewingStandResult, p.ContainerBrewingStandInput, p.ContainerHorseEquip:
		return uint32(m.window), index, true
	case p.ContainerCraftingOutputPreview:
		return p.WindowIDUI, 50, true
	}
	return p.WindowIDUI, index, true
}

func (i *inventory) sendSlot(m *inventoryMenu, n int) {
	if i.blocked() && m == i.menu {
		return
	}
	win, index, ok := m.address(n)
	if !ok || !m.quiet.IsZero() && m.gridSlot(n) {
		return
	}
	slot := m.slots[n]
	i.send(&packet.InventorySlot{WindowID: win, Slot: index, NewItem: slot.view})
	if slot.contents != nil {
		i.send(slot.contents)
	}
}

// Java answers each click of a big craft with the whole window. Send the client only the last one of a burst.
const refreshQuiet = 10 * time.Millisecond

func (i *inventory) refresh() {
	if !i.ready || i.working() {
		return
	}
	if !i.refreshAt.IsZero() {
		i.refreshTicks++
		if time.Since(i.refreshAt) < refreshQuiet && i.refreshTicks < 3 {
			return
		}
		i.sync()
	}
	if len(i.deferred) > 0 && i.menu.pending == nil {
		i.resume()
	}
}

// refreshing says whether Java is in the middle of sending windows.
func (i *inventory) refreshing() bool { return i.ready && !i.refreshAt.IsZero() && !i.blocked() }

func (i *inventory) sync() {
	if i.blocked() {
		return
	}
	i.refreshAt, i.refreshTicks = time.Time{}, 0
	main, armour, off := make([]p.ItemInstance, 36), make([]p.ItemInstance, 4), make([]p.ItemInstance, 1)
	for n := 5; n <= 45; n++ {
		win, index, _ := i.own.address(n)
		item := i.player[n].view
		switch win {
		case p.WindowIDInventory:
			main[index] = item
		case p.WindowIDArmour:
			armour[index] = item
		case p.WindowIDOffHand:
			off[0] = item
		}
	}
	i.send(&packet.InventoryContent{Content: main}, &packet.InventoryContent{WindowID: p.WindowIDArmour, Content: armour}, &packet.InventoryContent{WindowID: p.WindowIDOffHand, Content: off})
	for n := 5; n <= 45; n++ {
		if pk := i.player[n].contents; pk != nil {
			i.send(pk)
		}
	}
	m := i.menu
	if m.layout.ContainerType == p.ContainerTypeLectern {
		i.lectern()
	}
	var contents []p.ItemInstance
	for n := range m.slots {
		win, index, ok := m.address(n)
		if !ok {
			continue
		}
		if win == p.WindowIDUI || m.layout.ContainerType == p.ContainerTypeCrafter && index == 50 {
			i.sendSlot(m, n)
			continue
		}
		if m.window > 0 && win == uint32(m.window) {
			if int(index) >= len(contents) {
				contents = append(contents, make([]p.ItemInstance, int(index)+1-len(contents))...)
			}
			contents[index] = m.slots[n].view
			if pk := m.slots[n].contents; pk != nil {
				i.send(pk)
			}
		}
	}
	if len(contents) > 0 {
		if m.layout.ContainerType == p.ContainerTypeContainer {
			size := 27
			if len(contents) > 27 {
				size = 54
			}
			contents = append(contents, make([]p.ItemInstance, size-len(contents))...)
		}
		i.send(&packet.InventoryContent{WindowID: uint32(m.window), Content: contents})
	}
}
