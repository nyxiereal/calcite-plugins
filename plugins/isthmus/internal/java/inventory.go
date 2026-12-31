package java

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

type OpenScreen struct {
	ContainerID, Menu int32
	Title             string
}
type MountScreen struct{ ContainerID, Columns, EntityID int32 }
type ContainerClose struct{ ContainerID int32 }
type ContainerContent struct {
	ContainerID, StateID int32
	Items                []items.Stack
	Carried              items.Stack
}
type ContainerSlot struct {
	ContainerID, StateID int32
	Slot                 int16
	Stack                items.Stack
}
type ContainerData struct {
	ContainerID int32
	Slot, Value int16
}
type CursorItem struct{ Stack items.Stack }
type PlayerInventory struct {
	Slot  int32
	Stack items.Stack
}
type HeldSlot struct{ Slot int32 }
type OpenBook struct{ Hand int32 }
type OpenSignEditor struct {
	Pos   model.BlockPos
	Front bool
}
type Cooldown struct {
	Group string
	Ticks int32
}
type MerchantOffers struct {
	ContainerID              int32
	Offers                   []Trade
	Level, XP                int32
	ShowProgress, CanRestock bool
}
type Trade struct {
	Buy, Sell, Second               items.Stack
	Exhausted                       bool
	Uses, MaxUses, XP, SpecialPrice int32
	Multiplier                      float32
	Demand                          int32
}

func init() {
	play.register((*session).openScreen, 61)
	play.register((*session).mountScreen, 43)
	play.register((*session).containerClose, 18)
	play.register((*session).content, 19)
	play.register((*session).containerData, 20)
	play.register((*session).slot, 21)
	play.register((*session).cursor, 99)
	play.register((*session).inventory, 111)
	play.register((*session).held, 108)
	play.register((*session).openBook, 60)
	play.register((*session).openSign, 62)
	play.register((*session).cooldown, 23)
	play.register((*session).offers, 54)
}

func (s *session) openScreen(r *reader) error {
	return s.publish(r, OpenScreen{r.varint(), r.varint(), r.component()})
}

func (s *session) mountScreen(r *reader) error {
	return s.publish(r, MountScreen{r.varint(), r.varint(), r.i32()})
}

func (s *session) containerClose(r *reader) error { return s.publish(r, ContainerClose{r.varint()}) }

func (s *session) content(r *reader) error {
	e := ContainerContent{ContainerID: r.varint(), StateID: r.varint(), Items: make([]items.Stack, r.count(4096))}
	for i := range e.Items {
		e.Items[i] = r.stack()
	}
	e.Carried = r.stack()
	return s.publish(r, e)
}

func (s *session) containerData(r *reader) error {
	return s.publish(r, ContainerData{r.varint(), int16(r.u16()), int16(r.u16())})
}

func (s *session) slot(r *reader) error {
	return s.publish(r, ContainerSlot{r.varint(), r.varint(), int16(r.u16()), r.stack()})
}

func (s *session) cursor(r *reader) error { return s.publish(r, CursorItem{r.stack()}) }

func (s *session) inventory(r *reader) error {
	return s.publish(r, PlayerInventory{r.varint(), r.stack()})
}

func (s *session) held(r *reader) error { return s.publish(r, HeldSlot{r.varint()}) }

func (s *session) openBook(r *reader) error { return s.publish(r, OpenBook{r.varint()}) }

func (s *session) openSign(r *reader) error {
	pos, side := r.blockPos(), r.varint()
	r.check(side == 0 || side == 1)
	return s.publish(r, OpenSignEditor{pos, side == 1})
}

func (s *session) cooldown(r *reader) error { return s.publish(r, Cooldown{r.str(32767), r.varint()}) }

func (s *session) offers(r *reader) error {
	e := MerchantOffers{ContainerID: r.varint(), Offers: make([]Trade, r.count(256))}
	for i := range e.Offers {
		t := Trade{Buy: r.item(items.DecodeCost), Sell: r.stack()}
		if r.bool() {
			t.Second = r.item(items.DecodeCost)
		}
		t.Exhausted = r.bool()
		t.Uses, t.MaxUses, t.XP, t.SpecialPrice = r.i32(), r.i32(), r.i32(), r.i32()
		t.Multiplier, t.Demand = r.f32(), r.i32()
		if r.err != nil {
			return r.err
		}
		e.Offers[i] = t
	}
	e.Level, e.XP = r.varint(), r.varint()
	e.ShowProgress, e.CanRestock = r.bool(), r.bool()
	return s.publish(r, e)
}
