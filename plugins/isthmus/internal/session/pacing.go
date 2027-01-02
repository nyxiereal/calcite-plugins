package session

import (
	"cmp"
	"slices"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

func (t *terrain) clearPendingBlocks(cp model.ChunkPos) {
	for pos := range t.pendingBlocks {
		if pos.X>>4 == cp.X && pos.Z>>4 == cp.Z {
			delete(t.pendingBlocks, pos)
		}
	}
}

func (s *session) queueColumn(e java.Chunk) {
	t, pos := &s.terrain, e.Column.Pos
	if !t.inView(pos) {
		return
	}
	if _, queued := t.replay[pos]; !queued {
		t.replay[pos] = t.columns[pos] != nil
		t.order = t.order[:0]
	}
	t.columns[pos] = e.Column
	t.clearPendingBlocks(pos)
	if !s.ready && pos == chunkOf(s.pos.Pos) && !s.backlogged() {
		s.sendColumn(pos)
	}
}

func (s *session) unloadColumn(e java.Unload) {
	t := &s.terrain
	replaced, pending := t.replay[e.Pos]
	if t.columns[e.Pos] != nil && (!pending || replaced) && t.inView(e.Pos) {
		s.send(world.Empty(e.Pos, s.joined.Dimension))
	}
	delete(t.columns, e.Pos)
	delete(t.replay, e.Pos)
	t.clearPendingBlocks(e.Pos)
}

func (s *session) sendColumn(pos model.ChunkPos) {
	t := &s.terrain
	delete(t.replay, pos)
	s.send(s.encodeColumn(*t.columns[pos]))
	if !s.ready && pos == chunkOf(s.pos.Pos) {
		s.finishSpawn()
	}
}

// Only keep positions here. Block changes apply to the cached column until encoding.
func (t *terrain) nearest() model.ChunkPos {
	if len(t.order) == 0 {
		for pos := range t.replay {
			t.order = append(t.order, pos)
		}
		distance := func(pos model.ChunkPos) int64 {
			x, z := int64(pos.X)-int64(t.center.X), int64(pos.Z)-int64(t.center.Z)
			return x*x + z*z
		}
		slices.SortFunc(t.order, func(a, b model.ChunkPos) int { return cmp.Compare(distance(b), distance(a)) })
	}
	for {
		i := len(t.order) - 1
		pos := t.order[i]
		t.order = t.order[:i]
		if _, pending := t.replay[pos]; pending {
			return pos
		}
	}
}

func (s *session) flushPendingBlocks() {
	t := &s.terrain
	if len(t.pendingBlocks) == 0 || s.backlogged() {
		return
	}
	changes := make([]model.BlockChange, 0, min(len(t.pendingBlocks), 256))
	for pos, state := range t.pendingBlocks {
		delete(t.pendingBlocks, pos)
		cp := model.ChunkPos{X: pos.X >> 4, Z: pos.Z >> 4}
		if _, queued := t.replay[cp]; queued || t.columns[cp] == nil {
			continue
		}
		changes = append(changes, model.BlockChange{Pos: pos, State: state})
		if len(changes) >= 256 {
			break
		}
	}
	changes = s.visibleChanges(changes)
	if len(changes) == 1 {
		s.send(s.blockUpdates(changes[0])...)
	} else if len(changes) > 1 {
		s.send(world.SectionUpdates(changes, s.joined.Dimension)...)
	}
}

// Drain before spawn too. Calcite waits for the first batch acknowledgement
// before it can send another batch containing the player's ground.
func (s *session) drainTerrain() {
	t := &s.terrain
	if s.ready {
		s.flushPendingBlocks()
	}
	if len(t.replay) == 0 && t.batches == 0 {
		return
	}
	for range 8 {
		if len(t.replay) == 0 {
			break
		}
		if s.backlogged() {
			t.pressured = true
			return
		}
		s.sendColumn(t.nearest())
		if s.err != nil {
			return
		}
	}
	if t.batches == 0 {
		return
	}
	packets, n := s.bed.SendQueue()
	if rate := t.batchRate(packets, n); rate > 0 {
		s.forward(s.java.AckChunkBatch(rate))
	}
}

func (t *terrain) batchRate(packets int, n int64) float32 {
	if packets > 32 || n > 256<<10 || len(t.replay) > 8 {
		t.pressured = true
		return 0
	}
	t.batches--
	if t.pressured {
		t.pressured = false
		return 1
	}
	return 8
}
