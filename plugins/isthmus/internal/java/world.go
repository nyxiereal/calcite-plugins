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

// ChunkBatch follows the last chunk of a batch when ManualChunkAck is set.
type ChunkBatch struct{ Size int32 }

func (s *session) batchEnd(r *reader) error {
	size := r.varint()
	r.check(size >= 0)
	if s.manualChunkAck {
		return s.publish(r, ChunkBatch{size})
	}
	if err := r.done(); err != nil {
		return err
	}
	return s.AckChunkBatch(8)
}

// AckChunkBatch releases one batch and asks Calcite for the next delivery rate.
func (c *Client) AckChunkBatch(chunksPerTick float32) error {
	if !(chunksPerTick >= 0.01 && chunksPerTick <= 64) {
		return errInvalid
	}
	p := packet{11}
	p.float(chunksPerTick)
	return c.send(p)
}

func (s *session) unload(r *reader) error {
	z, x := r.i32(), r.i32()
	return s.publish(r, Unload{Pos: model.ChunkPos{X: x, Z: z}})
}

func (s *session) gameEvent(r *reader) error {
	event, param := r.u8(), r.f32()
	switch event {
	// Vanilla starts a rain gradient at zero and a clearing gradient at full strength.
	case 1:
		s.weather.Rain = 0
	case 2:
		s.weather.Rain = 1
	case 3:
		r.check(param >= 0 && param <= 3 && param == float32(int32(param)))
		return s.publish(r, GameMode{Mode: int32(param)})
	case 4:
		return s.publish(r, Credits{})
	case 7:
		s.weather.Rain = min(1, max(0, param))
	case 8:
		s.weather.Thunder = min(1, max(0, param))
	default:
		return s.publish(r, GameEvent{event, param})
	}
	s.weather.Raining = s.weather.Rain > 0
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
