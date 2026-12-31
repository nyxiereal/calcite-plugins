package java

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

type Equipment struct {
	EntityID int32
	Slots    []EquipmentSlot
}
type EquipmentSlot struct {
	Slot  byte
	Stack items.Stack
}
type Attributes struct {
	EntityID   int32
	Attributes []Attribute
}
type Attribute struct {
	ID        int32
	Base      float64
	Modifiers []Modifier
}
type Modifier struct {
	ID        string
	Amount    float64
	Operation int32
}
type MobEffect struct {
	EntityID, Effect, Amplifier, Duration int32
	Flags                                 byte
	Remove                                bool
}
type Passengers struct {
	Vehicle    int32
	Passengers []int32
}
type Leash struct{ EntityID, Holder int32 }
type Animation struct {
	EntityID int32
	Action   byte
}
type SwingAnimation struct{ EntityID, Hand, Kind, Duration int32 }
type EntityEvent struct {
	EntityID int32
	Event    byte
}
type Damage struct {
	EntityID, SourceType, Cause, Direct int32
	Source                              *model.Vec3
}
type Hurt struct {
	EntityID int32
	Yaw      float32
}
type Pickup struct{ ItemID, CollectorID, Amount int32 }
type ProjectilePower struct {
	EntityID int32
	Power    float64
}
type VehicleMove struct {
	Pos      model.Vec3
	Rotation model.Rotation
}
type MinecartMove struct {
	EntityID int32
	Steps    []MinecartStep
}
type MinecartStep struct {
	Position
	Weight float32
}

func init() {
	play.register((*session).equipment, 105)
	play.register((*session).attributes, 135)
	play.register((*session).effect, 80, 136)
	play.register((*session).passengers, 110)
	play.register((*session).leash, 103)
	play.register((*session).animation, 3)
	play.register((*session).swing, 124)
	play.register((*session).entityEvent, 35)
	play.register((*session).damage, 26)
	play.register((*session).hurt, 44)
	play.register((*session).pickup, 128)
	play.register((*session).projectilePower, 139)
	play.register((*session).vehicle, 59)
	play.register((*session).minecart, 57)
}

func (r *reader) stack() items.Stack { return r.item(items.Decode) }

func (r *reader) item(decode func([]byte) (items.Stack, int, error)) items.Stack {
	if r.err != nil {
		return items.Stack{}
	}
	stack, n, err := decode(r.b)
	r.check(err == nil && n > 0)
	r.take(n)
	return stack
}

func (r *reader) ints(limit int) []int32 {
	vals := make([]int32, r.count(limit))
	for i := range vals {
		vals[i] = r.varint()
	}
	return vals
}

func (s *session) equipment(r *reader) error {
	e := Equipment{EntityID: r.varint()}
	for {
		slot := r.u8()
		if r.err != nil || len(e.Slots) >= 16 {
			return errInvalid
		}
		e.Slots = append(e.Slots, EquipmentSlot{Slot: slot & 127, Stack: r.stack()})
		if slot < 128 {
			break
		}
	}
	return s.publish(r, e)
}

func (s *session) attributes(r *reader) error {
	e := Attributes{EntityID: r.varint(), Attributes: make([]Attribute, r.count(1024))}
	budget := 16384
	for i := range e.Attributes {
		a := Attribute{ID: r.varint(), Base: r.f64(), Modifiers: make([]Modifier, r.count(budget))}
		budget -= len(a.Modifiers)
		for j := range a.Modifiers {
			m := Modifier{ID: r.str(32767), Amount: r.f64(), Operation: r.varint()}
			r.check(m.Operation >= 0 && m.Operation <= 2)
			a.Modifiers[j] = m
		}
		e.Attributes[i] = a
	}
	return s.publish(r, e)
}

func (s *session) effect(r *reader) error {
	e := MobEffect{EntityID: r.varint(), Effect: r.varint(), Remove: r.id == 80}
	if !e.Remove {
		e.Amplifier = r.varint()
		e.Duration = r.varint()
		e.Flags = r.u8()
	}
	return s.publish(r, e)
}

func (s *session) passengers(r *reader) error {
	return s.publish(r, Passengers{r.varint(), r.ints(4096)})
}

func (s *session) leash(r *reader) error { return s.publish(r, Leash{r.i32(), r.i32()}) }

func (s *session) animation(r *reader) error { return s.publish(r, Animation{r.varint(), r.u8()}) }

func (s *session) swing(r *reader) error {
	return s.publish(r, SwingAnimation{r.varint(), r.varint(), r.varint(), r.varint()})
}

func (s *session) entityEvent(r *reader) error { return s.publish(r, EntityEvent{r.i32(), r.u8()}) }

func (s *session) damage(r *reader) error {
	e := Damage{EntityID: r.varint(), SourceType: r.varint(), Cause: r.varint() - 1, Direct: r.varint() - 1}
	if r.bool() {
		p := r.vec()
		e.Source = &p
	}
	return s.publish(r, e)
}

func (s *session) hurt(r *reader) error { return s.publish(r, Hurt{r.varint(), r.f32()}) }

func (s *session) pickup(r *reader) error {
	return s.publish(r, Pickup{r.varint(), r.varint(), r.varint()})
}

func (s *session) projectilePower(r *reader) error {
	return s.publish(r, ProjectilePower{r.varint(), r.f64()})
}

func (s *session) vehicle(r *reader) error { return s.publish(r, VehicleMove{r.vec(), r.rot()}) }

func (s *session) minecart(r *reader) error {
	e := MinecartMove{EntityID: r.varint(), Steps: make([]MinecartStep, r.count(1024))}
	for i := range e.Steps {
		p := Position{Pos: r.vec(), Velocity: r.vec(), Rotation: model.Rotation{Yaw: r.angle(), Pitch: r.angle()}}
		r.check(p.valid())
		e.Steps[i] = MinecartStep{Position: p, Weight: r.f32()}
	}
	if err := r.done(); err != nil {
		return err
	}
	if entity, ok := s.entities[e.EntityID]; ok && len(e.Steps) > 0 {
		entity.Position = e.Steps[len(e.Steps)-1].Position
		s.entities[e.EntityID] = entity
	}
	return s.emit(e)
}
