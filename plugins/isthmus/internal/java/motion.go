package java

import (
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

type Experience struct {
	Progress     float32
	Level, Total int32
}
type Velocity struct {
	EntityID int32
	Velocity model.Vec3
}
type EntityFlags struct {
	EntityID int32
	Flags    byte
	Pose     int32
}

func init() {
	play.register((*session).experience, 106)
	play.register((*session).velocity, 2, 104)
	play.register((*session).metadata, 102)
}

func (s *session) experience(r *reader) error {
	return s.publish(r, Experience{Progress: r.f32(), Level: r.varint(), Total: r.varint()})
}

// LpVec3 stores three 15-bit fractions and a shared scale in a mixed-endian word.
func (r *reader) motion() model.Vec3 {
	first := r.u8()
	if first == 0 {
		return model.Vec3{}
	}
	word := uint64(first) | uint64(r.u8())<<8 | uint64(uint32(r.i32()))<<16
	scale := uint64(first & 3)
	if first&4 != 0 {
		scale |= uint64(uint32(r.varint())) << 2
	}
	part := func(v uint64) float64 { return (float64(min(v&32767, 32766))/16383 - 1) * float64(scale) }
	return model.Vec3{X: part(word >> 3), Y: part(word >> 18), Z: part(word >> 33)}
}
func finite(v model.Vec3) bool {
	return math.Abs(v.X) <= math.MaxFloat64 && math.Abs(v.Y) <= math.MaxFloat64 && math.Abs(v.Z) <= math.MaxFloat64
}
func (s *session) velocity(r *reader) error {
	id, v := r.varint(), r.motion()
	if err := r.done(); err != nil {
		return err
	}
	s.mu.Lock()
	entity, tracked := s.entities[id]
	before := entity.Velocity
	if id == s.entityID {
		before = s.position.Velocity
	}
	if r.id == 2 {
		v.X += before.X
		v.Y += before.Y
		v.Z += before.Z
	}
	if !finite(v) {
		s.mu.Unlock()
		return errInvalid
	}
	if id == s.entityID {
		s.position.Velocity = v
	} else if tracked {
		entity.Velocity = v
		s.entities[id] = entity
	}
	s.mu.Unlock()
	return s.emit(Velocity{EntityID: id, Velocity: v})
}

// Shared fields precede living and player-specific fields in Calcite's metadata.
func (s *session) metadata(r *reader) error {
	id := r.varint()
	if r.err != nil || len(r.b) == 0 || len(r.b) > 2<<20 || r.b[len(r.b)-1] != 255 {
		return errInvalid
	}
	raw := EntityMetadata{EntityID: id, Data: append([]byte(nil), r.b...)}
	if _, ok := s.entities[id]; s.mobs[id] || (!ok && id != s.entityID) {
		return s.emit(raw)
	}
	e := s.flags[id]
	e.EntityID = id
	changed := false
	for r.err == nil {
		field := r.u8()
		if field > 6 {
			break
		}
		kind := r.varint()
		switch field {
		case 0:
			r.check(kind == 0)
			e.Flags = r.u8()
			changed = true
		case 1:
			r.check(kind == 1)
			r.varint()
		case 2:
			r.check(kind == 6)
			if r.bool() {
				r.nbt(false)
			}
		case 3, 4, 5:
			r.check(kind == 8)
			r.bool()
		case 6:
			r.check(kind == 20)
			e.Pose = r.varint()
			changed = true
		}
	}
	if r.err != nil {
		return r.err
	}
	if !changed {
		return s.emit(raw)
	}
	if s.flags == nil {
		s.flags = make(map[int32]EntityFlags)
	}
	s.flags[id] = e
	if err := s.emit(e); err != nil {
		return err
	}
	return s.emit(raw)
}
