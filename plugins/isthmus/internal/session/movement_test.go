package session

import (
	"golang.org/x/time/rate"
	"reflect"
	"testing"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestTouchSneak(t *testing.T) {
	m := movement{}
	check := func(want bool, flags ...int) {
		t.Helper()
		p := &packet.PlayerAuthInput{InputMode: packet.InputModeTouch, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		for _, f := range flags {
			p.InputData.Set(f)
		}
		m.input.Sneak = m.sneak(p)
		if m.input.Sneak != want {
			t.Fatalf("flags %v got sneak=%v", flags, m.input.Sneak)
		}
	}
	check(false, packet.InputFlagPersistSneak, packet.InputFlagSneaking)
	check(true, packet.InputFlagStartSneaking)
	check(true, packet.InputFlagPersistSneak)
	check(false, packet.InputFlagStopSneaking, packet.InputFlagSneaking, packet.InputFlagStartSneaking)
	m.insideScaffold = true
	check(false, packet.InputFlagPersistSneak, packet.InputFlagDescendBlock)
	check(true, packet.InputFlagPersistSneak, packet.InputFlagDescendBlock, packet.InputFlagSneakCurrentRaw)
	m.flying = true
	check(false, packet.InputFlagStartSneaking)
	check(true, packet.InputFlagDescend)
	check(true, packet.InputFlagSneakDown)
}
func TestFlightCorrection(t *testing.T) {
	rules := bedrockRules{t: t}
	var got []packet.Packet
	m := movement{session: testBlocks().session}
	m.writePacket = func(pk packet.Packet) error { rules.check(pk); got = append(got, pk); return nil }
	pk := &packet.PlayerAuthInput{InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	pk.InputData.Set(packet.InputFlagStartFlying)
	m.flight(pk, "")
	if len(got) != 1 || got[0].(*packet.UpdateAbilities).AbilityData.Layers[0].Values&protocol.AbilityFlying != 0 {
		t.Fatal(got)
	}
	pk.InputData.Unset(packet.InputFlagStartFlying)
	pk.InputData.Set(packet.InputFlagStartGliding)
	m.flight(pk, "")
	if m.gliding || len(got) != 2 {
		t.Fatal("glide without wings")
	}
	id, ok := items.JavaID("minecraft:elytra")
	if !ok {
		t.Fatal("missing elytra")
	}
	m.inventory.player[6].stack = items.Stack{ID: id, Count: 1}
	m.flight(pk, "")
	if !m.gliding {
		t.Fatal("failed to start gliding")
	}
	pk.InputData.Set(packet.InputFlagStopGliding)
	m.flight(pk, "")
	if !got[2].(*packet.SetActorData).EntityMetadata.Flag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding) {
		t.Fatal("predicted stop won over Java")
	}
	m.flight(pk, "minecraft:water")
	if m.gliding {
		t.Fatal("gliding in water")
	}
}

func TestScaffoldingFlags(t *testing.T) {
	rules := bedrockRules{t: t}
	m := movement{session: testBlocks().session}
	var seen protocol.EntityMetadata
	m.writePacket = func(pk packet.Packet) error {
		rules.check(pk)
		seen = pk.(*packet.SetActorData).EntityMetadata
		return nil
	}
	snapshot := func() {
		meta := protocol.NewEntityMetadata()
		meta.SetFlag(protocol.EntityDataKeyFlagsTwo, protocol.EntityDataFlagBlocking-64)
		m.send(&packet.SetActorData{EntityRuntimeID: self, EntityMetadata: meta})
	}
	snapshot()
	m.insideScaffold = true
	m.input.Sneak = true
	m.scaffolding(model.BlockPos{})
	for range 2 {
		for _, flag := range []uint8{protocol.EntityDataFlagBlocking, protocol.EntityDataFlagInScaffolding, protocol.EntityDataFlagOverScaffolding, protocol.EntityDataFlagInAscendingBlock, protocol.EntityDataFlagOverDescendingBlock} {
			if !seen.Flag(protocol.EntityDataKeyFlagsTwo, flag-64) {
				t.Fatalf("missing flag %d", flag)
			}
		}
		snapshot()
	}
	m.insideScaffold = false
	m.scaffolding(model.BlockPos{})
	if seen.Flag(protocol.EntityDataKeyFlagsTwo, protocol.EntityDataFlagInScaffolding-64) || !seen.Flag(protocol.EntityDataKeyFlagsTwo, protocol.EntityDataFlagBlocking-64) {
		t.Fatal(seen)
	}
}

func TestMoveCatchUp(t *testing.T) {
	peak, moves := moveLimits()
	now := time.Now()
	for range moveBurst {
		if !peak.AllowN(now, 1) || !moves.AllowN(now, 1) {
			t.Fatal("initial burst")
		}
	}
	now = now.Add(2*time.Second + time.Second/20)
	pending := 40
	for range 40 {
		pending++
		for pending > 0 && peak.AllowN(now, 1) {
			if !moves.AllowN(now, 1) {
				t.Fatal("dropped movement after two seconds of silence")
			}
			pending--
		}
		now = now.Add(time.Second / 20)
	}
	if pending != 0 {
		t.Fatal("movement still behind", pending)
	}
}

func TestSkippedInput(t *testing.T) {
	s := session{ready: true, handlers: make(map[reflect.Type][]func(any))}
	var got *packet.PlayerAuthInput
	on(&s, func(r rawInput) { got = r.packet })
	for _, id := range []int{packet.InputFlagStartSneaking, packet.InputFlagStartSwimming, packet.InputFlagStopSneaking} {
		pk := &packet.PlayerAuthInput{InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		pk.InputData.Set(id)
		s.receive(pk, rate.NewLimiter(0, 0))
	}
	if got != nil {
		t.Fatal("forwarded stale position")
	}
	s.receive(&packet.PlayerAuthInput{}, rate.NewLimiter(rate.Inf, 0))
	if !got.InputData.Load(packet.InputFlagStopSneaking) || got.InputData.Load(packet.InputFlagStartSneaking) || !got.InputData.Load(packet.InputFlagStartSwimming) {
		t.Fatal(got.InputData)
	}
}

func TestInputDuringTeleport(t *testing.T) {
	m := movement{session: testBlocks().session, teleport: true, mayFly: true}
	m.java = &java.Client{}
	rules := bedrockRules{t: t}
	m.writePacket = rules.write
	send := func(flags ...int) {
		pk := &packet.PlayerAuthInput{InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		for _, id := range flags {
			pk.InputData.Set(id)
		}
		m.accept(pk)
		if !m.teleport || m.err != nil {
			t.Fatal("accepted old position", m.err)
		}
	}
	send(packet.InputFlagStartSneaking, packet.InputFlagStartSwimming, packet.InputFlagStartCrawling)
	if !m.input.Sneak || !m.swim || !m.crawl {
		t.Fatal("lost start")
	}
	send(packet.InputFlagStopSneaking, packet.InputFlagStopSwimming, packet.InputFlagStopCrawling)
	if m.input.Sneak || m.swim || m.crawl {
		t.Fatal("lost stop")
	}
	send(packet.InputFlagStartFlying)
	if !m.flying {
		t.Fatal("lost flight")
	}
	id, _ := items.JavaID("minecraft:elytra")
	m.inventory.player[6].stack = items.Stack{ID: id, Count: 1}
	send(packet.InputFlagStopFlying, packet.InputFlagStartGliding)
	if m.flying || !m.gliding {
		t.Fatal("lost glide")
	}
	m.grounded = true
	send(packet.InputFlagStopGliding)
	if m.gliding {
		t.Fatal("lost glide stop")
	}
}

func TestFlightAfterDeath(t *testing.T) {
	d := driveSession(t, &java.Client{})
	d.join()
	d.spawn()
	d.handle(java.Death{EntityID: 7})
	d.handle(java.Abilities{MayFly: true})
	d.handle(java.Respawn{GameMode: 1, Dimension: testDimension})
	d.handle(java.Health{Health: 20})
	d.handle(d.pos)
	if d.err != nil || !d.ready || d.dead {
		t.Fatal("failed to respawn", d.err)
	}
	d.writePacket = func(pk packet.Packet) error {
		if _, ok := pk.(*packet.UpdateAbilities); ok {
			t.Fatal("refused creative flight")
		}
		return d.rules.write(pk)
	}
	pk := &packet.PlayerAuthInput{Position: eyes(d.pos.Pos), InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	pk.InputData.Set(packet.InputFlagStartFlying)
	d.receive(pk, d.moves)
}

func TestTeleportBurstsAndStaleInput(t *testing.T) {
	d := driveSession(t, &java.Client{})
	d.join()
	d.spawn()
	var teleports, responses int
	d.writePacket = func(pk packet.Packet) error {
		d.rules.check(pk)
		switch pk.(type) {
		case *packet.MovePlayer:
			teleports++
		case *packet.ItemStackResponse:
			responses++
		}
		return nil
	}
	// Trigger a server teleport.
	d.handle(java.Position{Sequence: 2, Pos: model.Vec3{X: 10, Y: 64, Z: 10}})
	if teleports != 1 || !d.teleportPending {
		t.Fatalf("expected 1 teleport and pending flag, got %d %v", teleports, d.teleportPending)
	}
	// 25 stale pre-teleport packets within <1s must NOT resend a second teleport.
	for i := uint64(1); i <= 25; i++ {
		pk := &packet.PlayerAuthInput{Tick: i, Position: eyes(model.Vec3{X: 0, Y: 64, Z: 0}), InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		if i == 5 {
			pk.ItemStackRequest = protocol.Option(protocol.ItemStackRequest{RequestID: -7})
			pk.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{Action: protocol.PlayerActionStartBreak, BlockPos: protocol.BlockPos{0, 63, 0}, Face: 1}})
		}
		if d.receive(pk, d.moves) {
			t.Fatalf("stale pre-teleport input %d counted as a forwarded move", i)
		}
	}
	if teleports != 1 {
		t.Fatalf("premature teleport resend during burst: %d", teleports)
	}
	if responses != 1 {
		t.Fatalf("expected exactly 1 ItemStackResponse during teleport, got %d", responses)
	}
	// HandledTeleport must get through even when moves has 0 tokens.
	emptyMoves := rate.NewLimiter(0, 0)
	ack := &packet.PlayerAuthInput{Tick: 26, Position: eyes(model.Vec3{X: 10, Y: 64, Z: 10}), InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	ack.InputData.Set(packet.InputFlagHandledTeleport)
	if !d.receive(ack, emptyMoves) || d.teleportPending {
		t.Fatalf("teleport ack dropped under empty moves: pending=%v", d.teleportPending)
	}
	// Overflow input past moves credit must still answer ItemStackRequest exactly once.
	overflow := &packet.PlayerAuthInput{
		Tick:             27,
		Position:         eyes(model.Vec3{X: 11, Y: 64, Z: 10}),
		InputData:        protocol.NewInputFlags(packet.InputFlagCount),
		ItemStackRequest: protocol.Option(protocol.ItemStackRequest{RequestID: -9}),
	}
	overflow.InputData.Set(packet.InputFlagStartSneaking)
	if d.receive(overflow, emptyMoves) {
		t.Fatal("overflow move should not consume peak")
	}
	if responses != 2 {
		t.Fatalf("expected 2 ItemStackResponses, got %d", responses)
	}
	// worldReset must clear pendingFlags so old edges do not leak across respawn.
	d.reset(true)
	if d.pendingFlags != [len(transitions)]int{} {
		t.Fatalf("pendingFlags survived reset: %v", d.pendingFlags)
	}
}

func TestStaleStationaryInputCollapses(t *testing.T) {
	d := driveSession(t, &java.Client{})
	d.join()
	d.spawn()
	d.input = make(chan packet.Packet, 16)
	pos := eyes(d.pos.Pos)
	// Establish baseline stationary position.
	first := &packet.PlayerAuthInput{Tick: 1, Position: pos, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	if !d.receive(first, d.moves) {
		t.Fatal("baseline move not forwarded")
	}
	// Queue a command behind stationary packets (simulating a 20s outage burst).
	d.input <- &packet.CommandRequest{CommandLine: "/linkprobe"}
	moves := rate.NewLimiter(0, 1)
	for tick := uint64(2); tick <= 400; tick++ {
		pk := &packet.PlayerAuthInput{Tick: tick, Position: pos, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		if d.receive(pk, moves) {
			t.Fatalf("stationary backlog tick %d was not collapsed", tick)
		}
	}
	if moves.Tokens() < 1 {
		t.Fatal("collapsed stationary packets consumed move tokens")
	}
	if d.clientTick != 400 {
		t.Fatalf("clientTick did not advance: %d", d.clientTick)
	}
	// When the burst ends (input channel empty), the final packet forwards normally.
	<-d.input
	final := &packet.PlayerAuthInput{Tick: 401, Position: pos, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	if !d.receive(final, moves) {
		t.Fatal("final packet after burst did not forward")
	}
}

func TestTeleportAnswersCannotBypassTheMovementLimit(t *testing.T) {
	s := &session{teleportPending: true}
	pk := &packet.PlayerAuthInput{InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	if s.lateAck(pk) {
		t.Fatal("accepted a packet that answers no teleport")
	}
	pk.InputData.Set(packet.InputFlagHandledTeleport)
	passed := 0
	for range 100 {
		if s.lateAck(pk) {
			passed++
		}
	}
	if passed != 3 {
		t.Fatalf("%d answers passed", passed)
	}
}

func TestDismountDoesNotLeaveThePlayerSneaking(t *testing.T) {
	d := driveSession(t, &java.Client{})
	d.join()
	d.spawn()
	sneaking, seen := false, 0
	on(d.session, func(e blockInput) { sneaking = e.input.Sneak; seen++ })
	d.leavingVehicle = true
	for i := uint64(1); i <= 3; i++ {
		pk := &packet.PlayerAuthInput{Tick: i, Position: eyes(d.pos.Pos), MoveVector: [2]float32{0, 1}, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
		d.receive(pk, d.moves)
		d.leavingVehicle = false
	}
	if seen != 3 || sneaking {
		t.Fatalf("sneaking %t after %d inputs", sneaking, seen)
	}
}
