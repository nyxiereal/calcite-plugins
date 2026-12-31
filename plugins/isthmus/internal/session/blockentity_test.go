package session

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestSignLines(t *testing.T) {
	tag := map[string]any{"FrontText": map[string]any{"Text": "§2line 1\r\n\nline 3\nline 4\nextra"}, "BackText": map[string]any{"Text": "back"}}
	if got, ok := signLines(tag, true); !ok || got != [4]string{"line 1", "", "line 3", "line 4"} {
		t.Fatal(got)
	}
	if got, ok := signLines(tag, false); !ok || got != [4]string{"back"} {
		t.Fatal(got)
	}
	for _, bad := range []any{nil, 5, "\xff", strings.Repeat("𐐀", 193)} {
		tag["BackText"] = map[string]any{"Text": bad}
		if _, ok := signLines(tag, false); ok {
			t.Fatal("accepted invalid sign")
		}
	}
}

func TestBlockEvents(t *testing.T) {
	for _, name := range []string{"minecraft:chest", "minecraft:trapped_chest", "minecraft:white_shulker_box"} {
		for _, viewers := range []byte{0, 1, 8} {
			p := actorEvent(java.BlockEvent{Param: viewers}, name, 0).(*packet.BlockEvent)
			if p.EventType != 1 || p.EventData != min(int32(viewers), 1) {
				t.Fatal(p)
			}
		}
	}
	if p := actorEvent(java.BlockEvent{}, "minecraft:note_block", 688).(*packet.BlockEvent); p.EventData != 4 {
		t.Fatal(p)
	}
	if p := actorEvent(java.BlockEvent{Param: 2}, "minecraft:bell", 0).(*packet.BlockActorData); p.NBTData["Direction"] != int32(2) {
		t.Fatal(p)
	}
	if actorEvent(java.BlockEvent{Param: 255}, "minecraft:bell", 0) != nil {
		t.Fatal("bad direction")
	}
}

func TestHeadProfile(t *testing.T) {
	a := testBlocks()
	a.handlers = make(map[reflect.Type][]func(any))
	var received skullProfile
	on(a.session, func(e skullProfile) { received = e })
	pos := model.BlockPos{X: 1}
	a.actorHooks().Skull(pos, map[string]any{"properties": []any{map[string]any{"name": "textures", "value": "texture"}}})
	if received.pos != pos || received.texture != "texture" {
		t.Fatal(received)
	}
}

func TestPistonMotion(t *testing.T) {
	a := testBlocks()
	base := model.BlockPos{X: 1, Y: 1}
	for x := int32(2); x < 16; x++ {
		a.terrain.set(model.BlockChange{Pos: model.BlockPos{X: x, Y: 1}, State: 1}, 0)
	}
	arm := &pistonMotion{base: base, face: 5, sticky: true, extending: true}
	arm.collect(a.session)
	if len(arm.blocks) != 12 {
		t.Fatal("push limit", len(arm.blocks))
	}
	if p := arm.moved(arm.blocks[0]); p.Position[0] != 3 || p.NBTData["movingBlock"].(map[string]any)["name"] != "minecraft:stone" {
		t.Fatal(p)
	}
	arm.step = 1
	moving := &movingBlocks{session: a.session, arms: map[model.BlockPos]*pistonMotion{base: arm}}
	var query dynamicCollisions
	moving.shapes(&query)
	if len(query.boxes) == 0 || len(query.boxes) > 8 || query.boxes[0][0] != 2.5 {
		t.Fatal(query.boxes)
	}
	for step, progress := range []float32{0, .5, 1, 1} {
		arm.step = step
		arm.extending = true
		if arm.arm().NBTData["Progress"] != progress {
			t.Fatal(step)
		}
		arm.extending = false
		if arm.arm().NBTData["Progress"] != 1-progress {
			t.Fatal(step)
		}
	}
}

func TestShulkerLid(t *testing.T) {
	a := testBlocks()
	pos := model.BlockPos{}
	a.terrain.set(model.BlockChange{Pos: pos, State: 17674}, 0)
	m := &movingBlocks{session: a.session, lids: map[model.BlockPos]*lid{}}
	e := java.BlockEvent{Pos: pos, BlockID: world.Info(17674).BlockID, Param: 1}
	m.start(e)
	for range 10 {
		m.advance(tick{})
	}
	var q dynamicCollisions
	m.shapes(&q)
	if len(q.boxes) != 1 || m.lids[pos].step != 10 {
		t.Fatal(q)
	}
	e.Param = 0
	m.start(e)
	for range 10 {
		m.advance(tick{})
	}
	if len(m.lids) != 0 {
		t.Fatal("lid not closed")
	}
}

