package java

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func readFrame(in *bufio.Reader, threshold int) ([]byte, error) {
	return new(frameReader).read(in, threshold)
}

func TestFrames(t *testing.T) {
	body := bytes.Repeat([]byte{0x42}, 4096)
	for _, threshold := range []int{-1, 0, 4096, 4097} {
		buf, err := frame(body, threshold)
		requireOK(t, err)
		result, err := readFrame(bufio.NewReader(bytes.NewReader(buf)), threshold)
		requireOK(t, err)
		if !bytes.Equal(result, body) {
			t.Fatal("frame did not round-trip")
		}
	}
	compressed, err := frame(body, 1)
	requireOK(t, err)
	compressed[2]-- // Advertise too few decompressed bytes.
	for _, data := range [][]byte{{0}, {128, 128, 128, 1}, {5, 128, 128, 128, 4, 0}, compressed} {
		if _, err := readFrame(bufio.NewReader(bytes.NewReader(data)), 1); err == nil {
			t.Fatal("accepted malformed frame")
		}
	}
	for _, bad := range [][]byte{{255, 255, 255, 255, 16}, {128}, {128, 128, 128, 128, 128}} {
		r := reader{b: bad}
		r.varint()
		if r.err == nil {
			t.Fatal("accepted malformed VarInt")
		}
	}
}

func TestForwarding(t *testing.T) {
	id := model.Identity{UUID: uuid.New(), Name: ".test", Address: "::1", Properties: []model.Property{{Name: "x", Value: "unsigned"}, {Name: "textures", Value: "value", Signature: "signature"}}}
	key := uuid.NewString()
	for requested, want := range map[byte]byte{1: 1, 2: 1, 3: 1, 4: 4, 5: 4} {
		data := forward(key, id, requested)
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write(data[32:])
		if !hmac.Equal(data[:32], mac.Sum(nil)) {
			t.Fatal("incorrect forwarding signature")
		}
		r := reader{b: data[32:]}
		if r.u8() != want || r.str(45) != id.Address || r.uuid() != id.UUID {
			t.Fatal("incorrect forwarding header")
		}
		profile := r.profile()
		if profile.Name != id.Name || profile.Textures != "value" || profile.TextureSignature != "signature" || r.done() != nil {
			t.Fatal("incorrect forwarding body")
		}
	}
}

func TestPalettes(t *testing.T) {
	for _, bits := range []byte{0, 1, 4, 5, 8, 9, 16} {
		p := packet{bits}
		switch {
		case bits == 0:
			p.vi(7)
		case bits <= 8:
			p = append(p, 2, 7, 8)
		}
		for i := 0; bits > 0 && i < 4096; {
			var word uint64
			for j := 0; j < 64/int(bits) && i < 4096; j++ {
				v := i & 1
				if bits > 8 {
					v += 7
				}
				word |= uint64(v) << (j * int(bits))
				i++
			}
			p.long(int64(word))
		}

		r := reader{b: p}
		dst := r.palette(9)
		requireOK(t, r.done())
		for i := range model.SectionBlocks {
			v := dst.At(i)
			want := uint32(7)
			if bits > 0 {
				want += uint32(i & 1)
			}
			if v != want {
				t.Fatalf("%d bits, index %d: want %d, got %d", bits, i, want, v)
			}
		}
	}
	for _, bad := range [][]byte{{17}, {1, 0}, {1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 1}, {0, 2}, {16, 0}} {
		r := reader{b: bad}
		r.palette(2)
		if r.err == nil {
			t.Fatalf("accepted malformed palette %v", bad)
		}
	}
}

func TestColumn(t *testing.T) {
	var p packet
	p.long(0)
	sections := packet{0, 0, 0, 0, 0, 0, 1, 2, 0, 1}
	for i := range 64 {
		var word uint64
		if i == 0x222/64 {
			word = 1 << (0x222 % 64)
		}
		sections.long(int64(word))
	}
	p = append(p, 0)
	p.vi(int32(len(sections)))
	p = append(p, sections...)
	p = append(p, 1, 0x4f, 0xff, 0xfc, 7, 10, 0)
	p = append(p, 0, 0, 0, 0, 0, 0)
	r := reader{b: p}
	col, err := r.column(16, 2)
	requireOK(t, err)
	if len(col.BlockEntities) != 1 {
		t.Fatal("missing block entity")
	}
	be := col.BlockEntities[0]
	if be.Pos != (model.BlockPos{X: 4, Y: -4, Z: 15}) || be.Type != 7 || !bytes.Equal(be.NBT, []byte{10, 0}) {
		t.Fatal(be)
	}
	if col.Sections[0].Blocks != model.Uniform(0) || col.Sections[0].Biome(0) != 1 || col.Sections[0].Biome(1) != 0 {
		t.Fatal("wrong 4x4x4 biome sample or air storage")
	}
}

