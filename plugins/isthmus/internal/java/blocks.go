package java

import "github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"

type BlockAck struct{ Sequence int32 }
type BlockEvent struct {
	Pos           model.BlockPos
	Action, Param byte
	BlockID       int32
}
type BlockBreak struct {
	EntityID int32
	Pos      model.BlockPos
	Stage    int32
}

func init() {
	play.register((*session).blockAck, 5)
	play.register((*session).blockBreak, 6)
	play.register((*session).blockEvent, 8)
}
func (s *session) blockAck(r *reader) error { return s.publish(r, BlockAck{r.varint()}) }
func (s *session) blockBreak(r *reader) error {
	return s.publish(r, BlockBreak{r.varint(), r.blockPos(), int32(int8(r.u8()))})
}
func (s *session) blockEvent(r *reader) error {
	return s.publish(r, BlockEvent{r.blockPos(), r.u8(), r.u8(), r.varint()})
}
