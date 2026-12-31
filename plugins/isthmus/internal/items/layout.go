package items

import p "github.com/sandertv/gophertunnel/minecraft/protocol"

// Slot uses stack-request container IDs, not window IDs.
type Slot struct{ Container, Index byte }
type Layout struct {
	ContainerType byte
	slots         []Slot
	output        int
}

func (l Layout) Len() int { return len(l.slots) }
func (l Layout) Bedrock(java int) (Slot, bool) {
	if java < 0 || java >= len(l.slots) || l.slots[java].Container == 255 {
		return Slot{}, false
	}
	return l.slots[java], true
}
func (l Layout) Java(s Slot) (int, bool) {
	switch s.Container {
	case p.ContainerCombinedHotBarAndInventory, p.ContainerHotBar, p.ContainerInventory:
		if s.Index < 9 {
			s.Container = p.ContainerHotBar
		} else {
			s.Container = p.ContainerInventory
		}
	case p.ContainerOffhand:
		if s.Index == 0 {
			s.Index = 1
		}
	case p.ContainerCreatedOutput:
		if s.Index == 50 && len(l.slots) > 0 && l.output >= 0 {
			return l.output, true
		}
		return 0, false
	}
	for j, v := range l.slots {
		if v == s && v.Container != 255 {
			return j, true
		}
	}
	return 0, false
}
func (l *Layout) add(container byte, start, count int) {
	for i := range count {
		l.slots = append(l.slots, Slot{container, byte(start + i)})
	}
}
func (l *Layout) inventory() { l.add(p.ContainerInventory, 9, 27); l.add(p.ContainerHotBar, 0, 9) }
func Player() Layout {
	l := Layout{ContainerType: 255, slots: []Slot{{p.ContainerCraftingOutputPreview, 0}}}
	l.add(p.ContainerCraftingInput, 28, 4)
	l.add(p.ContainerArmor, 0, 4)
	l.inventory()
	l.add(p.ContainerOffhand, 1, 1)
	return l
}

// Horse handles OpenScreenHorse's column count. Use equipment -1 for a
// mount with both slots, 0 for a donkey or mule, and 1 for a llama.
func Horse(columns, equipment int) (Layout, bool) {
	if columns < 0 || columns > 5 || equipment < -1 || equipment > 1 {
		return Layout{}, false
	}
	l := Layout{ContainerType: p.ContainerTypeHorse, output: -1}
	l.add(p.ContainerHorseEquip, 0, 2)
	if equipment >= 0 {
		l.slots[1-equipment] = Slot{255, 0}
		l.slots[equipment].Index = 0
	}
	l.add(p.ContainerLevelEntity, 1, columns*3)
	l.inventory()
	return l, true
}

type menuSpec struct {
	kind   byte
	output int
	inputs []Slot
}

var menus = map[string]menuSpec{
	"anvil":             {p.ContainerTypeAnvil, 2, []Slot{{p.ContainerAnvilInput, 1}, {p.ContainerAnvilMaterial, 2}, {p.ContainerAnvilResultPreview, 50}}},
	"beacon":            {p.ContainerTypeBeacon, -1, []Slot{{p.ContainerBeaconPayment, 27}}},
	"brewing_stand":     {p.ContainerTypeBrewingStand, -1, []Slot{{p.ContainerBrewingStandResult, 1}, {p.ContainerBrewingStandResult, 2}, {p.ContainerBrewingStandResult, 3}, {p.ContainerBrewingStandInput, 0}, {p.ContainerBrewingStandFuel, 4}}},
	"crafting":          {p.ContainerTypeWorkbench, 0, []Slot{{p.ContainerCraftingOutputPreview, 0}}},
	"enchantment":       {p.ContainerTypeEnchantment, -1, []Slot{{p.ContainerEnchantingInput, 14}, {p.ContainerEnchantingMaterial, 15}}},
	"furnace":           furnace(p.ContainerTypeFurnace, p.ContainerFurnaceIngredient),
	"blast_furnace":     furnace(p.ContainerTypeBlastFurnace, p.ContainerBlastFurnaceIngredient),
	"smoker":            furnace(p.ContainerTypeSmoker, p.ContainerSmokerIngredient),
	"grindstone":        {p.ContainerTypeGrindstone, 2, []Slot{{p.ContainerGrindstoneInput, 16}, {p.ContainerGrindstoneAdditional, 17}, {p.ContainerGrindstoneResultPreview, 50}}},
	"lectern":           {p.ContainerTypeLectern, -1, []Slot{{p.ContainerLevelEntity, 0}}},
	"loom":              {p.ContainerTypeLoom, 3, []Slot{{p.ContainerLoomInput, 9}, {p.ContainerLoomDye, 10}, {p.ContainerLoomMaterial, 11}, {p.ContainerLoomResultPreview, 50}}},
	"merchant":          {p.ContainerTypeTrade, 2, []Slot{{p.ContainerTradeTwoIngredientOne, 4}, {p.ContainerTradeTwoIngredientTwo, 5}, {p.ContainerTradeTwoResultPreview, 50}}},
	"smithing":          {p.ContainerTypeSmithingTable, 3, []Slot{{p.ContainerSmithingTableTemplate, 53}, {p.ContainerSmithingTableInput, 51}, {p.ContainerSmithingTableMaterial, 52}, {p.ContainerSmithingTableResultPreview, 50}}},
	"cartography_table": {p.ContainerTypeCartography, 2, []Slot{{p.ContainerCartographyInput, 12}, {p.ContainerCartographyAdditional, 13}, {p.ContainerCartographyResultPreview, 50}}},
	"stonecutter":       {p.ContainerTypeStonecutter, 1, []Slot{{p.ContainerStonecutterInput, 3}, {p.ContainerStonecutterResultPreview, 50}}},
	"generic_3x3":       storage(p.ContainerTypeDispenser, p.ContainerLevelEntity, 9),
	"crafter_3x3":       storage(p.ContainerTypeCrafter, p.ContainerLevelEntity, 9),
	"hopper":            storage(p.ContainerTypeHopper, p.ContainerLevelEntity, 5),
	"jukebox":           storage(p.ContainerTypeContainer, p.ContainerLevelEntity, 27),
	"shulker_box":       storage(p.ContainerTypeContainer, p.ContainerShulkerBox, 27),
}

func furnace(kind, input byte) menuSpec {
	return menuSpec{kind, -1, []Slot{{input, 0}, {p.ContainerFurnaceFuel, 1}, {p.ContainerFurnaceResult, 2}}}
}
func storage(kind, container byte, n int) menuSpec {
	var l Layout
	l.add(container, 0, n)
	return menuSpec{kind, -1, l.slots}
}

// Menu uses the protocol 779 minecraft:menu ID, not Calcite's internal enum.
// Check the block when choosing a dispenser vs dropper or chest vs barrel.
func Menu(id int32) (Layout, bool) {
	name := short(lookup(table.Menus, id))
	m, ok := menus[name]
	if id >= 0 && id < 6 {
		m = storage(p.ContainerTypeContainer, p.ContainerLevelEntity, 9*(int(id)+1))
	} else if !ok {
		return Layout{}, false
	}
	l := Layout{ContainerType: m.kind, output: m.output, slots: append([]Slot(nil), m.inputs...)}
	if name == "crafting" {
		l.add(p.ContainerCraftingInput, 32, 9)
	}
	if name != "lectern" {
		l.inventory()
	}
	if name == "crafter_3x3" {
		l.add(p.ContainerCrafterLevelEntity, 50, 1)
	}
	return l, true
}
