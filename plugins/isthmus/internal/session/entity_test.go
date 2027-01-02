package session

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func testActors() *actors {
	// Keep packet construction active without writing to a socket.
	s := &session{ready: true, inventory: &inventory{}, bed: &bedrock.Player{}, joined: java.Joined{EntityID: 7}, err: errors.New("no connection")}
	a := newActors(s)
	a.start()
	return a
}

func TestBoatCollisionAndReset(t *testing.T) {
	a := testActors()
	for i, x := range []float64{2, 4, 50} {
		a.add(int32(i+40), uuid.New(), 92, 0, java.Position{Pos: model.Vec3{X: x}}, 0, false)
	}
	a.flush()
	a.passengers(java.Passengers{Vehicle: 40, Passengers: []int32{7}})
	if !a.riding || a.mount() != a.all[40] {
		t.Fatal("missing rider")
	}
	a.passengers(java.Passengers{Vehicle: 7, Passengers: []int32{40}})
	if a.all[40].vehicle != nil {
		t.Fatal("cyclic mount")
	}
	e := &dynamicCollisions{}
	a.collisions(e)
	if len(e.boxes) != 1 {
		t.Fatalf("expected one nearby, unoccupied boat, got %v", e.boxes)
	}
	a.add(101, uuid.New(), 44, 0, java.Position{}, 0, false)
	a.add(102, uuid.New(), 92, 0, java.Position{}, 0, false)
	if a.all[102] != nil {
		t.Fatal("reused dragon part ID")
	}
	stale := a.all[40].IDs
	a.reset(false)
	if a.riding || len(a.all)+len(a.dirty)+len(a.owners)+len(a.boats)+len(a.dragons) != 0 {
		t.Fatal("actor survived reset")
	}
	if _, ok := a.ids.Java(stale.Runtime); ok {
		t.Fatal("stale interaction target")
	}
	a.start()
	a.add(40, uuid.New(), 92, 0, java.Position{}, 0, false)
	if a.ids.Remove(stale) || a.all[40].Runtime != a.runtimeID(40) {
		t.Fatal("stale removal")
	}
}

func TestFrameStates(t *testing.T) {
	for _, name := range []string{"minecraft:frame", "minecraft:glow_frame"} {
		for dir := range int32(6) {
			if _, ok := frameRuntime(name, dir); !ok {
				t.Fatalf("unknown %s direction %d", name, dir)
			}
		}
	}
	a := testActors()
	a.add(8, uuid.New(), 76, 0, java.Position{Pos: model.Vec3{X: -.1}}, 0, false)
	a.flush()
	if a.frames[model.BlockPos{X: -1}] == nil {
		t.Fatal("missing frame")
	}
	a.move(java.EntityMove{EntityID: 8, Position: java.Position{Pos: model.Vec3{Z: 4}}})
	a.flush()
	if len(a.frames) != 1 || a.frames[model.BlockPos{Z: 4}] == nil {
		t.Fatal("old frame retained")
	}
	a.reset(true)
	if len(a.frames) != 0 {
		t.Fatal("frame survived world reset")
	}
}

func TestMinecartDisplay(t *testing.T) {
	a := testActors()
	for id := range entity.TypeCount {
		typ, _ := entity.Lookup(id)
		if typ.Java != "minecraft:furnace_minecart" && typ.Java != "minecraft:spawner_minecart" {
			continue
		}
		snap := typ.NewState(0).Snapshot(a.context())
		if snap.Metadata[p.EntityDataKeyCustomDisplay] != byte(1) || snap.Metadata[p.EntityDataKeyDisplayBlockState] == int32(world.NetworkID(0)) {
			t.Fatal(typ.Java, snap.Metadata)
		}
	}
}

