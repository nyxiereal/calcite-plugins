package java

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

type HashedStack = items.HashedStack
type ComponentHash = items.ComponentHash

type SlotChange struct {
	Slot  int16
	Stack HashedStack
}
type Click struct {
	ContainerID, StateID int32
	Slot                 int16
	Button               int8
	Input                int32
	Changed              []SlotChange
	Carried              HashedStack
}

func (c *Client) ContainerClick(click Click) error {
	if len(click.Changed) > 128 || click.Input < 0 || click.Input > 6 {
		return errInvalid
	}
	p := packet{18}
	p.vi(click.ContainerID)
	p.vi(click.StateID)
	p.short(click.Slot)
	p = append(p, byte(click.Button))
	p.vi(click.Input)
	p.vi(int32(len(click.Changed)))
	for _, change := range click.Changed {
		p.short(change.Slot)
		b, err := items.EncodeHashed(change.Stack)
		if err != nil {
			return err
		}
		p = append(p, b...)
	}
	b, err := items.EncodeHashed(click.Carried)
	if err != nil {
		return err
	}
	return c.send(append(p, b...))
}

func (c *Client) HeldSlot(slot int16) error {
	if slot < 0 || slot > 8 {
		return errInvalid
	}
	p := packet{54}
	p.short(slot)
	return c.send(p)
}

func (c *Client) ContainerButton(container, button int32) error {
	return c.sendInts(17, container, button)
}

func (c *Client) ContainerClose(container int32) error { return c.sendInts(19, container) }

func (c *Client) CreativeSlot(slot int16, stack items.Stack) error {
	b, err := items.EncodeDelimited(stack)
	if err != nil {
		return err
	}
	p := packet{57}
	p.short(slot)
	return c.send(append(p, b...))
}

func (c *Client) SlotState(container, slot int32, enabled bool) error {
	p := packet{20}
	p.vi(slot)
	p.vi(container)
	p.bool(enabled)
	return c.send(p)
}

func (c *Client) RenameItem(name string) error {
	if !validString(name, 32767) {
		return errInvalid
	}
	p := packet{49}
	p.str(name)
	return c.send(p)
}

// SetBeacon clears either effect when its ID is -1.
func (c *Client) SetBeacon(primary, secondary int32) error {
	p := packet{53}
	for _, id := range []int32{primary, secondary} {
		if id < -1 {
			return errInvalid
		}
		p.bool(id >= 0)
		if id >= 0 {
			p.vi(id)
		}
	}
	return c.send(p)
}

func (c *Client) SelectTrade(index int32) error { return c.sendInts(52, index) }

func (c *Client) SelectBundleItem(slot, index int32) error { return c.sendInts(3, slot, index) }

func (c *Client) SignUpdate(pos model.BlockPos, front bool, lines [4]string) error {
	p := packet{62}
	if !p.blockPos(pos) {
		return errInvalid
	}
	for _, line := range lines {
		if !validString(line, 384) {
			return errInvalid
		}
		p.str(line)
	}
	p.bool(front)
	return c.send(p)
}

func (c *Client) EditBook(slot int32, pages []string, title *string) error {
	if len(pages) > 100 {
		return errInvalid
	}
	p := packet{24}
	p.vi(slot)
	p.vi(int32(len(pages)))
	for _, page := range pages {
		if !validString(page, 1024) {
			return errInvalid
		}
		p.str(page)
	}
	p.bool(title != nil)
	if title != nil {
		if !validString(*title, 32) {
			return errInvalid
		}
		p.str(*title)
	}
	return c.send(p)
}

func (c *Client) PlaceRecipe(container, recipe int32, maxCount bool) error {
	p := packet{39}
	p.vi(container)
	p.vi(recipe)
	p.bool(maxCount)
	return c.send(p)
}

func (c *Client) RecipeSettings(tab int32, open, filtering bool) error {
	if tab < 0 || tab >= 4 {
		return errInvalid
	}
	p := packet{47}
	p.vi(tab)
	p.bool(open)
	p.bool(filtering)
	return c.send(p)
}

func (c *Client) SeenRecipe(recipe int32) error { return c.sendInts(48, recipe) }
