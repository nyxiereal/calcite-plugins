package session

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/control"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

type sessionDriver struct {
	*session
	rules  bedrockRules
	moves  *rate.Limiter
	tickID uint64
}

var testDimension = model.Dimension{Name: "minecraft:overworld", MinY: -64, Height: 384, Skybox: "overworld"}

// Start at the end of the Bedrock waiting world. Java has not supplied a
// position or any terrain. All play handlers use the production dispatch path.
func driveSession(t *testing.T, client *java.Client) *sessionDriver {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	s := &session{ctx: ctx, started: true, spawned: true, java: client, locale: "en_us",
		config:   control.Settings{Unverified: true, ViewDistance: 3},
		bed:      &bedrock.Player{Identity: model.Identity{Name: ".Tester", UUID: uuid.UUID{1}}},
		handlers: make(map[reflect.Type][]func(any)), results: make(chan any, 16), input: make(chan packet.Packet, 16)}
	s.bed.ClientData.Skin = defaultSkin
	s.terrain.radius, s.terrain.requested = 3, 3
	d := &sessionDriver{session: s, rules: bedrockRules{t: t}, moves: rate.NewLimiter(rate.Inf, 0)}
	s.writePacket = d.rules.write
	for _, install := range features {
		install(s)
	}
	return d
}

func (d *sessionDriver) join() {
	d.handle(java.Joined{EntityID: 7, Sequence: 1, Dimension: testDimension, ViewDistance: 3})
}
func (d *sessionDriver) spawn() {
	d.handle(java.Position{Sequence: 1, Pos: model.Vec3{X: .5, Y: 64, Z: .5}})
	d.handle(java.Chunk{Column: &model.Column{Sections: make([]model.Section, 24)}})
	d.dispatch(tick{})
}

func (d *sessionDriver) resetWorld(t *testing.T) {
	t.Helper()
	d.handle(java.Reconfiguring{})
	i := d.inventory
	if d.err != nil || d.positioned || d.ready || len(d.waiting) != 0 || d.waitingBytes != 0 ||
		len(d.terrain.columns) != 0 || len(d.terrain.replay) != 0 || d.riding ||
		i.menu != &i.own || i.own.opened || i.closing != nil || i.creative != nil ||
		len(i.recipeIDs) != 0 || len(i.products) != 0 || len(d.rules.listed) != 0 {
		t.Fatalf("incomplete reset: ready %t, waiting %d, columns %d, menu %d, listed %d, error %v", d.ready, len(d.waiting), len(d.terrain.columns), i.menu.id, len(d.rules.listed), d.err)
	}
}

var boundaryStrings = []string{"", "Hello", "/isthmus settings", "/list", "hello\nworld", strings.Repeat("a", 4097), strings.Repeat("界", 255), strings.Repeat("𐐷", 129)}
var boundaryNumbers = []int32{0, 1, -1, math.MaxInt32, math.MinInt32, 8, 255, 37}

// Each input byte selects a typed packet. The following byte selects an
// argument so the fuzzer can reorder whole actions without rebuilding a frame.
func (d *sessionDriver) inputPacket(op, n byte) {
	k := boundaryNumbers[n&7]
	text := boundaryStrings[n&7]
	var pk packet.Packet
	switch op % 16 {
	case 0:
		d.tickID++
		f := p.NewInputFlags(packet.InputFlagCount)
		f.Set(packet.InputFlagHandledTeleport)
		pos := eyes(d.pos.Pos)
		x := []float32{0, .05, -1, math.MaxFloat32, -math.MaxFloat32, float32(math.NaN()), float32(math.Inf(1)), 90}[n&7]
		pos[0] += x
		pk = &packet.PlayerAuthInput{Tick: d.tickID, InputMode: packet.InputModeMouse, InputData: f, Position: pos, Pitch: x}
	case 1:
		pk = &packet.Text{TextType: packet.TextTypeChat, Message: text}
	case 2:
		pk = &packet.CommandRequest{CommandLine: text}
	case 3:
		pk = &packet.MobEquipment{EntityRuntimeID: self, HotBarSlot: byte(k)}
	case 4:
		pk = &packet.RequestChunkRadius{ChunkRadius: k}
	case 5:
		pk = &packet.Interact{ActionType: packet.InteractActionOpenInventory, TargetEntityRuntimeID: self}
	case 6:
		pk = &packet.ContainerClose{WindowID: byte(k)}
	case 7:
		pk = &packet.ModalFormResponse{FormID: uint32(k), ResponseData: p.Option([]byte(text))}
	case 8:
		pk = &packet.ItemStackRequest{Requests: []p.ItemStackRequest{{RequestID: k}}}
	case 9:
		pk = &packet.PlayerAction{ActionType: k, EntityRuntimeID: self, BlockPosition: p.BlockPos{k, 64, k}}
	case 10:
		pk = &packet.Respawn{EntityRuntimeID: self, State: packet.RespawnStateClientReadyToSpawn}
	case 11:
		pk = &packet.SetLocalPlayerAsInitialised{EntityRuntimeID: uint64(uint32(k))}
	case 12:
		pk = &packet.InventoryTransaction{TransactionData: &p.UseItemOnEntityTransactionData{ActionType: p.UseItemOnEntityActionAttack, TargetEntityRuntimeID: uint64(uint32(k))}}
	case 13:
		pk = &packet.MapInfoRequest{MapID: int64(k)}
	case 14:
		pk = &packet.ItemStackRequest{Requests: []p.ItemStackRequest{{RequestID: k, Actions: []p.StackRequestAction{&p.DropStackRequestAction{Count: byte(k), Source: slotRef(p.ContainerHotBar, byte(k), k)}}}}}
	case 15:
		pk = &packet.Animate{EntityRuntimeID: self, ActionType: packet.AnimateActionSwingArm}
	}
	d.receive(pk, d.moves)
}

