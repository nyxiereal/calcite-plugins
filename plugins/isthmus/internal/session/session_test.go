package session

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

func TestTransferDestination(t *testing.T) {
	for _, test := range []struct {
		addr, host string
		port       int32
		ok         bool
	}{
		{"127.0.0.1:25565", "127.0.0.1", 25565, true},
		{"[::1]:25565", "0:0:0:0:0:0:0:1", 25565, true},
		{"127.0.0.1:25565", "localhost", 25565, false},
		{"127.0.0.1:25565", "127.0.0.1", 25566, false},
		{"127.0.0.1:25565", "example.invalid", 25565, false},
	} {
		if sameServer(test.addr, java.Transfer{Host: test.host, Port: test.port}) != test.ok {
			t.Fatal(test)
		}
	}
}

func TestReconnectPhases(t *testing.T) {
	for _, phase := range []string{"configuration", "login", "play"} {
		s := &session{}
		e := java.Disconnect{Phase: phase, Reason: "The server is restarting. Join again in a moment."}
		s.handle(e)
		if phase == "play" {
			if s.err == nil || s.reason != e.Reason || !s.backend.retryAt.IsZero() {
				t.Fatal("play kick retried")
			}
			continue
		}
		until := s.backend.until
		if s.err != nil || time.Until(until) < 59*time.Second || s.backend.backoff != 250*time.Millisecond {
			t.Fatal("wrong first retry")
		}
		for range 10 {
			s.handle(e)
		}
		if s.backend.backoff != 4*time.Second || s.backend.until != until || s.connectTick(until.Add(time.Second)) || s.reason != e.Reason {
			t.Fatal("retry budget or reason changed")
		}
	}
}

func TestEarlyEvents(t *testing.T) {
	s := &session{handlers: make(map[reflect.Type][]func(any))}
	seen := false
	on(s, func(java.Dialog) { seen = true })
	s.handle(java.Dialog{Config: true})
	if !seen {
		t.Fatal("configuration dialog queued behind position")
	}
	on(s, func(java.Chat) { t.Fatal("dispatched before position") })
	for range 4096 {
		s.handle(java.Chat{})
	}
	if s.err != nil {
		t.Fatal(s.err)
	}
	s.handle(java.Chat{})
	if s.err == nil {
		t.Fatal("accepted oversized queue")
	}
	s.err = nil
	s.reset(false)
	if len(s.waiting) != 0 || s.waitingBytes != 0 {
		t.Fatal("queue survived reset")
	}
	on(s, func(java.Chunk) {})
	// Include the decoded section blocks in the budget even when pointers share storage.
	sections := make([]model.Section, 32)
	for i := range sections {
		sections[i].Blocks = model.Packed(16, nil, make([]uint64, 1024))
	}
	e := java.Chunk{Column: &model.Column{Sections: sections}}
	for range 64 {
		s.handle(e)
	}
	if s.err == nil {
		t.Fatal("accepted more than 16 MiB of early terrain")
	}
}

func checkedPosition(m *movement, p *packet.PlayerAuthInput) (java.Position, bool) {
	target, ok := m.position(p)
	if ok {
		ok = m.confirmTeleport(p, &target)
	}
	return target, ok
}

func TestMovementSequence(t *testing.T) {
	s := &session{pos: java.Position{Sequence: 5, Pos: model.Vec3{X: 1, Y: 1}}}
	m := movement{session: s, teleport: true}
	pk := &packet.PlayerAuthInput{Tick: 1, InputMode: packet.InputModeMouse, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	pk.Position = eyes(s.pos.Pos)
	pk.Position[0] += .15
	if _, ok := checkedPosition(&m, pk); ok || !m.teleport {
		t.Fatal("stale movement acknowledged a teleport")
	}
	pk.Tick++
	pk.InputData.Set(packet.InputFlagHandledTeleport)
	s.pos.Pos.X += 8
	s.pos.Sequence++
	if _, ok := checkedPosition(&m, pk); ok || !m.teleport {
		t.Fatal("accepted the previous teleport acknowledgement")
	}
	pk.Tick++
	pk.Position[0] += 8
	if target, ok := checkedPosition(&m, pk); !ok || target.Sequence != 6 || m.teleport {
		t.Fatal("missing movement sequence")
	}
	if _, ok := checkedPosition(&m, pk); ok {
		t.Fatal("duplicate tick")
	}
	pk.Tick++
	pk.Position[1] = float32(math.NaN())
	if _, ok := checkedPosition(&m, pk); ok {
		t.Fatal("nonfinite position")
	}
}

func TestMovingBorder(t *testing.T) {
	m := movement{}
	m.updateBorder(java.Border{Action: "initialize", Size: 100})
	m.updateBorder(java.Border{Action: "lerp", OldSize: 100, Size: 20, Millis: 10000})
	m.updateBorder(java.Border{Action: "center", X: 11, Z: 17})
	b := m.bounds(m.borderStart.Add(5 * time.Second))
	if b.MinX != -19 || b.MaxX != 41 || b.MinZ != -13 || b.MaxZ != 47 {
		t.Fatal(b)
	}
	if m.bounds(m.borderStart.Add(11*time.Second)).MaxX != 21 {
		t.Fatal("border missed its target")
	}
}

func TestAttackPermissions(t *testing.T) {
	mask := uint32(protocol.AbilityAttackPlayers | protocol.AbilityAttackMobs)
	for mode := range int32(4) {
		flags := abilities(1, java.Abilities{}, mode).Layers[0].Values
		if mode == 3 && flags&mask != 0 || mode != 3 && flags&mask != mask {
			t.Fatalf("mode %d flags %x", mode, flags)
		}
	}
}

func TestReceiveWhileLoadingAndPlaying(t *testing.T) {
	s := &session{handlers: make(map[reflect.Type][]func(any))}
	moves := rate.NewLimiter(0, 1)
	var forms, initialized, chats, inputs int
	on(s, func(*packet.ModalFormResponse) { forms++ })
	on(s, func(*packet.SetLocalPlayerAsInitialised) { initialized++ })
	on(s, func(*packet.Text) { chats++ })
	on(s, func(rawInput) { inputs++ })
	for _, ready := range []bool{false, true} {
		s.ready = ready
		s.receive(&packet.ModalFormResponse{}, moves)
		s.receive(&packet.SetLocalPlayerAsInitialised{}, moves)
		s.receive(&packet.Text{}, moves)
		s.receive(&packet.PlayerAuthInput{}, moves)
		s.receive(&packet.PlayerAuthInput{}, moves)
		if !ready && (chats != 0 || inputs != 0) {
			t.Fatal("play packets reached handlers before spawn")
		}
	}
	if forms != 2 || initialized != 2 || chats != 1 || inputs != 1 {
		t.Fatalf("forms %d, initialized %d, chats %d, inputs %d", forms, initialized, chats, inputs)
	}
}

func TestSendStopsAtWriteError(t *testing.T) {
	failure := errors.New("write failed")
	var writes int
	rules := bedrockRules{t: t}
	s := &session{writePacket: func(pk packet.Packet) error { rules.check(pk); writes++; return failure }}
	s.send(&packet.Text{Message: "ok"}, &packet.Text{Message: "ok"})
	s.send(&packet.Text{Message: "ok"})
	if writes != 1 || s.err != failure {
		t.Fatalf("writes %d, error %v", writes, s.err)
	}
}
