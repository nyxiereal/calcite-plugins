package java

import "github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"

func init() {
	play.register((*session).blockUpdate, 9, 87)
	play.register((*session).batchStart, 13)
	play.register((*session).batchEnd, 12)
	play.register((*session).unload, 39)
	play.register((*session).gameEvent, 40)
	play.register((*session).chunk, 47)
	play.register((*session).center, 97)
	play.register((*session).radius, 98)
	play.register((*session).timeUpdate, 116)
	play.register((*session).blockEntityUpdate, 7)
}

func (s *session) blockUpdate(r *reader) error {
	return s.publish(r, r.blocks(r.id == 9))
}

func (s *session) batchStart(r *reader) error {
	return r.done()
}

func (s *session) batchEnd(r *reader) error {
	r.check(r.varint() >= 0)
	p := packet{11}
	p.float(8)
	return s.reply(r, p)
}

func (s *session) unload(r *reader) error {
	z, x := r.i32(), r.i32()
	return s.publish(r, Unload{Pos: model.ChunkPos{X: x, Z: z}})
}

func (s *session) gameEvent(r *reader) error {
	event, param := r.u8(), r.f32()
	switch event {
	case 1:
		s.weather.Raining = true
	case 2:
		s.weather.Raining = false
	case 3:
		r.check(param >= 0 && param <= 3 && param == float32(int32(param)))
		return s.publish(r, GameMode{Mode: int32(param)})
	case 4:
		return s.publish(r, Credits{})
	case 7:
		s.weather.Rain = param
	case 8:
		s.weather.Thunder = param
	default:
		return s.publish(r, GameEvent{event, param})
	}
	return s.publish(r, s.weather)
}

func (s *session) chunk(r *reader) error {
	c, err := r.column(s.dimension.Height, len(s.registries.Biomes))
	if err != nil {
		return err
	}
	return s.emit(Chunk{Column: c})
}

func (s *session) center(r *reader) error {
	return s.publish(r, ViewCenter{Pos: model.ChunkPos{X: r.varint(), Z: r.varint()}})
}

func (s *session) radius(r *reader) error {
	distance := r.varint()
	r.check(distance >= 0 && distance <= 255)
	return s.publish(r, ViewDistance{Distance: distance})
}

func (s *session) timeUpdate(r *reader) error {
	e := Time{GameTime: r.i64(), Clocks: make([]Clock, r.count(1024))}
	for i := range e.Clocks {
		id := r.varint()
		if id < 0 || int(id) >= len(s.clocks) {
			return errInvalid
		}
		e.Clocks[i] = Clock{ID: id, Name: s.clocks[id], Ticks: int64(r.variable(64)), Partial: r.f32(), Rate: r.f32()}
	}
	return s.publish(r, e)
}

func (s *session) blockEntityUpdate(r *reader) error {
	return s.publish(r, BlockEntityUpdate{Entity: r.blockEntity(r.blockPos())})
}
