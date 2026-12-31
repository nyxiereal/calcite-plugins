package java

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"testing"
)

func TestStaleMove(t *testing.T) {
	s, out := testSession()
	s.dimensions = []model.Dimension{{Name: "world", Height: 16}}
	join := make(packet, 12)
	join[9] = 1
	spawn := packet{0, 5, 'w', 'o', 'r', 'l', 'd', 0, 0, 0, 0, 0, 0}
	join = append(append(join, spawn...), 0, 0)
	requireOK(t, s.handle(51, &reader{b: join}))
	requireOK(t, s.Move(0, nil, nil, true, false))
	first := (<-s.events).(Joined)
	if first.Sequence != 1 || !first.ReducedDebug {
		t.Fatal(first)
	}
	checkWrites(t, out, packet{13})
	s.sprint = true
	requireOK(t, s.handle(85, &reader{b: append(spawn, 2)}))
	requireOK(t, s.Move(first.Sequence, nil, nil, true, false))
	second := (<-s.events).(Respawn)
	if second.Sequence != 2 || !s.sprint {
		t.Fatal(second)
	}
	requireOK(t, s.handle(85, &reader{b: append(spawn, 0)}))
	third := (<-s.events).(Respawn)
	if third.Sequence != 3 || s.sprint {
		t.Fatal(third)
	}
	p := packet{1}
	p.vec(model.Vec3{X: 9})
	p = append(p, make(packet, 36)...)
	requireOK(t, s.handle(74, &reader{b: p}))
	requireOK(t, s.Move(third.Sequence, &model.Vec3{}, nil, true, false))
	got := (<-s.events).(Position)
	if got.Sequence != 4 || s.position.Pos.X != 9 {
		t.Fatal(s.position)
	}
	requireOK(t, s.MoveAndEndTick(got.Sequence, nil, nil, true, false))
	checkWrites(t, out, append(append(packet{0}, p[:25]...), make(packet, 8)...), packet{33, 1}, packet{13})
}

func TestSlowConsumer(t *testing.T) {
	s, _ := testSession()
	s.events = make(chan Event, 8192)
	for i := range 256 {
		requireOK(t, s.emit(i))
	}
	requireOK(t, s.handle(121, &reader{}))
	if s.phase != config {
		t.Fatal(s.phase)
	}
}

type failedWriter struct{ capture }

func (*failedWriter) Write([]byte) (int, error) { return 0, errInvalid }
func TestWriteFailure(t *testing.T) {
	s, _ := testSession()
	s.conn = &failedWriter{}
	if s.EndTick() != errInvalid || s.Err() != errInvalid {
		t.Fatal(s.Err())
	}
}

func TestRemoveAllAfterRestart(t *testing.T) {
	s, _ := testSession()
	s.entities[1] = PlayerMove{EntityID: 1}
	var p packet
	p.vi(maxEntities + 1)
	p = append(p, make(packet, maxEntities)...)
	expectPacket(t, s, 79, append(p, 1), EntityRemove{1})
}

func TestDenseColumn(t *testing.T) {
	const sections = 5
	p := make(packet, 9)
	p.vi(sections * 8)
	p = append(p, make(packet, sections*8)...)
	p.vi(sections*4096 + 1)
	for range sections*4096 + 1 {
		// A short list in every compound exceeds the old per-packet node quota.
		p = append(p, 0, 0, 0, 1, 10, 9, 0, 0, 1, 0, 0, 0, 15)
		p = append(p, make(packet, 16)...)
	}
	p = append(p, 0, 0, 0, 0, 0, 0)
	col, err := (&reader{b: p}).column(sections*16, 1)
	requireOK(t, err)
	if len(col.BlockEntities) != sections*4096 {
		t.Fatal(len(col.BlockEntities))
	}
}

func TestProfileTextures(t *testing.T) {
	p := packet{1, 'x', 1}
	p.str("textures")
	p.str("value")
	p = append(p, 1)
	p.str("signature")
	r := reader{b: p}
	profile := r.profile()
	requireOK(t, r.done())
	if profile.Textures != "value" || profile.TextureSignature != "signature" {
		t.Fatal(profile)
	}
}

func TestEventCharges(t *testing.T) {
	s, _ := testSession()
	requireOK(t, s.handle(125, &reader{b: packet{10, 8, 0, 4, 't', 'e', 'x', 't', 0, 1, 'X', 0, 0}}))
	if s.queuedBytes < 256+2*128 {
		t.Fatal("decoded tag storage missing from event budget")
	}
	<-s.events
	requireOK(t, s.emit(Chunk{Column: &model.Column{Sections: []model.Section{{Blocks: model.Packed(16, nil, make([]uint64, 1024))}}}}))
	if s.queuedBytes < 1024*8 {
		t.Fatal("decoded block storage missing from event budget")
	}
}

func TestLastDeathLocation(t *testing.T) {
	s, _ := testSession()
	s.dimensions = []model.Dimension{{Height: 16}}
	want := DeathLocation{"minecraft:the_nether", model.BlockPos{X: -30, Y: -7, Z: 120}}
	spawn := packet{0, 5, 'w', 'o', 'r', 'l', 'd', 0, 0, 0, 1}
	spawn.str(want.Dimension)
	spawn.blockPos(want.Pos)
	spawn = append(spawn, 0, 0)
	join := append(make(packet, 12), spawn...)
	requireOK(t, s.handle(51, &reader{b: append(join, 0, 0)}))
	if got := (<-s.events).(Joined).LastDeath; got == nil || *got != want {
		t.Fatal(got)
	}
	requireOK(t, s.handle(85, &reader{b: append(spawn, 0)}))
	if got := (<-s.events).(Respawn).LastDeath; got == nil || *got != want {
		t.Fatal(got)
	}
}

func TestForwardKeepAlive(t *testing.T) {
	s, out := testSession()
	var data packet
	data.long(-123)
	requireOK(t, s.handle(46, &reader{b: data}))
	checkWrites(t, out, append(packet{28}, data...))
	s.forwardPing = true
	expectPacket(t, s, 46, data, KeepAlive{-123})
	checkWrites(t, out)
	requireOK(t, s.KeepAlive(-123))
	checkWrites(t, out, append(packet{28}, data...))
	s.phase = config
	requireOK(t, s.handle(4, &reader{b: data}))
	checkWrites(t, out, append(packet{4}, data...))
}

func TestJukeboxRegistry(t *testing.T) {
	s, _ := testSession()
	s.phase = config
	var p packet
	p.str("minecraft:jukebox_song")
	p = append(p, 3)
	p.str("custom:missing")
	p = append(p, 0)
	p.str("custom:a")
	p = append(p, 1, 10, 8)
	p = append(p, "\x00\x0bsound_event\x00\x08custom:a\x08\x00\x0bdescription\x00\x01A\x00"...)
	p.str("custom:b")
	p = append(p, 1, 10, 10)
	p = append(p, "\x00\x0bsound_event\x08\x00\x08sound_id\x00\x08custom:b\x00\x00"...)
	requireOK(t, s.handle(7, &reader{b: p}))
	songs := s.registries.Jukebox
	if len(songs) != 3 || songs[0].Sound != "" || songs[1].Sound != "custom:a" || songs[1].Description != "A" || songs[2].Sound != "custom:b" {
		t.Fatal(songs)
	}
}
