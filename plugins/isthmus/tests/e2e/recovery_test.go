package e2e

import (
	"context"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type bot struct {
	*minecraft.Conn
	name string
	t    *testing.T
}

func join(t *testing.T, name string) *bot {
	t.Helper()
	c, err := dial(t, name)
	check(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return &bot{c, name, t}
}

func (b *bot) write(p packet.Packet) {
	b.t.Helper()
	check(b.t, b.WritePacket(p))
	check(b.t, b.Flush())
}

func until[T packet.Packet](b *bot, accept func(T) bool) T {
	b.t.Helper()
	check(b.t, b.SetReadDeadline(time.Now().Add(15*time.Second)))
	defer b.SetReadDeadline(time.Time{})
	var last packet.Packet
	for {
		p, err := b.ReadPacket()
		if err != nil {
			b.t.Fatalf("%s waiting for %T after %T: %v", b.name, *new(T), last, err)
		}
		if v, ok := p.(T); ok && accept(v) {
			return v
		}
		last = p
	}
}

func (b *bot) text(want string) {
	b.t.Helper()
	until(b, func(p *packet.Text) bool { return strings.Contains(p.Message, want) })
}

func (b *bot) see(name string) uint64 {
	b.t.Helper()
	return until(b, func(p *packet.AddPlayer) bool { return p.Username == name }).EntityRuntimeID
}

func input(pos mgl32.Vec3, tick uint64) *packet.PlayerAuthInput {
	flags := protocol.NewInputFlags(packet.InputFlagCount)
	flags.Set(packet.InputFlagVerticalCollision)
	return &packet.PlayerAuthInput{Position: pos, Tick: tick, InputMode: packet.InputModeMouse, InputData: flags}
}

type observer struct {
	*java.Client
	events chan java.Event
}

func observe(s *server) *observer {
	t := s.t
	id := model.Identity{Verified: true, Name: "Observer", UUID: uuid.New(), Address: "127.0.0.1"}
	c, err := java.Dial(t.Context(), java.Options{Address: "127.0.0.1:27500", Secret: s.secret, Identity: id, ViewDistance: 3})
	check(t, err)
	t.Cleanup(func() { _ = c.Close() })
	o := &observer{c, make(chan java.Event, 2048)}
	go func() {
		defer close(o.events)
		loaded := false
		for e := range c.Events() {
			switch e.(type) {
			case java.Joined, java.Respawn:
				loaded = false
			case java.Chunk:
				if !loaded {
					_ = c.PlayerLoaded()
					loaded = true
				}
				continue
			case java.PlayerMove, java.Position, java.Chat, java.Reconfiguring, java.PlayerSpawn, java.Disconnect, java.EntityFlags:
			default:
				continue
			}
			select {
			case o.events <- e:
			case <-t.Context().Done():
				return
			}
		}
	}()
	return o
}

func event[T any](t *testing.T, o *observer, accept func(T) bool) T {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("Java waiting for %T", *new(T))
		case e, ok := <-o.events:
			if !ok {
				t.Fatalf("Java observer closed: %v", o.Err())
			}
			if v, ok := e.(T); ok && accept(v) {
				return v
			}
		}
	}
}

func (s *server) restart() int {
	s.t.Helper()
	s.command("restart")
	line := s.wait(") is running")
	m := regexp.MustCompile(`The new process \(([0-9]+)\) is running`).FindStringSubmatch(line)
	if len(m) != 2 {
		s.t.Fatalf("unexpected restart line %s", line)
	}
	pid, err := strconv.Atoi(m[1])
	check(s.t, err)
	s.t.Log("hot handoff to child", pid)
	return pid
}

func (s *server) crash(pid int) {
	cwd, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
	check(s.t, err)
	own, err := os.Stat(s.dir)
	check(s.t, err)
	if pid <= 1 || pid == s.proc.Process.Pid || !os.SameFile(cwd, own) {
		s.t.Fatal("wrong child")
	}
	check(s.t, syscall.Kill(pid, syscall.SIGKILL))
	s.t.Log("killed child", pid)
}

