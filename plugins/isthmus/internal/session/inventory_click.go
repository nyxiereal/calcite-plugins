package session

import (
	"bytes"
	"slices"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

const (
	pickup    = 0
	throw     = 4
	outside   = -999
	maxClicks = 512 // a whole stack from nine split ingredients
)

// The last slot is the cursor. Discard the whole plan if any action fails.
type clickPlan struct {
	layout items.Layout
	slots  []items.Stack
	clicks []java.Click
	ctx    *items.Context
}

func compatible(a, b items.Stack) bool {
	return a.ID == b.ID && slices.Equal(a.Removed, b.Removed) && slices.EqualFunc(a.Added, b.Added, func(x, y items.Component) bool { return x.Type == y.Type && bytes.Equal(x.Data, y.Data) })
}
func equalStack(a, b items.Stack) bool { return a.Count == b.Count && compatible(a, b) }
func split(stack *items.Stack, n int32) items.Stack {
	part := *stack
	part.Count = n
	stack.Count -= n
	if stack.Count == 0 {
		*stack = items.Stack{}
	}
	return part
}
func bundle(a items.Stack) bool {
	name := items.JavaName(a.ID)
	return name == "minecraft:bundle" || strings.HasSuffix(name, "_bundle")
}

func (c *clickPlan) cursor() int { return len(c.slots) - 1 }

// click also predicts the other slots that the click changes.
func (c *clickPlan) click(slot int, button int8, input int32, others ...int) bool {
	if len(c.clicks) >= maxClicks {
		return false
	}
	carried, _ := c.ctx.Hash(c.slots[c.cursor()])
	k := java.Click{Slot: int16(slot), Button: button, Input: input, Carried: carried}
	if slot >= 0 {
		if h, err := c.ctx.Hash(c.slots[slot]); err == nil {
			k.Changed = []java.SlotChange{{Slot: int16(slot), Stack: h}}
		}
	}
	for _, n := range others {
		if h, err := c.ctx.Hash(c.slots[n]); err == nil {
			k.Changed = append(k.Changed, java.SlotChange{Slot: int16(n), Stack: h})
		}
	}
	c.clicks = append(c.clicks, k)
	return true
}

func (c *clickPlan) output(n int) bool {
	out, ok := c.layout.Java(items.Slot{Container: p.ContainerCreatedOutput, Index: 50})
	return ok && n == out
}

func (c *clickPlan) accepts(n int, a items.Stack) bool {
	if n == c.cursor() || a.Count == 0 {
		return true
	}
	slot, ok := c.layout.Bedrock(n)
	if !ok {
		return false
	}
	name := items.JavaName(a.ID)
	switch slot.Container {
	case p.ContainerCartographyInput:
		return name == "minecraft:filled_map"
	case p.ContainerCartographyAdditional:
		return name == "minecraft:paper" || name == "minecraft:glass_pane" || name == "minecraft:map"
	case p.ContainerArmor:
		if a.Count != 1 || slot.Index > 3 {
			return false
		}
		if slot.Index == 0 && (strings.HasSuffix(name, "_head") || strings.HasSuffix(name, "_skull") || name == "minecraft:carved_pumpkin") {
			return true
		}
		return strings.HasSuffix(name, [...]string{"_helmet", "_chestplate", "_leggings", "_boots"}[slot.Index]) || slot.Index == 1 && name == "minecraft:elytra"
	case p.ContainerFurnaceResult, p.ContainerCrafterLevelEntity:
		return false
	case p.ContainerShulkerBox:
		return !strings.HasSuffix(name, "shulker_box")
	case p.ContainerBrewingStandResult, p.ContainerHorseEquip, p.ContainerBeaconPayment, p.ContainerEnchantingInput:
		return a.Count == 1
	}
	return !c.output(n)
}

func (c *clickPlan) scratch(except int) int {
	for n, s := range c.slots[:c.cursor()] {
		slot, ok := c.layout.Bedrock(n)
		if ok && n != except && s.Count == 0 && (slot.Container == p.ContainerInventory || slot.Container == p.ContainerHotBar) {
			return n
		}
	}
	return -1
}

func (c *clickPlan) take(n int, amount int32) bool {
	src, carried := &c.slots[n], &c.slots[c.cursor()]
	if carried.Count != 0 || amount <= 0 || amount > src.Count {
		return false
	}
	var button int8
	count := src.Count
	if half := (count + 1) / 2; amount <= half && !bundle(*src) {
		count = half
		button = 1
	}
	*carried = split(src, count)
	if !c.click(n, button, pickup) {
		return false
	}
	if amount < count {
		if !c.accepts(n, *carried) {
			return false
		}
		return c.place(n, count-amount)
	}
	return true
}

func (c *clickPlan) place(n int, amount int32) bool {
	dst, carried := &c.slots[n], &c.slots[c.cursor()]
	if amount <= 0 || amount > carried.Count || dst.Count > 0 && !compatible(*dst, *carried) {
		return false
	}
	total := dst.Count + amount
	end := *carried
	end.Count = total
	if total > carried.MaxCount() || !c.accepts(n, end) {
		return false
	}
	for amount > 0 {
		var button int8
		part := amount
		if amount != carried.Count && total != carried.MaxCount() {
			button = 1
			part = 1
		}
		add := split(carried, part)
		add.Count += dst.Count
		*dst = add
		if !c.click(n, button, pickup) {
			return false
		}
		amount -= part
	}
	return true
}

func (c *clickPlan) move(from, to int, amount int32) bool {
	cursor := c.cursor()
	if from == to || amount <= 0 || amount > c.slots[from].Count || c.output(from) && amount != c.slots[from].Count {
		return false
	}
	if from == cursor {
		return c.place(to, amount)
	}
	if c.slots[cursor].Count == 0 {
		if to == cursor {
			return c.take(from, amount)
		}
		count := c.slots[from].Count
		if amount < count && amount < (count+1)/2-amount {
			return c.take(from, count) && c.place(to, amount) && c.place(from, count-amount)
		}
		return c.take(from, amount) && c.place(to, amount)
	}
	if to == cursor && compatible(c.slots[cursor], c.slots[from]) {
		hand, src := &c.slots[cursor], &c.slots[from]
		if hand.Count+amount > hand.MaxCount() {
			return false
		}
		if c.output(from) {
			hand.Count += amount
			*src = items.Stack{}
			return c.click(from, 0, pickup)
		}
		// Merge into the source first, pick it back up and return any excess.
		if src.Count+hand.Count <= src.MaxCount() && c.accepts(from, *hand) && !bundle(*src) {
			count := hand.Count + amount
			return c.place(from, hand.Count) && c.take(from, count)
		}
	}
	// Java pickup with a matching cursor puts items back into the source.
	tmp := c.scratch(to)
	if tmp < 0 || !c.place(tmp, c.slots[cursor].Count) || !c.take(from, amount) {
		return false
	}
	if to == cursor {
		if !c.place(tmp, amount) {
			return false
		}
	} else if !c.place(to, amount) {
		return false
	}
	return c.take(tmp, c.slots[tmp].Count)
}

func (c *clickPlan) swap(a, b int) bool {
	if a == b {
		return false
	}
	left, right := c.slots[a], c.slots[b]
	if left.Count == 0 {
		return c.move(b, a, right.Count)
	}
	if right.Count == 0 {
		return c.move(a, b, left.Count)
	}
	if !c.accepts(a, right) || !c.accepts(b, left) || compatible(left, right) || bundle(left) || bundle(right) {
		return false
	}
	if a == c.cursor() {
		a, b = b, a
	}
	if b == c.cursor() {
		c.slots[a], c.slots[b] = c.slots[b], c.slots[a]
		return c.click(a, 0, pickup)
	}
	if c.slots[c.cursor()].Count != 0 {
		return false
	}
	return c.take(a, left.Count) && c.swap(b, c.cursor()) && c.place(a, right.Count)
}

func (c *clickPlan) drop(n int, amount int32) bool {
	src := &c.slots[n]
	if c.output(n) || amount <= 0 || amount > src.Count || n != c.cursor() && c.slots[c.cursor()].Count != 0 {
		return false
	}
	for amount > 0 {
		count := int32(1)
		var button int8
		if amount == src.Count {
			count = amount
			button = 1
		}
		split(src, count)
		slot, input := n, int32(throw)
		if n == c.cursor() {
			slot, input, button = outside, pickup, 1-button
		}
		if !c.click(slot, button, input) {
			return false
		}
		amount -= count
	}
	return true
}
