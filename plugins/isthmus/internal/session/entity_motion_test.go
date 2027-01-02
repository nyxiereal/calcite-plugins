package session

import (
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestMotionUpdates(t *testing.T) {
	a, sent := recordingActors(t)
	a.add(42, uuid.New(), 6, 0, java.Position{Velocity: model.Vec3{Z: 1}}, 0, false)
	a.flush()
	a.flush()
	if a.all[42].motion.Position[2] != 1 {
		t.Fatal("no prediction")
	}
	a.move(java.EntityMove{EntityID: 42, Position: java.Position{Pos: model.Vec3{Z: 3}}})
	a.flush()
	if a.all[42].motion.Position[2] != 3 {
		t.Fatal("server correction overwritten")
	}
	a.add(51, uuid.New(), 103, 0, java.Position{}, 0, false)
	a.flush()
	a.move(java.EntityMove{EntityID: 51, Position: java.Position{Pos: model.Vec3{Z: 3}}})
	a.flush()
	for _, pk := range *sent {
		if e, ok := pk.(*packet.MoveActorDelta); ok && e.EntityRuntimeID == 53 && e.Ticks == 3 {
			return
		}
	}
	t.Fatal("missing mob interpolation")
}
func TestHookLavaAndRetrieve(t *testing.T) {
	a, sent := recordingActors(t)
	lava, _ := world.DefaultState("minecraft:lava")
	a.terrain.columns = map[model.ChunkPos]*model.Column{{}: {Sections: []model.Section{{Blocks: model.Uniform(lava)}}}}
	a.add(42, uuid.New(), 162, 7, java.Position{Pos: model.Vec3{X: 1, Y: 1, Z: 1}}, 0, false)
	a.flush()
	pk := (*sent)[0].(*packet.AddActor)
	if pk.Position[1] < 2.29 || pk.EntityMetadata.Flag(p.EntityDataKeyFlags, p.EntityDataFlagHasGravity) {
		t.Fatal(pk.Position)
	}
	a.predictions[a.hook].retrieved = true
	a.flush()
	if a.hook.Runtime != 44 {
		t.Fatal("premature respawn")
	}
	a.move(java.EntityMove{EntityID: 42, Position: java.Position{Pos: model.Vec3{X: 1, Y: 1, Z: 1}}})
	a.flush()
	if a.hook.Runtime == 44 || !a.hook.visible {
		t.Fatal("no replacement hook")
	}
	a.reset(false)
	if a.hook != nil || len(a.predictions) != 0 {
		t.Fatal("retained motion")
	}
}

func TestActorMovementDedupCadenceAndMetadataDiff(t *testing.T) {
	a, sent := recordingActors(t)
	// Boat: Transform zeroes pitch and overwrites headYaw, so pitch/headYaw changes must emit 0 packets.
	a.add(10, uuid.New(), 92, 0, java.Position{}, 0, false) // oak_boat
	a.flush()
	*sent = nil
	a.move(java.EntityMove{EntityID: 10, Position: java.Position{Rotation: model.Rotation{Pitch: 25}}, HeadYaw: 90})
	a.flush()
	if len(*sent) != 0 {
		t.Fatalf("boat ignored-axis move emitted packets: %v", *sent)
	}

	// Mob close by (d=5): A -> B -> A before flush emits 0 packets; sub-pixel jitter accumulates without drift.
	a.add(20, uuid.New(), 103, 0, java.Position{Pos: model.Vec3{X: 5}}, 0, false)
	a.flush()
	*sent = nil
	a.move(java.EntityMove{EntityID: 20, Position: java.Position{Pos: model.Vec3{X: 6}}})
	a.move(java.EntityMove{EntityID: 20, Position: java.Position{Pos: model.Vec3{X: 5}}})
	a.flush()
	if len(*sent) != 0 {
		t.Fatalf("A->B->A emitted packet: %v", *sent)
	}
	// Three tiny 0.002-block nudges: first stays under 0.004, second hits 0.004 and flushes exact position.
	a.move(java.EntityMove{EntityID: 20, Position: java.Position{Pos: model.Vec3{X: 5.002}}})
	a.flush()
	if len(*sent) != 0 {
		t.Fatalf("sub-pixel nudge emitted packet: %v", *sent)
	}
	a.move(java.EntityMove{EntityID: 20, Position: java.Position{Pos: model.Vec3{X: 5.005}}})
	a.flush()
	if len(*sent) != 1 {
		t.Fatalf("accumulated nudge did not flush: %d", len(*sent))
	}

	// Distant mob (d=60): 8 moving ticks collapse to 2 MoveActorDelta packets with Ticks=5 and exact final X.
	a.add(30, uuid.New(), 103, 0, java.Position{Pos: model.Vec3{X: 60}}, 0, false)
	a.flush()
	*sent = nil
	for i := 1; i <= 8; i++ {
		a.move(java.EntityMove{EntityID: 30, Position: java.Position{Pos: model.Vec3{X: 60 + float64(i)}}})
		a.flush()
	}
	var farMoves []*packet.MoveActorDelta
	for _, pk := range *sent {
		if m, ok := pk.(*packet.MoveActorDelta); ok {
			farMoves = append(farMoves, m)
		}
	}
	if len(farMoves) != 2 || farMoves[0].Ticks != 5 || farMoves[1].Ticks != 5 {
		t.Fatalf("unexpected distant mob cadence: %d packets, first=%+v", len(farMoves), farMoves)
	}
	if x, _ := farMoves[1].PositionX.Value(); x != 68 {
		t.Fatalf("distant mob final X=%v, want 68", x)
	}

	// Close mob (d=5): 8 moving ticks stay full 20 Hz (8 packets).
	*sent = nil
	for i := 1; i <= 8; i++ {
		a.move(java.EntityMove{EntityID: 20, Position: java.Position{Pos: model.Vec3{X: 5 + float64(i)}}})
		a.flush()
	}
	if len(*sent) != 8 {
		t.Fatalf("close mob throttled: got %d packets, want 8", len(*sent))
	}

	// Metadata diff: unchanged metadata sends 0 packets; setting on-fire sends only changed keys.
	*sent = nil
	v := a.all[20]
	v.metadata = true
	a.dirty[v] = true
	a.flush()
	if len(*sent) != 0 {
		t.Fatalf("unchanged metadata sent %d packets", len(*sent))
	}
	_ = v.state.Apply([]byte{0, 0, 1, 255})
	v.metadata = true
	a.dirty[v] = true
	a.flush()
	if len(*sent) != 1 {
		t.Fatalf("changed metadata sent %d packets", len(*sent))
	}
	meta := (*sent)[0].(*packet.SetActorData).EntityMetadata
	if len(meta) != 1 || !meta.Flag(p.EntityDataKeyFlags, p.EntityDataFlagOnFire) {
		t.Fatalf("expected 1-key diff for OnFire, got %d keys: %v", len(meta), meta)
	}
}

func TestPredictSkipsSettledItems(t *testing.T) {
	a, _ := recordingActors(t)
	a.add(42, uuid.New(), 6, 0, java.Position{Velocity: model.Vec3{Z: 1}}, 0, false)
	a.flush()
	v := a.all[42]
	a.predictions[v].ticks = 60
	a.terrain.columns = nil // would still return (!ok), verify zero movement and safe early exit
	v.moved = false
	a.predict()
	if v.moved || a.dirty[v] {
		t.Fatal("settled item was predicted")
	}
}

func TestMoveActorDeltaOmitsUnchangedFields(t *testing.T) {
	a, sent := recordingActors(t)
	a.add(50, uuid.New(), 103, 0, java.Position{Pos: model.Vec3{X: 1, Y: 0, Z: 2}}, 0, false)
	a.flush()
	*sent = nil

	// Head-only rotation omits X/Y/Z, pitch, and body yaw.
	a.move(java.EntityMove{EntityID: 50, Position: java.Position{Pos: model.Vec3{X: 1, Y: 0, Z: 2}}, HeadYaw: 90})
	a.flush()
	if len(*sent) != 1 {
		t.Fatalf("expected 1 packet, got %d", len(*sent))
	}
	pk := (*sent)[0].(*packet.MoveActorDelta)
	if _, ok := pk.PositionX.Value(); ok {
		t.Fatal("sent unchanged PositionX")
	}
	if _, ok := pk.PositionY.Value(); ok {
		t.Fatal("sent unchanged PositionY")
	}
	if _, ok := pk.PositionZ.Value(); ok {
		t.Fatal("sent unchanged PositionZ")
	}
	if _, ok := pk.RotationX.Value(); ok {
		t.Fatal("sent unchanged RotationX")
	}
	if _, ok := pk.RotationY.Value(); ok {
		t.Fatal("sent unchanged RotationY")
	}
	if h, ok := pk.RotationYHead.Value(); !ok || h != 90 {
		t.Fatalf("missing RotationYHead: ok=%v h=%v", ok, h)
	}

	// Teleport still populates all 6 fields.
	*sent = nil
	a.move(java.EntityMove{EntityID: 50, Position: java.Position{Pos: model.Vec3{X: 1, Y: 0, Z: 2}}, HeadYaw: 90, Teleport: true})
	a.flush()
	tp := (*sent)[0].(*packet.MoveActorDelta)
	_, okX := tp.PositionX.Value()
	_, okY := tp.PositionY.Value()
	_, okZ := tp.PositionZ.Value()
	_, okRX := tp.RotationX.Value()
	_, okRY := tp.RotationY.Value()
	_, okRH := tp.RotationYHead.Value()
	if !okX || !okY || !okZ || !okRX || !okRY || !okRH {
		t.Fatal("teleport omitted optional fields")
	}
}

func TestMobSkipsSetActorMotionWhenMoved(t *testing.T) {
	a, sent := recordingActors(t)
	a.add(60, uuid.New(), 103, 0, java.Position{}, 0, false) // pig (mob, non-predicted)
	a.add(61, uuid.New(), 6, 0, java.Position{}, 0, false)   // arrow (predicted)
	a.flush()
	*sent = nil

	// Mob receives both move and velocity -> only MoveActorDelta is sent.
	a.move(java.EntityMove{EntityID: 60, Position: java.Position{Pos: model.Vec3{X: 2}}})
	a.all[60].motion.Velocity[0] = 0.2
	a.all[60].velocity = true
	// Predicted arrow receives both move and velocity -> both MoveActorDelta and SetActorMotion are sent.
	a.move(java.EntityMove{EntityID: 61, Position: java.Position{Pos: model.Vec3{X: 2}}})
	a.all[61].motion.Velocity[0] = 0.5
	a.all[61].velocity = true
	a.flush()

	var mobMotion, arrowMotion int
	for _, pk := range *sent {
		if m, ok := pk.(*packet.SetActorMotion); ok {
			switch m.EntityRuntimeID {
			case a.all[60].Runtime:
				mobMotion++
			case a.all[61].Runtime:
				arrowMotion++
			}
		}
	}
	if mobMotion != 0 || arrowMotion != 1 {
		t.Fatalf("mobMotion=%d (want 0), arrowMotion=%d (want 1)", mobMotion, arrowMotion)
	}
}

// The client moves arrows and items by itself, so it needs every correction in full.
func TestPredictedActorsGetWholeCorrections(t *testing.T) {
	a, sent := recordingActors(t)
	a.add(70, uuid.New(), 6, 0, java.Position{Pos: model.Vec3{X: 1, Y: 2, Z: 3}}, 0, false)
	a.flush()
	*sent = nil
	v := a.all[70]
	v.moved, a.dirty[v] = true, true
	a.publishActor(v)
	if len(*sent) != 1 {
		t.Fatal(*sent)
	}
	pk := (*sent)[0].(*packet.MoveActorDelta)
	x, okX := pk.PositionX.Value()
	_, okY := pk.PositionY.Value()
	_, okZ := pk.PositionZ.Value()
	if !okX || !okY || !okZ || x != 1 {
		t.Fatalf("incomplete correction %+v", pk)
	}
	for range 2 {
		*sent = nil
		a.velocity(java.Velocity{EntityID: 70, Velocity: model.Vec3{X: .5}})
		if !v.velocity {
			t.Fatal("dropped a repeated velocity")
		}
		a.publishActor(v)
	}
}
