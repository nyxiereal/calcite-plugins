package java

import (
	"math"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func init() {
	play.register((*session).enter, 51, 85)
	play.register((*session).syncPosition, 74, 75)
	play.register((*session).abilities, 66)
	play.register((*session).death, 70)
	play.register((*session).health, 107)
}

func (s *session) enter(r *reader) error {
	join := r.id == 51
	var entity, radius int32
	var reduced, immediate bool
	if join {
		entity = r.i32()
		r.bool()
		for range r.count(1024) {
			r.str(32767)
		}
		r.varint()
		radius = r.varint()
		r.varint()
		reduced = r.bool()
		immediate = !r.bool()
		r.bool()
	}
	kind := int(r.varint())
	if kind < 0 || kind >= len(s.dimensions) {
		return errInvalid
	}
	d := s.dimensions[kind]
	d.Name = r.str(32767)
	mode := r.varint()
	r.check(mode >= 0 && mode <= 3)
	r.varint()
	r.bool()
	var death *DeathLocation
	if r.bool() {
		death = &DeathLocation{Dimension: r.str(32767), Pos: r.blockPos()}
	}
	r.varint()
	r.varint()
	var keep byte
	if join {
		r.bool()
		r.bool()
	} else {
		keep = r.u8()
	}
	if err := r.done(); err != nil {
		return err
	}
	if join || d != s.dimension {
		s.entities = make(map[int32]PlayerMove)
		s.mobs = make(map[int32]bool)
		s.flags = make(map[int32]EntityFlags)
		s.weather = Weather{}
	}
	s.dimension = d
	s.mu.Lock()
	sequence := s.position.Sequence + 1
	if join || keep&2 == 0 {
		s.sprint = false
		delete(s.flags, s.entityID)
	}
	s.position.Sequence = sequence
	if join {
		s.entityID = entity
		s.players = make(map[uuid.UUID]PlayerInfo)
		s.playing = true
		s.position = Position{Sequence: sequence}
		if err := s.write(packet{13}); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	s.mu.Unlock()
	if join {
		return s.emit(Joined{LastDeath: death, ReducedDebug: reduced, ImmediateRespawn: immediate, Sequence: sequence, EntityID: entity, Dimension: d, Registries: s.registries, GameMode: mode, ViewDistance: radius})
	}
	return s.emit(Respawn{LastDeath: death, Sequence: sequence, Dimension: d, GameMode: mode, KeepData: keep})
}

func (p Position) valid() bool {
	return math.Abs(p.Pos.X) <= 3.2e7 && math.Abs(p.Pos.Z) <= 3.2e7 && math.Abs(p.Pos.Y) <= 2e7 && math.Abs(float64(p.Rotation.Pitch)) <= math.MaxFloat32 && math.Abs(float64(p.Rotation.Yaw)) <= math.MaxFloat32
}

func (r *reader) teleport(base Position) Position {
	p := Position{Pos: r.vec()}
	p.Velocity = r.vec()
	p.Rotation = r.rot()
	flags := r.i32()
	if flags&1 != 0 {
		p.Pos.X += base.Pos.X
	}
	if flags&2 != 0 {
		p.Pos.Y += base.Pos.Y
	}
	if flags&4 != 0 {
		p.Pos.Z += base.Pos.Z
	}
	if flags&8 != 0 {
		p.Rotation.Yaw += base.Rotation.Yaw
	}
	if flags&16 != 0 {
		p.Rotation.Pitch += base.Rotation.Pitch
	}
	p.Rotation.Pitch = max(-90, min(90, p.Rotation.Pitch))
	v := base.Velocity
	if flags&256 != 0 {
		ps, pc := math.Sincos((float64(base.Rotation.Pitch) - float64(p.Rotation.Pitch)) * math.Pi / 180)
		ys, yc := math.Sincos((float64(base.Rotation.Yaw) - float64(p.Rotation.Yaw)) * math.Pi / 180)
		v.Y, v.Z = v.Y*pc+v.Z*ps, v.Z*pc-v.Y*ps
		v.X, v.Z = v.X*yc+v.Z*ys, v.Z*yc-v.X*ys
	}
	if flags&32 != 0 {
		p.Velocity.X += v.X
	}
	if flags&64 != 0 {
		p.Velocity.Y += v.Y
	}
	if flags&128 != 0 {
		p.Velocity.Z += v.Z
	}
	r.check(finite(v) && finite(p.Velocity))
	return p
}

func (s *session) syncPosition(r *reader) error {
	teleport := r.id == 74
	s.mu.Lock()
	p := s.position
	var ack packet
	if teleport {
		id := r.varint()
		p = r.teleport(p)
		ack = packet{0}
		ack.vi(id)
		ack.vec(p.Pos)
		ack.rot(p.Rotation)
	} else {
		yaw := r.f32()
		if r.bool() {
			yaw += p.Rotation.Yaw
		}
		pitch := r.f32()
		if r.bool() {
			pitch += p.Rotation.Pitch
		}
		p.Rotation = model.Rotation{Yaw: yaw, Pitch: pitch}
	}
	r.check(p.valid())
	err := r.done()
	if err == nil {
		p.Sequence = s.position.Sequence + 1
		s.position = p
		if teleport {
			err = s.write(ack)
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.emit(p)
}
func (s *session) abilities(r *reader) error {
	flags := r.u8()
	return s.publish(r, Abilities{Invulnerable: flags&1 != 0, Flying: flags&2 != 0, MayFly: flags&4 != 0, InstantBuild: flags&8 != 0, FlyingSpeed: r.f32(), WalkingSpeed: r.f32()})
}

func (s *session) death(r *reader) error {
	return s.publish(r, Death{EntityID: r.varint(), Message: r.component()})
}

func (s *session) health(r *reader) error {
	return s.publish(r, Health{Health: r.f32(), Food: r.varint(), Saturation: r.f32()})
}
