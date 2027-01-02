package session

import (
	"math"
	"strings"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (i *inventory) containers() {
	i.specialMenus()
	on(i.session, func(e *packet.InventoryTransaction) {
		switch use := e.TransactionData.(type) {
		case *p.UseItemTransactionData:
			i.lastBlock = use.BlockPosition
		case *p.UseItemOnEntityTransactionData:
			if use.TargetEntityRuntimeID >= 2 && use.TargetEntityRuntimeID <= 1<<32+1 {
				i.lastEntity = int64(use.TargetEntityRuntimeID)
			}
		}
	})
	on(i.session, func(e *packet.PlayerAuthInput) {
		if use, ok := e.ItemInteractionData.Value(); ok {
			i.lastBlock = use.BlockPosition
		}
	})
	on(i.session, func(e *packet.Interact) {
		if e.ActionType == packet.InteractActionOpenInventory && e.TargetEntityRuntimeID == self && !i.riding && i.menu == &i.own && !i.dead && !i.blocked() && !i.own.opened {
			i.displayMenu()
		}
	})
	on(i.session, func(e java.OpenScreen) {
		l, ok := items.Menu(e.Menu)
		if !ok || e.ContainerID <= 0 {
			i.forward(i.java.ContainerClose(e.ContainerID))
			return
		}
		if i.takeBook && l.ContainerType == p.ContainerTypeLectern {
			i.takeBook = false
			i.forward(i.java.ContainerButton(e.ContainerID, 3))
			i.forward(i.java.ContainerClose(e.ContainerID))
			return
		}
		i.openMenu(l, e.ContainerID, e.Title, i.lastEntity)
	})
	on(i.session, func(e java.MountScreen) {
		equipment, known := i.mounts[e.EntityID]
		if !known {
			equipment = -1
		}
		l, ok := items.Horse(int(e.Columns), equipment)
		if !ok || e.ContainerID <= 0 {
			i.forward(i.java.ContainerClose(e.ContainerID))
			return
		}
		i.openMenu(l, e.ContainerID, "", int64(i.runtimeID(e.EntityID)))
	})
	on(i.session, i.clientClose)
	on(i.session, i.windowTick)
	on(i.session, i.windowReply)
	on(i.session, func(e java.ContainerClose) {
		if e.ContainerID == i.menu.id {
			i.closeMenu(true)
		}
	})
	on(i.session, func(e java.Death) {
		if e.EntityID == i.joined.EntityID {
			i.closeMenu(true)
		}
	})
	on(i.session, func(worldReset) {
		i.closeMenu(true)
		i.closing = nil
		i.deferred, i.refreshAt = nil, time.Time{}
		i.closedID = 0
		i.takeBook = false
		i.lastBlock = p.BlockPos{}
		i.lastEntity = 0
	})
	on(i.session, func(java.Reconfiguring) {
		i.creative = nil
		i.player = [46]inventorySlot{}
		i.own.state = 0
		i.selected = 0
	})
	on(i.session, func(spawned) {
		if i.menu.id != 0 && !i.menu.opened {
			i.showMenu()
		}
	})
	on(i.session, i.property)
	on(i.session, func(e *packet.LecternUpdate) {
		m := i.menu
		if m.layout.ContainerType != p.ContainerTypeLectern || e.Position != m.holder {
			return
		}
		current, page := m.data[0]/2, int16(e.Page)
		if page == current {
			i.forward(i.java.ContainerClose(m.id))
			i.send(&packet.ContainerClose{WindowID: m.window, ContainerType: m.layout.ContainerType})
			i.closeMenu(false)
			i.dispatch(inventoryClosed{})
		} else if page < 50 && (page == current+1 || page == current-1) {
			i.forward(i.java.ContainerButton(m.id, 100+int32(page)*2))
		}
	})
	on(i.session, func(e *packet.PlayerToggleCrafterSlotRequest) {
		if i.menu.layout.ContainerType == p.ContainerTypeCrafter && i.menu.holder == (p.BlockPos{e.PosX, e.PosY, e.PosZ}) && e.Slot < 9 {
			i.forward(i.java.SlotState(i.menu.id, int32(e.Slot), !e.Disabled))
		}
	})
	on(i.session, func(e *packet.ServerboundStonecutterSetRecipe) {
		if i.menu.layout.ContainerType == p.ContainerTypeStonecutter && i.menu.window == e.ContainerID && e.RecipeIndex >= 0 && e.RecipeIndex < 4096 {
			i.menu.cut = e.RecipeIndex
			i.forward(i.java.ContainerButton(i.menu.id, e.RecipeIndex))
		}
	})
}

func (i *inventory) openMenu(l items.Layout, id int32, title string, entity int64) {
	if i.menu.id != 0 || i.own.opened {
		i.closeMenu(true)
	}
	i.closedID = 0
	i.nextWindow = i.nextWindow%99 + 1
	m := i.makeMenu(l, id)
	m.title, m.entity, m.window = title, entity, i.nextWindow
	i.menu = &m
	i.changed = time.Now()
	if i.ready {
		i.showMenu()
	}
}

func (i *inventory) showMenu() {
	m := i.menu
	if i.closing != nil || m.opened || m.ping != 0 || !m.retryAt.IsZero() {
		return
	}
	if m.layout.ContainerType == p.ContainerTypeLectern && !m.content {
		return // The client reads the pages once, when the book opens.
	}
	if m.layout.ContainerType != p.ContainerTypeTrade && m.layout.ContainerType != p.ContainerTypeHorse {
		if !i.prepareHolder() {
			i.forward(i.java.ContainerClose(m.id))
			i.closeMenu(false)
			i.dispatch(inventoryClosed{})
			return
		}
		if len(m.fake) > 0 {
			i.waitForBlock()
			return
		}
	}
	i.displayMenu()
}

func (i *inventory) closeMenu(server bool) {
	i.cancelCraft()
	m := i.menu
	i.changed = time.Now()
	if m.opened && server {
		i.closing = &packet.ContainerClose{WindowID: m.window, ContainerType: m.layout.ContainerType, ServerSide: true}
		i.send(i.closing)
	}
	if len(m.fake) == 0 && i.readingLectern(javaPos(m.holder)) {
		pos := javaPos(m.holder)
		if state, ok := i.block(pos); ok {
			i.send(i.blockUpdates(model.BlockChange{Pos: pos, State: state})...)
		}
	}
	for _, pos := range m.fake {
		at := javaPos(pos)
		if state, ok := i.block(at); ok {
			i.send(world.BlockUpdate(model.BlockChange{Pos: at, State: state}, i.joined.Dimension)...)
		}
	}
	var removed []p.FullContainerName
	for n, slot := range m.slots {
		if slot.contents == nil {
			continue
		}
		win, _, ok := m.address(n)
		if ok && (win == p.WindowIDUI || m.id != 0 && win == uint32(m.window)) {
			removed = append(removed, slot.contents.Container)
		}
	}
	if len(removed) > 0 {
		i.send(&packet.ContainerRegistryCleanup{RemovedContainers: removed})
	}
	if m.id != 0 {
		i.closedID, i.closedLayout = m.id, m.layout
	}
	// Java disposes of the cursor and grid on close. Never place them a second time.
	i.menu = &i.own
	i.own.opened = false
	i.own.retries = 0
	i.own.ping = 0
	i.own.retryAt = time.Time{}
	i.cursor = inventorySlot{}
	clear(i.player[:5])
}

var holders = map[byte]string{
	p.ContainerTypeContainer: "chest", p.ContainerTypeWorkbench: "crafting_table", p.ContainerTypeFurnace: "furnace", p.ContainerTypeBlastFurnace: "blast_furnace", p.ContainerTypeSmoker: "smoker", p.ContainerTypeEnchantment: "enchanting_table", p.ContainerTypeBrewingStand: "brewing_stand", p.ContainerTypeAnvil: "anvil", p.ContainerTypeDispenser: "dispenser", p.ContainerTypeHopper: "hopper", p.ContainerTypeBeacon: "beacon", p.ContainerTypeLoom: "loom", p.ContainerTypeLectern: "lectern", p.ContainerTypeGrindstone: "grindstone", p.ContainerTypeStonecutter: "stonecutter", p.ContainerTypeCartography: "cartography_table", p.ContainerTypeSmithingTable: "smithing_table", p.ContainerTypeCrafter: "crafter",
}

func (i *inventory) prepareHolder() bool {
	m := i.menu
	name := holders[m.layout.ContainerType]
	if name == "" {
		return false
	}
	if slot, _ := m.layout.Bedrock(0); slot.Container == p.ContainerShulkerBox {
		name = "shulker_box"
	}
	double := name == "chest" && m.layout.Len() > 63
	pos := javaPos(i.lastBlock)
	if state, ok := i.block(pos); ok && inReach(i.pos.Pos, pos, 8) {
		block := strings.TrimPrefix(world.Info(state).Name, "minecraft:")
		matches := block == name
		switch name {
		case "chest":
			isDouble := world.ActorProperties(state)["type"]
			paired := isDouble == "left" || isDouble == "right"
			matches = (block == "chest" || block == "trapped_chest") && paired == double || !double && (block == "barrel" || block == "ender_chest")
		case "anvil":
			matches = matches || block == "chipped_anvil" || block == "damaged_anvil"
		case "shulker_box":
			matches = matches || strings.HasSuffix(block, "_shulker_box")
		case "dispenser":
			if block == "dropper" {
				m.layout.ContainerType = p.ContainerTypeDropper
				matches = true
			}
		}
		if matches {
			m.holder = i.lastBlock
			// Java sends the menu title on open, even when the chunk omits the block's name.
			if m.title != "" {
				i.send(&packet.BlockActorData{Position: m.holder, NBTData: map[string]any{"x": pos.X, "y": pos.Y, "z": pos.Z, "CustomName": m.title}})
			}
			return true
		}
	}
	id, ok := world.DefaultState("minecraft:" + name)
	if !ok {
		return false
	}
	feet := i.pos.Pos
	base := p.BlockPos{int32(math.Floor(feet.X)), int32(math.Floor(feet.Y)), int32(math.Floor(feet.Z))}
	for _, offset := range []p.BlockPos{{0, 3, 0}, {0, 2, 0}, {0, -2, 0}, {2, 0, 0}, {-3, 0, 0}, {0, 0, 2}, {0, 0, -2}} {
		at := p.BlockPos{base[0] + offset[0], base[1] + offset[1], base[2] + offset[2]}
		pair := p.BlockPos{at[0] + 1, at[1], at[2]}
		empty := func(b p.BlockPos) bool { state, ok := i.block(javaPos(b)); return ok && state == 0 }
		if !empty(at) || double && !empty(pair) {
			continue
		}
		m.holder = at
		m.fake = []p.BlockPos{at}
		if double {
			m.fake = append(m.fake, pair)
		}
		for n, b := range m.fake {
			i.send(&packet.UpdateBlock{Position: b, NewBlockRuntimeID: world.NetworkID(id), Flags: packet.BlockUpdateNetwork | packet.BlockUpdatePriority})
			if name == "chest" {
				tag := map[string]any{"CustomName": m.title}
				if double {
					other := m.fake[1-n]
					tag["pairx"], tag["pairz"] = other[0], other[2]
					if n == 1 {
						tag["pairlead"] = int32(1)
					}
				}
				i.send(actorData("Chest", javaPos(b), tag))
			}
		}
		return true
	}
	return false
}

func (i *inventory) property(e java.ContainerData) {
	m := i.menu
	if e.ContainerID != m.id || e.Slot < 0 || int(e.Slot) >= len(m.data) {
		return
	}
	m.data[e.Slot] = e.Value
	m.properties |= 1 << e.Slot
	if !m.opened {
		return
	}
	key, value := int32(e.Slot), int32(e.Value)
	switch m.layout.ContainerType {
	case p.ContainerTypeFurnace, p.ContainerTypeBlastFurnace, p.ContainerTypeSmoker:
		if key > 3 {
			return
		}
		key = [4]int32{1, 2, 0, 0}[key]
		if key == 0 {
			value = int32(m.data[2]) * 200 / max(1, int32(m.data[3]))
		}
	case p.ContainerTypeBrewingStand:
		switch key {
		case 0, 2:
			key = packet.ContainerDataBrewingStandBrewTime
			if total := int32(m.data[2]); total > 0 {
				value = (int32(m.data[0])*400 + total - 1) / total
			} else {
				value = int32(m.data[0])
			}
		case 1:
			if m.data[3] == 0 {
				i.send(&packet.ContainerSetData{WindowID: m.window, Key: packet.ContainerDataBrewingStandFuelTotal, Value: 20})
			}
		case 3:
			key = packet.ContainerDataBrewingStandFuelTotal
		default:
			return
		}
	case p.ContainerTypeCrafter:
		mask := int16(0)
		for n, v := range m.data[:9] {
			if v != 0 {
				mask |= 1 << n
			}
		}
		i.send(actorData("Crafter", javaPos(m.holder), map[string]any{"disabled_slots": mask, "crafting_ticks_remaining": int32(m.data[9]) * 10000}))
		return
	case p.ContainerTypeLectern:
		i.lectern()
		return
	case p.ContainerTypeEnchantment:
		i.enchantOptions()
		return
	}
	i.send(&packet.ContainerSetData{WindowID: m.window, Key: key, Value: value})
}

func (i *inventory) lectern() {
	m := i.menu
	if m.slots[0].stack.Count == 0 {
		return
	}
	pages, _ := m.slots[0].view.Stack.NBTData["pages"].([]map[string]any)
	i.send(actorData("Lectern", javaPos(m.holder), map[string]any{
		"book": i.tradeTag(m.slots[0].stack), "hasBook": byte(1), "page": int32(m.data[0]) / 2, "totalPages": int32(len(pages)),
	}))
}

// Replacing a lectern block while its book is open closes the reading screen.
func (s *session) readingLectern(pos model.BlockPos) bool {
	if s.inventory == nil {
		return false
	}
	m := s.inventory.menu
	return m != nil && m.opened && m.layout.ContainerType == p.ContainerTypeLectern && javaPos(m.holder) == pos
}

func (s *session) visibleChanges(changes []model.BlockChange) []model.BlockChange {
	if s.inventory == nil || s.inventory.menu == nil || s.inventory.menu.layout.ContainerType != p.ContainerTypeLectern {
		return changes
	}
	var out []model.BlockChange
	for j, c := range changes {
		if s.readingLectern(c.Pos) {
			if out == nil {
				out = make([]model.BlockChange, j, len(changes))
				copy(out, changes)
			}
		} else if out != nil {
			out = append(out, c)
		}
	}
	if out != nil {
		return out
	}
	return changes
}