func (d *sessionDriver) run(t *testing.T, data []byte) {
	d.join()
	for i := 0; i+1 < len(data) && i < 128; i += 2 {
		op, n := data[i]%36, data[i+1]
		k := boundaryNumbers[n&7]
		id := uuid.UUID{2, n % 8}
		eid := int32(100 + n%8)
		text := boundaryStrings[n&7]
		switch op {
		case 0:
			d.spawn()
		case 1:
			d.resetWorld(t)
			d.join()
		case 2:
			d.handle(java.Respawn{Sequence: 1, Dimension: testDimension, GameMode: int32(n % 4)})
		case 3:
			d.handle(java.ViewCenter{Pos: model.ChunkPos{X: k, Z: -k}})
		case 4:
			d.handle(java.ViewDistance{Distance: k})
		case 5:
			d.handle(java.Chat{Text: text})
		case 6:
			d.handle(java.HeldSlot{Slot: k})
		case 7:
			d.handle(java.ContainerSlot{ContainerID: 1, StateID: int32(n), Slot: int16(k)})
		case 8:
			d.handle(java.OpenScreen{ContainerID: 1, Menu: int32(n % 32), Title: text})
		case 9:
			d.handle(java.ContainerClose{ContainerID: 1})
		case 10:
			d.handle(java.Tags{})
		case 11:
			d.handle(java.PlayerInfo{UUID: id, Name: "Peer", DisplayName: text, Listed: true, Latency: k})
		case 12:
			d.handle(java.PlayerSpawn{UUID: id, EntityID: eid, Position: java.Position{Pos: model.Vec3{Y: 64}}})
		case 13:
			d.handle(java.PlayerRemove{UUID: id})
			d.handle(java.EntityRemove{EntityID: eid})
		case 14:
			d.handle(java.Blocks{Changes: []model.BlockChange{{Pos: model.BlockPos{X: k, Y: k, Z: k}, State: uint32(n)}}})
		case 15:
			d.handle(java.MapData{ID: k, Width: 1, Height: 1, Colors: []byte{n}})
		case 16:
			d.handle(java.Death{EntityID: 7, Message: text})
		case 17:
			d.handle(java.Objective{Name: "test", Title: "Test"})
			d.handle(java.DisplayObjective{Slot: 1, Name: "test"})
			d.handle(java.Score{Owner: text, Objective: "test", Value: k})
		case 18:
			d.handle(java.GameMode{Mode: int32(n % 4)})
		case 19:
			if d.ready {
				d.dispatch(tick{})
			}
		default:
			d.inputPacket(op-20, n)
		}
		if d.err != nil {
			t.Fatalf("step %d action %d argument %d: %v", i/2, op, n, d.err)
		}
		if len(d.waiting) > 4096 || d.waitingBytes > 16<<20 || len(d.terrain.columns) > 121 || d.inventory.selected < 0 || d.inventory.selected > 8 {
			t.Fatalf("session limit after action %d", op)
		}
	}
	d.resetWorld(t)
}

func TestSessionSequences(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 79))
	for range 24 {
		var seq [96]byte
		for i := range seq {
			seq[i] = byte(r.Uint32())
		}
		seq[0] = 0
		driveSession(t, new(java.Client)).run(t, seq[:])
	}
}

func FuzzSessionEvents(f *testing.F) {
	f.Add([]byte{20, 5, 11, 1, 0, 0, 12, 1, 25, 0, 10, 1, 19, 0, 26, 0, 19, 1, 1, 0, 0, 0})
	f.Add([]byte{8, 2, 7, 3, 14, 4, 0, 1, 2, 0, 20, 6, 9, 0, 0, 0, 13, 1})
	f.Fuzz(func(t *testing.T, data []byte) { driveSession(t, new(java.Client)).run(t, data) })
}

