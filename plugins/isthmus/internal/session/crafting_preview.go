package session

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Java display IDs and stonecutter variants occupy the lower ranges.
const previewBase = 0x60000000

type gridRecipe struct {
	width  int // 0 for shapeless, -1 for smithing
	inputs []p.ItemDescriptorCount
	count  uint16
	id     uint32
	result [32]byte
}

func (i *inventory) indexRecipes(d *packet.CraftingData) {
	if d.ClearRecipes {
		i.grids = make(map[p.ItemType][]gridRecipe)
		i.learned = 0
	}
	add := func(out p.ItemStack, width int, inputs []p.ItemDescriptorCount) {
		i.grids[out.ItemType] = append(i.grids[out.ItemType], gridRecipe{width: width, inputs: inputs, count: out.Count})
	}
	for _, r := range d.ShapedRecipes {
		if len(r.Output) == 1 {
			add(r.Output[0], int(r.Width), r.Input)
		}
	}
	for _, r := range d.ShapelessRecipes {
		if r.Block == "crafting_table" && len(r.Output) == 1 {
			add(r.Output[0], 0, r.Input)
		}
	}
	for _, r := range d.SmithingTransformRecipes {
		add(r.Result, -1, []p.ItemDescriptorCount{r.Template, r.Base, r.Addition})
	}
}

func ingredientMatches(in p.ItemDescriptorCount, s p.ItemStack) bool {
	if in.Count == 0 {
		return s.Count == 0
	}
	d, ok := in.Descriptor.(*p.DefaultItemDescriptor)
	return ok && s.Count != 0 && d.Name == itemNames[s.NetworkID] && (d.MetadataValue == 32767 || d.MetadataValue == int32(s.MetadataValue))
}

func (r gridRecipe) matches(width int, grid []*inventorySlot) bool {
	if r.width == 0 && width > 0 {
		used := 0
		for _, in := range r.inputs {
			found := false
			for j, slot := range grid {
				if used&(1<<j) == 0 && ingredientMatches(in, slot.view.Stack) {
					used |= 1 << j
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		for j, slot := range grid {
			if used&(1<<j) == 0 && slot.stack.Count > 0 {
				return false
			}
		}
		return true
	}
	if width != r.width || len(grid) != len(r.inputs) {
		return false
	}
	straight, mirror := true, width > 1
	for n, in := range r.inputs {
		straight = straight && ingredientMatches(in, grid[n].view.Stack)
		mirror = mirror && ingredientMatches(in, grid[n+width-1-2*(n%width)].view.Stack)
	}
	return straight || mirror
}

func (m *inventoryMenu) grid() (width int, slots []int, output int) {
	size := 2
	switch m.layout.ContainerType {
	case p.ContainerTypeSmithingTable:
		return -1, []int{0, 1, 2}, 3
	case p.ContainerTypeWorkbench:
		size = 3
	case 255:
	default:
		return
	}
	left, top, right, bottom := size, size, -1, -1
	for n, cell := range m.slots[1 : 1+size*size] {
		if cell.stack.Count != 0 {
			left, top = min(left, n%size), min(top, n/size)
			right, bottom = max(right, n%size), max(bottom, n/size)
		}
	}
	for row := top; row <= bottom; row++ {
		for col := left; col <= right; col++ {
			slots = append(slots, 1+row*size+col)
		}
	}
	return right - left + 1, slots, 0
}

// Bedrock checks its recipes when an input changes. Wait for the Java slot
// batch, then refresh just the affected inputs around the new definition.
func (i *inventory) gridRecipe(publish bool) uint32 {
	m := i.menu
	width, slots, output := m.grid()
	if len(slots) == 0 || i.grids == nil {
		return 0
	}
	result := m.slots[output]
	out := result.view.Stack
	if out.Count == 0 || result.stack.PreviewOnly() {
		return 0
	}
	grid := make([]*inventorySlot, len(slots))
	for j, n := range slots {
		grid[j] = m.slots[n]
		if grid[j].stack.PreviewOnly() || width < 0 && grid[j].stack.Count == 0 {
			return 0
		}
	}
	encoded, err := items.Encode(result.stack)
	if err != nil {
		return 0
	}
	key := sha256.Sum256(encoded)
	for _, recipe := range i.grids[out.ItemType] {
		if recipe.count == out.Count && (recipe.id == 0 || recipe.result == key) && recipe.matches(width, grid) {
			return recipe.id
		}
	}
	if !publish || i.learned >= 512 {
		return 0
	}
	inputs := make([]p.ItemDescriptorCount, len(grid))
	for n, slot := range grid {
		stack := slot.view.Stack
		if stack.Count == 0 {
			inputs[n].Descriptor = &p.InvalidItemDescriptor{}
			continue
		}
		name := itemNames[stack.NetworkID]
		if name == "" {
			return 0
		}
		inputs[n] = p.ItemDescriptorCount{Descriptor: &p.DefaultItemDescriptor{Name: name, MetadataValue: int32(stack.MetadataValue)}, Count: 1}
	}
	i.learned++
	id := uint32(previewBase) + i.learned
	i.grids[out.ItemType] = append(i.grids[out.ItemType], gridRecipe{width: width, inputs: inputs, count: out.Count, id: id, result: key})
	name := fmt.Sprintf("isthmus:%d", id)
	data := &packet.CraftingData{}
	if width < 0 {
		data.SmithingTransformRecipes = []p.SmithingTransformRecipe{{RecipeID: name, RecipeNetworkID: id, Template: inputs[0], Base: inputs[1], Addition: inputs[2], Block: "smithing_table", Result: out}}
		slots = slots[2:]
	} else {
		var uid uuid.UUID
		uid[6], uid[8] = 0x40, 0x80
		binary.BigEndian.PutUint32(uid[12:], id)
		data.ShapedRecipes = []p.ShapedRecipe{{RecipeID: name, RecipeNetworkID: id, UUID: uid, Block: "crafting_table", Width: int32(width), Height: int32(len(grid) / width), Input: inputs, Output: []p.ItemStack{out}, AssumeSymmetry: true}}
	}
	for _, n := range slots {
		window, index, _ := m.address(n)
		i.send(&packet.InventorySlot{WindowID: window, Slot: index})
	}
	i.send(data)
	for _, n := range slots {
		i.sendSlot(m, n)
	}
	return id
}

func (m *inventoryMenu) scheduleGrid(slot int) {
	switch m.layout.ContainerType {
	case 255, p.ContainerTypeWorkbench:
		if slot != 0 {
			return
		}
	case p.ContainerTypeSmithingTable:
		if slot != 3 {
			return
		}
	default:
		return
	}
	m.gridAt = time.Time{}
	if m.slots[slot].stack.Count != 0 {
		m.gridAt = time.Now().Add(150 * time.Millisecond)
	}
}