func TestRecovery(t *testing.T) {
	s := start(t)
	before := s.sample()
	a := join(t, "IsthmusOne")
	b := join(t, "IsthmusTwo")
	bID := a.see(".IsthmusTwo")
	aID := b.see(".IsthmusOne")
	o := observe(s)
	jID := a.see("Observer")
	b.see("Observer")
	initial := event(t, o, func(java.Position) bool { return true })
	one := event(t, o, func(e java.PlayerSpawn) bool { return e.UUID != uuid.Nil })
	event(t, o, func(e java.PlayerSpawn) bool { return e.UUID != uuid.Nil && e.UUID != one.UUID })
	t.Log("players visible on both protocols", aID, bID, jID, one.EntityID)
	check(t, o.Chat("hello from java"))
	a.text("hello from java")
	b.text("hello from java")
	say := func(text string) {
		t.Helper()
		a.write(&packet.Text{TextType: packet.TextTypeChat, Message: text})
		b.text(text)
		event(t, o, func(e java.Chat) bool { return strings.Contains(e.Text, text) })
		t.Log("chat", text)
	}
	say("before handoff")
	initial.Pos.X += 0.25
	check(t, o.MoveAndEndTick(initial.Sequence, &initial.Pos, nil, true, false))
	until(a, func(p *packet.MovePlayer) bool {
		return p.EntityRuntimeID == jID && math.Abs(float64(p.Position[0])-initial.Pos.X) < 0.01
	})
	pos := a.GameData().PlayerPosition
	pos[0] += 0.25
	sneak := input(a.GameData().PlayerPosition, 1)
	sneak.InputData.Set(packet.InputFlagStartSneaking)
	a.write(sneak)
	until(b, func(p *packet.SetActorData) bool {
		return p.EntityRuntimeID == aID && p.EntityMetadata.Flag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagSneaking)
	})
	event(t, o, func(e java.EntityFlags) bool { return e.Flags&2 != 0 || e.Pose == 5 })
	first := input(pos, 2)
	first.InputData.Set(packet.InputFlagStopSneaking)
	a.write(first)
	until(b, func(p *packet.MovePlayer) bool { return p.EntityRuntimeID == aID && p.Position[0] == pos[0] })
	event(t, o, func(e java.PlayerMove) bool { return math.Abs(e.Pos.X-float64(pos[0])) < 0.01 })
	t.Log("movement visible on both protocols")
	// Keep sending input throughout both freeze windows.
	ctx, end := context.WithCancel(t.Context())
	defer end()
	sent := make(chan int, 1)
	go func() {
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for i := 3; ; i++ {
			select {
			case <-ctx.Done():
				sent <- i - 3
				return
			case <-tick.C:
				if a.WritePacket(input(pos, uint64(i))) != nil {
					sent <- -1
					return
				}
			}
		}
	}()
	s.restart()
	say("after first handoff")
	pid := s.restart()
	say("after second handoff")
	end()
	n := <-sent
	if n < 100 {
		t.Fatalf("continuous inputs sent %d", n)
	}
	t.Log("continuous inputs", n)
	s.crash(pid)
	event(t, o, func(java.Reconfiguring) bool { return true })
	event(t, o, func(java.Joined) bool { return true })
	for _, client := range []*bot{a, b} {
		until(client, func(p *packet.ChangeDimension) bool { return p.Dimension == 1 })
		until(client, func(p *packet.ChangeDimension) bool { return p.Dimension == 0 })
		until(client, func(p *packet.PlayStatus) bool { return p.Status == packet.PlayStatusPlayerSpawn })
	}
	say("after crash")
	if s.sample().pid != before.pid {
		t.Fatal("bridge replaced")
	}
	a.write(&packet.CommandRequest{CommandLine: "/list", CommandOrigin: protocol.CommandOrigin{UUID: uuid.New()}})
	a.text("IsthmusTwo")
	s.command("kill .IsthmusOne")
	until(a, func(p *packet.Respawn) bool { return p.State == packet.RespawnStateSearchingForSpawn })
	a.write(&packet.Respawn{EntityRuntimeID: 1, State: packet.RespawnStateClientReadyToSpawn})
	until(a, func(pk packet.Packet) bool {
		switch p := pk.(type) {
		case *packet.ChangeDimension:
			t.Fatal("changed dimension after same-world death")
		case *packet.Respawn:
			return p.State == packet.RespawnStateReadyToSpawn
		}
		return false
	})
	move := until(a, func(p *packet.MovePlayer) bool { return p.EntityRuntimeID == 1 })
	if move.Mode != packet.MoveModeReset {
		t.Fatalf("expected respawn move, got mode %d", move.Mode)
	}
	a.write(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: protocol.PlayerActionRespawn})
	until(a, func(p *packet.ActorEvent) bool {
		return p.EntityRuntimeID == 1 && p.EventType == packet.ActorEventSpawnAlive
	})
	until(a, func(p *packet.UpdateAttributes) bool { return p.EntityRuntimeID == 1 && len(p.Attributes) > 0 })
	until(a, func(p *packet.SetActorData) bool {
		return p.EntityRuntimeID == 1 && p.EntityMetadata[protocol.EntityDataKeyHeight] != nil
	})
	say("after respawn")
	// Dimension changes start with placeholder columns. Wait for playable terrain
	// before teleporting again or sending chat.
	loaded := func() {
		until(a, func(p *packet.PlayStatus) bool { return p.Status == packet.PlayStatusPlayerSpawn })
		a.write(&packet.PlayerAction{ActionType: protocol.PlayerActionDimensionChangeDone, EntityRuntimeID: 1})
		until(a, func(p *packet.PlayStatus) bool { return p.Status == packet.PlayStatusPlayerSpawn })
	}
	s.command("execute in minecraft:the_nether run tp .IsthmusOne 0.5 90 0.5")
	until(a, func(p *packet.ChangeDimension) bool { return p.Dimension == 1 })
	until(a, func(p *packet.LevelChunk) bool { return p.Dimension == 1 })
	loaded()
	s.command("execute in minecraft:overworld run tp .IsthmusOne 0.5 -60 0.5")
	until(a, func(p *packet.ChangeDimension) bool { return p.Dimension == 0 })
	until(a, func(p *packet.LevelChunk) bool { return p.Dimension == 0 })
	loaded()
	say("after dimensions")
	s.command("kick .IsthmusTwo test-kick")
	check(t, b.SetReadDeadline(time.Now().Add(5*time.Second)))
	for {
		_, err := b.ReadPacket()
		if err != nil {
			if !strings.Contains(err.Error(), "test-kick") {
				t.Fatalf("kick reason lost: %v", err)
			}
			break
		}
	}
	s.count(1)
}