func FuzzBedrockInputs(f *testing.F) {
	f.Add([]byte{0, 0, 0, 5, 0, 6, 1, 7, 2, 3, 5, 1, 6, 6})
	f.Fuzz(func(t *testing.T, data []byte) {
		d := driveSession(t, new(java.Client))
		d.join()
		d.spawn()
		for i := 0; i+1 < len(data) && i < 128; i += 2 {
			d.inputPacket(data[i], data[i+1])
			if d.err != nil {
				t.Fatalf("input %d: %v", i/2, d.err)
			}
		}
		d.resetWorld(t)
	})
}

func TestSessionLimits(t *testing.T) {
	d := driveSession(t, new(java.Client))
	for i := range cap(d.results) {
		if !d.post(i) {
			t.Fatal("dropped result before capacity")
		}
	}
	if d.post(17) {
		t.Fatal("unbounded result queue")
	}
	d.join()
	d.spawn()
	for x := -7; x <= 7; x++ {
		for z := -7; z <= 7; z++ {
			d.handle(java.Chunk{Column: &model.Column{Pos: model.ChunkPos{X: int32(x), Z: int32(z)}}})
		}
	}
	if len(d.terrain.columns) != 121 {
		t.Fatal(len(d.terrain.columns))
	}
	d.handle(java.ViewCenter{Pos: model.ChunkPos{X: 20}})
	if len(d.terrain.columns) != 0 {
		t.Fatal("kept unloaded terrain")
	}
	d.resetWorld(t)
}

// The busy-form retry must be able to exit even if the session is gone
// and its result queue has no room left.
func TestSessionTimerShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := driveSession(t, new(java.Client))
		ctx, cancel := context.WithCancel(d.ctx)
		d.ctx = ctx
		d.join()
		d.spawn()
		d.receive(&packet.CommandRequest{CommandLine: "/isthmus settings"}, d.moves)
		busy := func() {
			if d.rules.formID == 0 {
				t.Fatal("form was not sent")
			}
			d.receive(&packet.ModalFormResponse{FormID: d.rules.formID, CancelReason: p.Option(byte(packet.ModalFormCancelReasonUserBusy))}, d.moves)
		}
		busy()
		select {
		case result := <-d.results:
			d.dispatch(result)
		case <-time.After(time.Second):
			t.Fatal("missing form retry")
		}
		busy()
		for d.post(0) {
		}
		cancel()
		time.Sleep(time.Second)
		synctest.Wait()
	})
}

func TestSessionCacheBounds(t *testing.T) {
	d := driveSession(t, new(java.Client))
	leave := d.joinSkins()
	m := mapCache{session: d.session, images: make(map[int32]*mapImage)}
	for id := range int32(mapCacheSize + 10) {
		m.get(id)
	}
	if len(m.images) != mapCacheSize {
		t.Fatalf("map images %d", len(m.images))
	}
	b := newScoreboard(d.language)
	for i := range maxTeams + 1 {
		name := strconv.Itoa(i)
		b.objective(java.Objective{Name: name})
		b.team(java.Team{Name: name})
	}
	for i := range maxScores + 1 {
		b.score(java.Score{Owner: strconv.Itoa(i), Objective: "0"})
	}
	if len(b.objectives) != 128 || len(b.teams) != maxTeams || len(b.scores) != maxScores {
		t.Fatalf("scoreboard retained %d objectives, %d teams, %d rows", len(b.objectives), len(b.teams), len(b.scores))
	}
	leave()
	localSkins.Lock()
	_, online := localSkins.online[d.session]
	localSkins.Unlock()
	if online {
		t.Fatal("skin cache kept the session")
	}
}

func TestIndependentSessions(t *testing.T) {
	a, b := driveSession(t, new(java.Client)), driveSession(t, new(java.Client))
	a.join()
	a.spawn()
	b.join()
	b.spawn()
	a.inputPacket(5, 0)
	if !a.rules.screen || b.rules.screen {
		t.Fatal("inventory state shared across sessions")
	}
	a.handle(java.Tags{})
	a.dispatch(tick{})
	a.resetWorld(t)
	if a.rules.screen || !b.ready {
		t.Fatal("reset crossed sessions or kept the window open")
	}
	a.join()
	failed := errors.New("test connection closed")
	a.writePacket = func(pk packet.Packet) error { a.rules.check(pk); return failed }
	a.handle(java.Position{Sequence: 1})
	b.inputPacket(5, 0)
	if a.err != failed || b.err != nil || !b.rules.screen {
		t.Fatal("failure crossed sessions")
	}
}
