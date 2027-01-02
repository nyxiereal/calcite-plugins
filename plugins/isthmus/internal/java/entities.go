package java

import (
	"github.com/google/uuid"
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func init() {
	play.register((*session).spawn, 1)
	play.register((*session).playerList, 71, 72, 79)
	play.register((*session).moveEntity, 36, 55, 56, 58, 86, 129)
}

const maxPlayers = 4096
const maxEntities = 65536

// EntitySpawn and EntityMove describe non-player entities. Players retain
// PlayerSpawn and PlayerMove. EntityRemove applies to both.
type EntitySpawn struct {
	EntityID, Type, Data int32
	UUID                 uuid.UUID
	Position
	HeadYaw float32
}
type EntityMove PlayerMove
type EntityMetadata struct {
	EntityID int32
	Data     []byte
}

func (s *session) playerList(r *reader) error {
	id := r.id
	var mask byte
	if id == 72 {
		mask = r.u8()
	}
	limit := maxPlayers
	if id == 79 {
		limit = len(r.b)
	}
	n := r.count(limit)
	for range n {
		var e Event
		switch id {
		case 79:
			entity := r.varint()
			if _, ok := s.entities[entity]; ok {
				delete(s.entities, entity)
				delete(s.mobs, entity)
				delete(s.flags, entity)
				e = EntityRemove{EntityID: entity}
			}
		case 71:
			uid := r.uuid()
			delete(s.players, uid)
			e = PlayerRemove{UUID: uid}
		case 72:
			uid := r.uuid()
			p, known := s.players[uid]
			p.UUID = uid
			if mask&1 != 0 {
				profile := r.profile()
				p.Name, p.Textures, p.TextureSignature = profile.Name, profile.Textures, profile.TextureSignature
			}
			if mask&2 != 0 && r.bool() {
				r.take(24)
				r.blob(4096)
				r.blob(4096)
			}
			if mask&4 != 0 {
				p.GameMode = r.varint()
				r.check(p.GameMode >= 0 && p.GameMode <= 3)
			}
			if mask&8 != 0 {
				p.Listed = r.bool()
			}
			if mask&16 != 0 {
				p.Latency = r.varint()
			}
			if mask&32 != 0 {
				p.DisplayName = ""
				if r.bool() {
					p.DisplayName = r.component()
					r.check(len(p.DisplayName) <= 4096)
				}
			}
			if mask&64 != 0 {
				p.ListOrder = r.varint()
			}
			if mask&128 != 0 {
				p.ShowHat = r.bool()
			}
			if !known && mask&1 == 0 {
				continue
			}
			if s.players == nil || !known && len(s.players) >= maxPlayers {
				return errInvalid
			}
			s.players[uid] = p
			e = p
		}
		if r.err != nil {
			return r.err
		}
		if e != nil {
			if err := s.emit(e); err != nil {
				return err
			}
		}
	}
	return r.done()
}

func (r *reader) angle() float32 { return float32(int8(r.u8())) * (360.0 / 256) }

func (s *session) spawn(r *reader) error {
	entity, uid := r.varint(), r.uuid()
	// minecraft:player in the 26.4.1 entity_type registry.
	kind := r.varint()
	r.check(kind >= 0)
	p := Position{Pos: r.vec()}
	p.Velocity = r.motion()
	p.Rotation.Pitch = r.angle()
	p.Rotation.Yaw = r.angle()
	head := r.angle()
	data := r.varint()
	r.check(p.valid())
	if err := r.done(); err != nil {
		return err
	}
	if s.entities == nil || len(s.entities) >= maxEntities {
		return errInvalid
	}
	s.entities[entity] = PlayerMove{EntityID: entity, Position: p, HeadYaw: head}
	delete(s.flags, entity)
	if kind != 161 {
		if s.mobs == nil {
			s.mobs = make(map[int32]bool)
		}
		s.mobs[entity] = true
		return s.emit(EntitySpawn{EntityID: entity, UUID: uid, Type: kind, Data: data, Position: p, HeadYaw: head})
	}
	delete(s.mobs, entity)
	return s.emit(PlayerSpawn{EntityID: entity, UUID: uid, Position: p, HeadYaw: head})
}

func step(v float64, d int16) float64 {
	if d == 0 {
		return v
	}
	return (math.Floor(v*4096+0.5) + float64(d)) / 4096
}

func (s *session) moveEntity(r *reader) error {
	id := r.id
	entity := r.varint()
	p, ok := s.entities[entity]
	if !ok {
		return r.err
	}
	p.Teleport, p.Forced = false, false
	switch id {
	case 36:
		switch r.varint() {
		case 0:
			p.Pos = r.vec()
		case 1:
			n := r.count(1024)
			r.check(n > 0)
			for range n {
				p.Pos = r.vec()
				r.varint()
			}
			r.bool()
		default:
			return errInvalid
		}
		p.Rotation = r.rot()
		p.HeadYaw = r.f32()
		p.OnGround = r.bool()
		p.Teleport = true
	case 55, 56:
		flags := r.varint()
		if flags < 0 || flags>>1 > 1024 {
			return errInvalid
		}
		p.OnGround = flags&1 != 0
		count := flags >> 1
		if count > 0 {
			r.bool()
		}
		for range max(count, 1) {
			if count > 0 {
				r.varint()
			}
			p.Pos.X = step(p.Pos.X, int16(r.u16()))
			p.Pos.Y = step(p.Pos.Y, int16(r.u16()))
			p.Pos.Z = step(p.Pos.Z, int16(r.u16()))
		}
		if id == 56 {
			p.Rotation = model.Rotation{Yaw: r.angle(), Pitch: r.angle()}
		}
	case 58:
		p.OnGround = r.bool()
		p.Rotation = model.Rotation{Yaw: r.angle(), Pitch: r.angle()}
	case 86:
		p.HeadYaw = r.angle()
	case 129:
		p.Position = r.teleport(p.Position)
		p.OnGround = r.bool()
		p.Teleport, p.Forced = true, true
	}
	r.check(p.valid())
	if err := r.done(); err != nil {
		return err
	}
	s.entities[entity] = p
	if s.mobs[entity] {
		return s.emit(EntityMove(p))
	}
	return s.emit(p)
}