func TestComponentRenderer(t *testing.T) {
	r := reader{b: []byte{8, 0, 1, 'a'}, render: func(v any) string { return "[" + v.(string) + "]" }}
	if r.component() != "[a]" || r.loginReason(`"b"`) != "[b]" {
		t.Fatal("missing session renderer")
	}
}

func TestText(t *testing.T) {
	r := reader{b: []byte{8, 0, 8, 0xc0, 0x80, 0xed, 0xa0, 0xbd, 0xed, 0xb8, 0x80}}
	if got := r.component(); got != "\x00\U0001F600" {
		t.Fatalf("modified UTF-8: %q", got)
	}
	r = reader{b: bytes.Repeat([]byte{10, 0, 0}, 70)}
	r.take(3)
	r.tag(10, 0, true)
	if r.err == nil {
		t.Fatal("accepted excessive nesting")
	}
	if got := r.loginReason(`{"translate":"chat.type.text","with":["me",{"text":"ok"}],"extra":["!"]}`); got != "<me> ok!" {
		t.Fatal(got)
	}
}

func TestBlocks(t *testing.T) {
	p := packet(binary.BigEndian.AppendUint64(nil, math.MaxUint64))
	p.vi(1)
	p.vi(32<<12 | 1<<8 | 3<<4 | 2)
	r := reader{b: p}
	change := r.blocks(false).Changes[0]
	if change.State != 32 || change.Pos != (model.BlockPos{X: -15, Y: -14, Z: -13}) {
		t.Fatal(change)
	}
}

type capture struct {
	net.Conn
	data   bytes.Buffer
	writes int
}

func (c *capture) SetWriteDeadline(time.Time) error { return nil }

func (c *capture) Write(p []byte) (int, error) { c.writes++; return c.data.Write(p) }

func (c *capture) Close() error { return nil }

func testSession() (*session, *capture) {
	out := &capture{}
	c := &Client{conn: out, threshold: -1, events: make(chan Event, 16), done: make(chan struct{}), playing: true}
	return &session{Client: c, phase: "play", entities: make(map[int32]PlayerMove), players: make(map[uuid.UUID]PlayerInfo)}, out
}

func TestRelativeTeleport(t *testing.T) {
	s, out := testSession()
	pos := model.Vec3{X: 1, Y: 2, Z: 3}
	rot := model.Rotation{Yaw: 20, Pitch: 2}
	requireOK(t, s.Move(0, &pos, &rot, true, false))
	out.data.Reset()
	p := packet{4}
	p.vec(pos)
	p.vec(model.Vec3{})
	p.rot(rot)
	p = append(p, 0, 0, 0, 13)
	requireOK(t, s.handle(74, &reader{b: p}))
	got := (<-s.events).(Position)
	if got.Pos != (model.Vec3{X: 2, Y: 2, Z: 6}) || got.Rotation != (model.Rotation{Yaw: 40, Pitch: 2}) {
		t.Fatal(got)
	}
	ack, err := readFrame(bufio.NewReader(&out.data), -1)
	requireOK(t, err)
	r := reader{b: ack}
	if r.varint() != 0 || r.varint() != 4 || r.vec() != got.Pos || r.rot() != got.Rotation || r.done() != nil {
		t.Fatal("bad teleport confirmation")
	}
}