func TestActorSounds(t *testing.T) {
	a, sent := recordingActors(t)
	a.add(42, uuid.New(), 44, 0, java.Position{}, 0, false)
	dragon := a.all[42]
	if a.local.state.Snapshot(a.context()).Metadata.Flag(p.EntityDataKeyFlags, p.EntityDataFlagSilent) || !dragon.state.Snapshot(a.context()).Metadata.Flag(p.EntityDataKeyFlags, p.EntityDataFlagSilent) {
		t.Fatal("client sound flags")
	}
	for range 100 {
		a.dragonSounds(dragon)
	}
	var flap, growl int
	for _, pk := range *sent {
		switch pk.(*packet.PlaySound).SoundName {
		case "mob.enderdragon.flap":
			flap++
		case "mob.enderdragon.growl":
			growl++
		}
	}
	if flap == 0 || growl != 1 {
		t.Fatal(flap, growl)
	}
	if err := dragon.state.Apply([]byte{4, byte(entity.BOOLEAN), 1, 255}); err != nil {
		t.Fatal(err)
	}
	*sent = nil
	for range 500 {
		a.dragonSounds(dragon)
	}
	if len(*sent) > 0 {
		t.Fatal("silent dragon made noise")
	}
}

func TestActorBacklog(t *testing.T) {
	a, sent := recordingActors(t)
	blocked := func() bool { return true }
	a.add(42, uuid.New(), 103, 0, java.Position{}, 0, false)
	a.flush()
	*sent = nil
	a.local.metadata = true
	a.dirty[a.local] = true
	v := a.all[42]
	for i := 1; i <= 500; i++ {
		a.move(java.EntityMove{EntityID: 42, Position: java.Position{Pos: model.Vec3{Z: float64(i)}}, Teleport: i == 1})
		if i == 1 {
			_ = v.state.Apply([]byte{0, 0, 1, 255})
		}
		v.metadata = true
		v.velocity = true
		v.motion.Velocity[2] = float32(i) / 500
		a.flushPending(blocked)
	}
	if len(*sent) != 1 || (*sent)[0].(*packet.SetActorData).EntityRuntimeID != self || len(a.dirty) != 1 {
		t.Fatal("failed to prioritise local actor", len(*sent), len(a.dirty))
	}
	*sent = nil
	a.flush()
	var moves, metadata, velocities int
	for _, pk := range *sent {
		switch e := pk.(type) {
		case *packet.MoveActorDelta:
			z, _ := e.PositionZ.Value()
			if z != 500 || !e.ForceMove {
				t.Fatal("stale position", e)
			}
			moves++
		case *packet.SetActorData:
			metadata++
		case *packet.SetActorMotion:
			if e.Velocity[2] != 1 {
				t.Fatal("stale velocity", e)
			}
			velocities++
		}
	}
	if moves != 1 || metadata != 1 || velocities != 0 || len(a.dirty) != 0 {
		t.Fatal(moves, metadata, velocities)
	}
	// A velocity-only update (without a concurrent MoveActorDelta) still collapses to one SetActorMotion.
	*sent = nil
	for i := 1; i <= 10; i++ {
		v.velocity = true
		v.motion.Velocity[2] = float32(i) / 10
		a.dirty[v] = true
		a.flushPending(blocked)
	}
	a.flush()
	if len(*sent) != 1 || (*sent)[0].(*packet.SetActorMotion).Velocity[2] != 1 {
		t.Fatalf("expected 1 collapsed SetActorMotion, got %v", *sent)
	}
	a.add(43, uuid.New(), 103, 0, java.Position{}, 0, false)
	a.flushPending(blocked)
	a.remove(a.all[43], false)
	if len(a.dirty) != 0 {
		t.Fatal("stale pending spawn")
	}
}

func TestDeferredRemovalBeforeReuse(t *testing.T) {
	a, sent := recordingActors(t)
	a.removals[44] = true
	a.add(42, uuid.New(), 103, 0, java.Position{}, 0, false)
	a.flushPending(func() bool { return true })
	if len(*sent) > 0 {
		t.Fatal("unexpected flush")
	}
	// Combat and passenger packets can force a spawn before the next tick.
	if a.ensure(42) == nil || len(*sent) < 3 {
		t.Fatal("missing replacement")
	}
	clear := (*sent)[0].(*packet.PrimitiveShapes).Shapes[0]
	if _, set := clear.Type.Value(); set || clear.NetworkID != 44 || (*sent)[1].(*packet.RemoveActor).EntityUniqueID != 44 || (*sent)[2].(*packet.AddActor).EntityRuntimeID != 44 || len(a.removals) != 0 {
		t.Fatal("late removal")
	}
}