func (s *server) child() int {
	supervisor := s.proc.Process.Pid
	file := fmt.Sprintf("/proc/%d/task/%d/children", supervisor, supervisor)
	data, err := os.ReadFile(file)
	check(s.t, err)
	for _, field := range strings.Fields(string(data)) {
		pid, err := strconv.Atoi(field)
		check(s.t, err)
		exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err == nil && strings.HasSuffix(exe, "/calcite") {
			return pid
		}
	}
	s.t.Fatal("no Calcite child")
	return 0
}

func TestDoubleCrash(t *testing.T) {
	s := start(t)
	a := join(t, "RecoverOne")
	b := join(t, "RecoverTwo")
	a.see(".RecoverTwo")
	b.see(".RecoverOne")
	s.crash(s.child())
	s.wait("The server crashed, so it was started again")
	s.crash(s.child())
	s.wait("That's 2 of the 3 crashes")
	for _, client := range []*bot{a, b} {
		until(client, func(p *packet.PlayStatus) bool { return p.Status == packet.PlayStatusPlayerSpawn })
	}
	a.write(&packet.Text{TextType: packet.TextTypeChat, Message: "both back"})
	b.text("both back")
}

func TestTransfer(t *testing.T) {
	s := start(t)
	a := join(t, "TransferOne")
	b := join(t, "TransferTwo")
	a.see(".TransferTwo")
	b.see(".TransferOne")
	s.command("transfer 127.0.0.1 27500 @a")
	for _, client := range []*bot{a, b} {
		until(client, func(p *packet.PlayStatus) bool { return p.Status == packet.PlayStatusPlayerSpawn })
	}
	a.write(&packet.Text{TextType: packet.TextTypeChat, Message: "transferred"})
	b.text("transferred")
}
