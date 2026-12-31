package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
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