func TestSend(t *testing.T) {
	s, out := testSession()
	var pos model.Vec3
	var rot model.Rotation
	requireOK(t, s.Move(0, &pos, nil, true, true))
	requireOK(t, s.Move(0, &pos, &rot, false, false))
	requireOK(t, s.Move(0, nil, &rot, true, false))
	requireOK(t, s.Move(0, nil, nil, false, true))
	requireOK(t, s.Input(PlayerInput{Forward: true, Backward: true, Left: true, Right: true, Jump: true, Sneak: true, Sprint: true}))
	requireOK(t, s.Input(PlayerInput{}))
	requireOK(t, s.StopSleeping())
	requireOK(t, s.StartGliding())
	requireOK(t, s.SetFlying(true))
	requireOK(t, s.SetFlying(false))
	requireOK(t, s.EndTick())
	requireOK(t, s.PlayerLoaded())
	requireOK(t, s.Respawn())
	if s.Chat(strings.Repeat("x", 257)) == nil || s.Command("foo\nbar") == nil || s.Move(0, &model.Vec3{Y: math.NaN()}, nil, true, false) == nil {
		t.Fatal("bad input accepted")
	}
	out.writes = 0
	requireOK(t, s.MoveAndEndTick(0, &pos, &rot, true, false))
	if out.writes != 1 {
		t.Fatalf("MoveAndEndTick made %d writes, want 1", out.writes)
	}
	in := bufio.NewReader(&out.data)
	for _, expected := range []packet{{30, 3}, {31, 0}, {32, 1}, {33, 2}, {43, 127}, {42, 0, 1, 0}, {43, 0}, {42, 0, 2, 0}, {42, 0, 0, 0}, {42, 0, 6, 0}, {40, 2}, {40, 0}, {13}, {44}, {12, 0}, {31, 1}, {13}} {
		p, err := readFrame(in, -1)
		requireOK(t, err)
		if p[0] >= 30 && p[0] <= 33 {
			p = []byte{p[0], p[len(p)-1]}
		}
		if !bytes.Equal(p, expected) {
			t.Fatalf("got %v, want %v", p, expected)
		}
	}
}

func TestBackpressure(t *testing.T) {
	s, out := testSession()
	for i := range cap(s.events) {
		requireOK(t, s.emit(i))
	}
	requireOK(t, s.handle(46, &reader{b: make(packet, 8)}))
	checkWrites(t, out, append(packet{28}, make(packet, 8)...))
	if err := s.emit(-1); err != ErrEventQueueFull {
		t.Fatal(err)
	}
	<-s.events
	requireOK(t, s.emit(0))
	for len(s.events) > 0 {
		<-s.events
	}
	s.packetBytes = maxEventBytes/4 - 64
	requireOK(t, s.emit(1))
	if err := s.emit(2); err != ErrEventQueueFull {
		t.Fatal(err)
	}
	<-s.events
	requireOK(t, s.emit(3))
}

func FuzzFrame(f *testing.F) {
	for _, threshold := range []int{-1, 0, 256} {
		buf, _ := frame(packet{3, 5, 7}, threshold)
		f.Add([]byte(buf), threshold)
	}
	f.Fuzz(func(t *testing.T, b []byte, threshold int) {
		readFrame(bufio.NewReader(bytes.NewReader(b)), threshold)
	})
}

func FuzzPacket(f *testing.F) {
	for state, phase := range []phase{play, config, login} {
		for id := range packets[phase] {
			f.Add(byte(state), byte(id), []byte{0, 0, 0, 0})
		}
	}
	f.Add(byte(1), byte(7), []byte{1, 97, 0})
	f.Add(byte(2), byte(4), []byte{1, 1, 97})
	f.Fuzz(func(t *testing.T, state, id byte, b []byte) {
		s, _ := testSession()

		s.phase = []phase{play, config, login}[state%3]
		s.dimensions = []model.Dimension{{MinY: -64, Height: 384}}
		s.dimension = s.dimensions[0]
		s.registries.Biomes = []string{"minecraft:plains"}
		s.entities[0] = PlayerMove{}
		s.handle(int32(id), &reader{b: b})
	})
}

func FuzzSection(f *testing.F) {
	f.Add([]byte{0, 1})
	f.Add([]byte{1, 1, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		r := reader{b: b}
		r.palette(blockStates)
		r = reader{b: b}
		r.component()
	})
}

