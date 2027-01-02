package session

import (
	"maps"
	"slices"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

// craftRecipe is what a recipe in the client's book makes, and what it needs in the grid.
type craftRecipe struct {
	output p.ItemType
	width  int // 0 for shapeless
	inputs []p.ItemDescriptorCount
}

// cells gives the slot of each ingredient in a square grid. Slot 0 is the output.
func (c craftRecipe) cells(size int) []int {
	out := make([]int, len(c.inputs))
	for n := range c.inputs {
		row, col := n/size, n%size
		if c.width > 0 {
			row, col = n/c.width, n%c.width
		}
		if row >= size || col >= size {
			return nil
		}
		out[n] = 1 + row*size + col
	}
	return out
}

// fillGrid puts exactly the items the client named into the grid. Java's recipe book picks ingredients by its own
// rules. It can take them from other slots, and it can't mix two kinds of planks.
// used counts the items to take from each slot. The result holds what one craft takes from each cell.
func (r *inventoryRequest) fillGrid(recipe craftRecipe, times int32, used map[int]int32, busy map[int]bool) (map[int]int32, bool) {
	size := 2
	if r.layout.ContainerType == p.ContainerTypeWorkbench {
		size = 3
	}
	cells := recipe.cells(size)
	if len(cells) == 0 {
		return nil, false
	}
	views := make(map[int]p.ItemStack, len(used))
	sources := maps.Clone(used)
	for n := range used {
		views[n] = r.menu.slots[n].view.Stack
	}
	// What the player left on the cursor or in the grid would end up in the recipe.
	for n := range size*size + 1 {
		from := n
		if n == 0 {
			from = r.clickPlan.cursor()
		}
		count := r.slots[from].Count
		if count == 0 {
			continue
		}
		to := r.spare(busy)
		if to < 0 || from != r.clickPlan.cursor() && !r.take(from, count) || !r.place(to, count) {
			return nil, false
		}
		busy[to] = true
		if amount, ok := sources[from]; ok {
			sources[to], views[to] = amount, views[from]
			delete(sources, from)
		}
	}
	need := make([]int32, len(cells))
	use := make(map[int]int32, len(cells))
	for n, in := range recipe.inputs {
		if in.Count > 0 {
			need[n] = times * in.Count
			use[cells[n]] = in.Count
		}
	}
	for _, from := range slices.Sorted(maps.Keys(sources)) {
		amount, count := sources[from], r.slots[from].Count
		picked := count
		if half := (count + 1) / 2; amount <= half {
			picked = half
		}
		// Java only picks up all or half. Return the rest to the slot before or after filling, whichever takes
		// fewer clicks.
		if picked-amount > amount {
			picked = count
		} else {
			picked = amount
		}
		if !r.take(from, picked) {
			return nil, false
		}
		rest := picked - amount
		for n, in := range recipe.inputs {
			part := min(amount, need[n])
			if part == 0 || !ingredientMatches(in, views[from]) {
				continue
			}
			if !r.place(cells[n], part) {
				return nil, false
			}
			amount -= part
			need[n] -= part
		}
		if amount != 0 || rest > 0 && !r.place(from, rest) {
			return nil, false
		}
	}
	for _, left := range need {
		if left != 0 {
			return nil, false
		}
	}
	return use, true
}

// spare finds an empty inventory slot that this request doesn't use.
func (r *inventoryRequest) spare(busy map[int]bool) int {
	for n, s := range r.slots[:r.clickPlan.cursor()] {
		slot, ok := r.layout.Bedrock(n)
		if ok && !busy[n] && s.Count == 0 && (slot.Container == p.ContainerInventory || slot.Container == p.ContainerHotBar) {
			return n
		}
	}
	return -1
}

// takeCraft picks up one result and uses up its ingredients. Java stays silent when the click predicts all of that.
// A wrong prediction makes it send the whole window again for each craft.
func (r *inventoryRequest) takeCraft(c *pendingCraft, out items.Stack) bool {
	hand := &r.slots[r.clickPlan.cursor()]
	if hand.Count != 0 && (!compatible(*hand, out) || hand.Count+out.Count > out.MaxCount()) {
		return false
	}
	held := hand.Count
	*hand = out
	hand.Count += held
	r.slots[c.output] = items.Stack{}
	if len(c.use) == 0 {
		return r.click(c.output, 0, pickup)
	}
	more := true
	cells := slices.Sorted(maps.Keys(c.use))
	for _, n := range cells {
		if r.slots[n].Count < c.use[n] {
			return false
		}
		split(&r.slots[n], c.use[n])
		more = more && r.slots[n].Count >= c.use[n]
	}
	if more {
		r.slots[c.output] = out
	}
	return r.click(c.output, 0, pickup, cells...)
}