func TestSignReplacement(t *testing.T) {
	a := testBlocks()
	col := a.terrain.columns[model.ChunkPos{}]
	col.Sections[0].Blocks.Set(0, 6891)
	col.BlockEntities = []model.BlockEntity{{Type: 7}}
	a.invalidateActor(model.BlockChange{State: 6892})
	if len(col.BlockEntities) != 1 {
		t.Fatal("rotation dropped text")
	}
	if updates := a.blockUpdates(model.BlockChange{State: 6892}); len(updates) != 3 || updates[2].(*packet.BlockActorData).NBTData["id"] != "Sign" {
		t.Fatal(updates)
	}
	a.invalidateActor(model.BlockChange{})
	if len(col.BlockEntities) != 0 {
		t.Fatal("retained text after replacement")
	}
}

func TestChestRecheck(t *testing.T) {
	a := testBlocks()
	id, _ := world.DefaultState("minecraft:chest")
	a.terrain.set(model.BlockChange{State: id}, 0)
	lids := make(openLids)
	var events []int32
	rules := bedrockRules{t: t}
	a.writePacket = func(pk packet.Packet) error {
		rules.check(pk)
		events = append(events, pk.(*packet.BlockEvent).EventData)
		return nil
	}
	for _, n := range []byte{1, 1, 2, 1, 0, 1} {
		a.blockEvent(java.BlockEvent{BlockID: world.Info(id).BlockID, Action: 1, Param: n}, lids)
	}
	if !reflect.DeepEqual(events, []int32{1, 0, 1}) {
		t.Fatal(events)
	}
	lids.forget(model.ChunkPos{})
	if len(lids) != 0 {
		t.Fatal(lids)
	}
}
func TestUpperDoor(t *testing.T) {
	a := testBlocks()
	lower, _ := world.DefaultState("minecraft:oak_door")
	a.terrain.set(model.BlockChange{State: lower}, 0)
	upper := world.WithProperty(world.WithProperty(lower, "half", "upper"), "open", "true")
	var pk *packet.UpdateBlock
	rules := bedrockRules{t: t}
	a.writePacket = func(x packet.Packet) error {
		rules.check(x)
		if pk == nil {
			pk = x.(*packet.UpdateBlock)
		}
		return nil
	}
	a.updateDoor(model.BlockChange{Pos: model.BlockPos{Y: 1}, State: upper})
	if pk == nil || pk.Position[1] != 0 || pk.NewBlockRuntimeID != world.NetworkID(world.WithProperty(lower, "open", "true")) {
		t.Fatal(pk)
	}
}

func TestJukeboxHandles(t *testing.T) {
	a := testBlocks()
	a.joined.Registries.Names = map[string][]string{"minecraft:jukebox_song": {"minecraft:cat", "custom:disc"}}
	a.joined.Registries.Jukebox = []model.JukeboxSong{{}, {Sound: "minecraft:music_disc.cat", Description: "Test song"}}
	var sent []packet.Packet
	rules := bedrockRules{t: t}
	a.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
	j := jukeboxes{playing: make(map[model.BlockPos]uint64)}
	for i := range int32(2) {
		j.start(a.session, java.LevelEvent{Data: i, Pos: model.BlockPos{X: i}})
		pk := sent[2*i].(*packet.PlaySound)
		start := sent[2*i+1].(*packet.RecordStarted)
		id, _ := pk.Handle.Value()
		if id != start.Handle || id != uint64(i+1) || pk.Volume != 4 || pk.SoundName != "record.cat" {
			t.Fatal(pk, start)
		}
	}
	if sent[4].(*packet.Text).Parameters[0] != "Test song" {
		t.Fatal(sent)
	}
	j.stop(a.session, model.BlockPos{})
	j.stop(a.session, model.BlockPos{})
	if len(sent) != 6 || sent[5].(*packet.ClientboundUpdateSoundData).ServerSoundHandle != 1 || len(j.playing) != 1 {
		t.Fatal(sent, j)
	}
}