func TestCommonPackets(t *testing.T) {
	s, out := testSession()
	key := packet{}
	key.str("minecraft:test")
	store := append(append(packet{}, key...), 3, 7, 8, 9)
	requireOK(t, s.handle(123, &reader{b: store}))
	cookieEvent := (<-s.events).(Cookie)
	if cookieEvent.Key != "minecraft:test" {
		t.Fatal(cookieEvent)
	}
	cookieEvent.Data[0] = 1
	requireOK(t, s.handle(22, &reader{b: key}))
	requireOK(t, s.handle(46, &reader{b: []byte{1, 2, 3, 4, 5, 6, 7, 8}}))
	requireOK(t, s.handle(63, &reader{b: []byte{1, 2, 3, 4}}))
	pack := uuid.New()
	push := packet(pack[:])
	push.str("https://example.invalid/pack")
	push.str("")
	push = append(push, 1, 1, 8, 0, 3, 'm', 'o', 'd')
	requireOK(t, s.handle(83, &reader{b: push}))
	if got := <-s.events; got != (ResourcePack{ID: pack, Required: true, Prompt: "mod"}) {
		t.Fatal(got)
	}
	transfer := packet{}
	transfer.str("example.invalid")
	transfer.vi(25565)
	transfer.vi(0)
	requireOK(t, s.handle(133, &reader{b: transfer}))
	got := (<-s.events).(Transfer)
	if got.Host != "example.invalid" || got.Port != 25565 || !bytes.Equal(got.Cookies["minecraft:test"], []byte{7, 8, 9}) {
		t.Fatal(got)
	}
	requireOK(t, s.handle(121, &reader{}))
	if _, ok := (<-s.events).(Reconfiguring); !ok || s.EndTick() != ErrNotPlaying {
		t.Fatal("play continued during reconfiguration")
	}
	requireOK(t, s.handle(0, &reader{b: key}))
	requireOK(t, s.handle(15, &reader{b: packet{0}}))
	push[len(push)-8] = 0
	requireOK(t, s.handle(9, &reader{b: push}))
	if got := (<-s.events).(ResourcePack); got.Required {
		t.Fatal(got)
	}
	cookie := append(append(packet{}, key...), 1, 3, 7, 8, 9)
	in := bufio.NewReader(&out.data)
	for _, want := range []packet{
		append(packet{21}, cookie...),
		{28, 1, 2, 3, 4, 5, 6, 7, 8}, {45, 1, 2, 3, 4},
		append(append(packet{50}, pack[:]...), 3), append(append(packet{50}, pack[:]...), 4), append(append(packet{50}, pack[:]...), 0),
		{16}, {0}, append(packet{1}, cookie...), {7, 0}, append(append(packet{6}, pack[:]...), 1),
	} {
		got, err := readFrame(in, -1)
		requireOK(t, err)
		if !bytes.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestDimensionChange(t *testing.T) {
	s, _ := testSession()
	var registry packet
	registry.str("minecraft:dimension_type")
	registry.vi(1)
	registry.str("minecraft:the_nether")
	registry = append(registry, 1, 10, 3, 0, 5)
	registry = append(registry, "min_y"...)
	registry = append(registry, 0, 0, 0, 0, 3, 0, 6)
	registry = append(registry, "height"...)
	registry = append(registry, 0, 0, 1, 0, 8, 0, 6)
	registry = append(registry, "skybox"...)
	registry = append(registry, 0, 4, 'n', 'o', 'n', 'e', 0)
	requireOK(t, s.registry(&reader{b: registry}))
	s.entities[42] = PlayerMove{EntityID: 42}
	p := packet{0}
	p.str("minecraft:the_nether")
	p = append(p, 1, 0, 0, 0, 0, 32, 3)
	requireOK(t, s.handle(85, &reader{b: p}))
	got := (<-s.events).(Respawn)
	if got.Dimension.Name != "minecraft:the_nether" || got.Dimension.Skybox != "none" || got.Dimension.Height != 256 || got.GameMode != 1 || got.KeepData != 3 || len(s.entities) != 0 {
		t.Fatal(got)
	}
}

func TestBlockEntityUpdate(t *testing.T) {
	s, _ := testSession()
	prefix := packet(binary.BigEndian.AppendUint64(nil, math.MaxUint64))
	prefix.vi(1)
	data := packet{10, 8, 0, 1, 'x', 0, 1, 'a', 0}
	requireOK(t, s.handle(7, &reader{b: append(prefix, data...)}))
	e := (<-s.events).(BlockEntityUpdate).Entity
	if e.Pos != (model.BlockPos{X: -1, Y: -1, Z: -1}) || e.Type != 1 || !bytes.Equal(e.NBT, data) {
		t.Fatal(e)
	}
	oversized := append(packet{10, 7, 0, 0, 0, 32, 0, 0}, make([]byte, 2<<20)...)
	oversized = append(oversized, 0)
	for _, bad := range []packet{nil, data[:len(data)-1], oversized, append(packet{10}, bytes.Repeat([]byte{10, 0, 0}, 65)...)} {
		if err := s.handle(7, &reader{b: append(prefix, bad...)}); err == nil {
			t.Fatal("accepted malformed block entity")
		}
	}
}

func TestMotion(t *testing.T) {
	s, _ := testSession()
	requireOK(t, s.handle(106, &reader{b: []byte{63, 0, 0, 0, 3, 7}}))
	if e := <-s.events; e != (Experience{Progress: .5, Level: 3, Total: 7}) {
		t.Fatal(e)
	}
	word := uint64(1 | 32766<<3 | 16383<<18 | 16383<<33)
	data := binary.BigEndian.AppendUint32([]byte{0, byte(word), byte(word >> 8)}, uint32(word>>16))
	for i, id := range []int32{104, 2} {
		requireOK(t, s.handle(id, &reader{b: data}))
		if e := <-s.events; e != (Velocity{Velocity: model.Vec3{X: float64(i + 1)}}) {
			t.Fatal(e)
		}
	}
	var p packet
	p.vec(model.Vec3{})
	p.vec(model.Vec3{Y: 1})
	p.rot(model.Rotation{Yaw: 90})
	p = append(p, 0, 0, 1, 224)
	r := reader{b: p}
	v := r.teleport(s.position).Velocity
	if math.Abs(v.X) > 1e-6 || v.Y != 1 || v.Z != 2 {
		t.Fatal(v)
	}
	for i, data := range [][]byte{{0, 0, 0, 8, 255}, {0, 6, 20, 3, 255}} {
		requireOK(t, s.handle(102, &reader{b: data}))
		if e := <-s.events; e != (EntityFlags{Flags: 8, Pose: int32(3 * i)}) {
			t.Fatal(e)
		}
		if e := (<-s.events).(EntityMetadata); !bytes.Equal(e.Data, data[1:]) {
			t.Fatal(e)
		}
	}
}

func TestQueuedEventOwnership(t *testing.T) {
	for _, threshold := range []int{-1, 1, 1 << 20} {
		var stream bytes.Buffer
		for _, body := range []packet{
			benchmarkColumn(1), {1, 'x', 9, 8, 7}, {2, 255}, {1, 'k', 2, 3, 4},
			{1, 0, 0, 0, 1, 1, 0, 0, 1, 6}, {1, 2}, benchmarkColumn(1),
		} {
			wire, err := frame(body, threshold)
			requireOK(t, err)
			stream.Write(wire)
		}
		s, _ := testSession()
		s.dimension.Height = 384
		s.registries.Biomes = []string{"a", "b"}
		var frames frameReader
		in := bufio.NewReader(&stream)
		for _, id := range []int32{47, 25, 102, 123, 53, 77, 47} {
			raw, err := frames.read(in, threshold)
			requireOK(t, err)
			requireOK(t, s.handle(id, &reader{b: raw}))
			// Simulate the transport overwriting its buffer before the event is consumed.
			clear(raw)
		}
		first := (<-s.events).(Chunk).Column
		payload := (<-s.events).(CustomPayload)
		metadata := (<-s.events).(EntityMetadata)
		cookie := (<-s.events).(Cookie)
		colors := (<-s.events).(MapData).Colors
		recipes := (<-s.events).(RecipeUpdate)
		second := (<-s.events).(Chunk).Column
		first.Sections[0].Blocks.Set(0, 1234)
		if second.Sections[0].Blocks.At(0) != 1 || first.Sections[0].Blocks.At(1) != 1 ||
			!bytes.Equal(payload.Data, []byte{9, 8, 7}) || !bytes.Equal(metadata.Data, []byte{255}) ||
			!bytes.Equal(cookie.Data, []byte{3, 4}) || !bytes.Equal(colors, []byte{6}) || !bytes.Equal(recipes.Data, []byte{1, 2}) {
			t.Fatalf("events retained frame storage at threshold %d", threshold)
		}
	}
}

func TestChunkBatchFlow(t *testing.T) {
	s, out := testSession()
	requireOK(t, s.handle(12, &reader{b: packet{7}}))
	checkWrites(t, out, packet{11, 0x41, 0, 0, 0})
	s.manualChunkAck = true
	expectPacket(t, s, 12, packet{9}, ChunkBatch{9})
	expectPacket(t, s, 12, packet{0}, ChunkBatch{})
	checkWrites(t, out)
	for _, n := range []float32{0, -1, float32(math.NaN()), float32(math.Inf(1))} {
		if s.AckChunkBatch(n) == nil {
			t.Fatalf("invalid rate %v", n)
		}
	}
	requireOK(t, s.AckChunkBatch(1))
	requireOK(t, s.AckChunkBatch(2))
	checkWrites(t, out, packet{11, 0x3f, 0x80, 0, 0}, packet{11, 0x40, 0, 0, 0})
	requireOK(t, s.handle(121, &reader{}))
	if s.AckChunkBatch(1) != ErrNotPlaying {
		t.Fatal("acknowledged during configuration")
	}
}
