package session

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestSeatLockAndRemount(t *testing.T) {
	a, sent := recordingActors(t)
	a.add(42, uuid.New(), 92, 0, java.Position{}, 0, false)
	a.passengers(java.Passengers{Vehicle: 42, Passengers: []int32{7}})
	m := a.local.state.Snapshot(a.context()).Metadata
	if !a.jumpLocked || m[p.EntityDataKeySeatLockPassengerRotationDegrees] != float32(90) || m[p.EntityDataKeySeatRotationOffsetDegrees] != float32(-90) {
		t.Fatal(m)
	}
	*sent = nil
	a.remountTicks = 20
	for range 19 {
		a.vehicleTick()
	}
	if len(*sent) != 0 {
		t.Fatal("early remount")
	}
	a.vehicleTick()
	if len(*sent) != 1 || !(*sent)[0].(*packet.SetActorLink).EntityLink.Immediate {
		t.Fatal(*sent)
	}
	a.dismount(a.local)
	if a.jumpLocked || a.all[42].state.LocalRider || a.local.state.Snapshot(a.context()).Metadata[p.EntityDataKeySeatLockPassengerRotation] != byte(0) {
		t.Fatal("lock survived dismount")
	}
}
func TestVehicleGround(t *testing.T) {
	stone, _ := world.DefaultState("minecraft:stone")
	block := func(at model.BlockPos) (uint32, bool) {
		if at == (model.BlockPos{}) {
			return stone, true
		}
		return 0, true
	}
	if !supported(mgl32.Vec3{1.5, 1, .5}, 1.375, block) || supported(mgl32.Vec3{1.5, 1.1, .5}, 1.375, block) || supported(mgl32.Vec3{1.5, 1, .5}, .6, block) {
		t.Fatal("wrong vehicle footprint")
	}
}

func TestDriveInput(t *testing.T) {
	for _, tc := range []struct {
		id    int32
		stick string
	}{{103, "minecraft:carrot_on_a_stick"}, {134, "minecraft:warped_fungus_on_a_stick"}, {60, ""}, {91, ""}} {
		a, _ := recordingActors(t)
		a.add(42, uuid.New(), tc.id, 0, java.Position{}, 0, false)
		a.passengers(java.Passengers{Vehicle: 42, Passengers: []int32{7}})
		v := a.mount()
		if a.canDrive(v) {
			t.Fatal("missing equipment", tc)
		}
		v.state.Saddled = true
		if tc.stick != "" {
			id, _ := items.JavaID(tc.stick)
			a.inventory.player[45].stack = items.Stack{ID: id, Count: 1}
		}
		if tc.id == 60 {
			v.equipment = &entity.Equipment{}
			v.equipment[entity.Body].Stack.Count = 1
		}
		if !a.canDrive(v) {
			t.Fatal("unable to steer", tc)
		}
		v.ground = true
		a.lastInput.Forward = true
		a.drive.pitch = -45
		d, _ := a.acceleration(v, "")
		if d[2] <= 0 || ((tc.id == 60 || tc.id == 91) && d[1] <= 0) {
			t.Fatal(tc, d)
		}
	}
}

func TestMountClip(t *testing.T) {
	a, _ := recordingActors(t)
	a.add(42, uuid.New(), 60, 0, java.Position{}, 0, false)
	stone, _ := world.DefaultState("minecraft:stone")
	block := func(at model.BlockPos) (uint32, bool) {
		if at.Z == 3 {
			return stone, true
		}
		return 0, true
	}
	pos, _, _ := moveMount(a.all[42], mgl32.Vec3{0, 0, 2}, block, true, nil)
	if pos[2] != 1 {
		t.Fatal("four-block-wide ghast crossed wall", pos)
	}
}

func TestLeaveVehicleNotBlockedBySwings(t *testing.T) {
	a, _ := recordingActors(t)
	a.java = new(java.Client)
	a.installCombat()
	a.installVehicles()
	a.add(42, uuid.New(), 92, 0, java.Position{}, 0, false)
	a.passengers(java.Passengers{Vehicle: 42, Passengers: []int32{7}})
	// Drain Animate swings and uses completely.
	for range 30 {
		a.dispatch(&packet.Animate{EntityRuntimeID: self, ActionType: packet.AnimateActionSwingArm})
	}
	for a.uses.Allow() {
	}
	a.dispatch(&packet.Interact{ActionType: packet.InteractActionLeaveVehicle, TargetEntityRuntimeID: a.mount().Runtime})
	if a.releaseSneak != 2 || a.remountTicks == 0 {
		t.Fatalf("LeaveVehicle blocked by swings/uses: releaseSneak=%d remount=%d", a.releaseSneak, a.remountTicks)
	}
	// A duplicate LeaveVehicle while releaseSneak is already active must not consume extra dismount tokens.
	before := a.dismounts.Tokens()
	a.dispatch(&packet.Interact{ActionType: packet.InteractActionLeaveVehicle, TargetEntityRuntimeID: a.mount().Runtime})
	if a.dismounts.Tokens() < before {
		t.Fatal("duplicate LeaveVehicle consumed dismount budget")
	}
	// Java answers before the key is released. The release must still follow.
	a.passengers(java.Passengers{Vehicle: 42})
	if a.riding || a.releaseSneak == 0 {
		t.Fatalf("riding=%t releaseSneak=%d", a.riding, a.releaseSneak)
	}
}

func TestVehicleBurstDismountTeleportAndJump(t *testing.T) {
	a, sent := recordingActors(t)
	a.java = new(java.Client)
	a.installVehicles()
	a.add(42, uuid.New(), 92, 0, java.Position{}, 0, false)
	a.passengers(java.Passengers{Vehicle: 42, Passengers: []int32{7}})
	// Dismount sets leavingVehicle so burst movement inputs keep Sneak true until releaseSneak expires.
	a.dispatch(&packet.Interact{ActionType: packet.InteractActionLeaveVehicle, TargetEntityRuntimeID: a.mount().Runtime})
	if !a.leavingVehicle {
		t.Fatal("leavingVehicle not set")
	}
	a.flush()
	if !a.leavingVehicle {
		t.Fatal("leavingVehicle cleared after 1 tick")
	}
	a.flush()
	if a.leavingVehicle {
		t.Fatal("leavingVehicle still set after 2 ticks")
	}

	// Out-of-range vehicle packets after VehicleMove must not spam teleport MoveActorDelta.
	*sent = nil
	a.dispatch(java.VehicleMove{Pos: model.Vec3{X: 0, Y: 0, Z: 0}})
	a.flush()
	far := &packet.PlayerAuthInput{
		Position:               mgl32.Vec3{20, 0, 0},
		ClientPredictedVehicle: p.Option(a.mount().Unique),
		VehicleRotation:        p.Option(mgl32.Vec2{0, 0}),
		InputData:              p.NewInputFlags(packet.InputFlagCount),
	}
	*sent = nil
	for range 10 {
		a.steer(blockInput{p: far})
		a.flush()
	}
	if len(*sent) != 0 {
		t.Fatalf("spammed vehicle teleport during 1s cooldown: %d packets", len(*sent))
	}

	// Horse jump StopRidingJump waits for vehicleTick instead of firing in the same burst tick.
	a.dismount(a.local)
	var horseID int32
	for id := range entity.TypeCount {
		if typ, ok := entity.Lookup(id); ok && typ.Java == "minecraft:horse" {
			horseID = id
			break
		}
	}
	a.add(43, uuid.New(), horseID, 0, java.Position{}, 0, false)
	a.passengers(java.Passengers{Vehicle: 43, Passengers: []int32{7}})
	empty := &packet.PlayerAuthInput{InputData: p.NewInputFlags(packet.InputFlagCount)}
	a.steer(blockInput{p: empty, input: java.PlayerInput{Jump: true}})
	a.steer(blockInput{p: empty, input: java.PlayerInput{Jump: false}})
	if a.jumpTicks != -1 {
		t.Fatalf("expected jumpTicks=-1 after jump release, got %d", a.jumpTicks)
	}
	// Another burst packet on the same server tick must NOT clear jumpTicks early.
	a.steer(blockInput{p: empty, input: java.PlayerInput{Jump: false}})
	if a.jumpTicks != -1 {
		t.Fatalf("StopRidingJump fired in same burst tick: jumpTicks=%d", a.jumpTicks)
	}
	a.vehicleTick()
	if a.jumpTicks != 0 {
		t.Fatalf("StopRidingJump did not fire on vehicleTick: jumpTicks=%d", a.jumpTicks)
	}
}

func TestSteeredMountIgnoresEchoes(t *testing.T) {
	a, sent := recordingActors(t)
	a.add(42, uuid.New(), 60, 0, java.Position{}, 0, false)
	a.passengers(java.Passengers{Vehicle: 42, Passengers: []int32{7}})
	v := a.mount()
	v.equipment = &entity.Equipment{}
	v.equipment[entity.Body].Stack.Count = 1
	a.flush()
	v.motion.Position = mgl32.Vec3{0, 0, 5}
	echo := java.EntityMove{EntityID: 42, Position: java.Position{Pos: model.Vec3{Z: 4}}, Teleport: true}
	a.move(echo)
	if v.motion.Position[2] != 5 || v.teleport {
		t.Fatal("an old position pulled the mount back")
	}
	echo.Forced = true
	a.move(echo)
	if v.motion.Position[2] != 4 || !v.teleport {
		t.Fatal("ignored a teleport")
	}
	*sent = nil
	a.flush()
	for _, pk := range *sent {
		if m, ok := pk.(*packet.MoveActorDelta); ok && m.Ticks != 8 {
			t.Fatal("a pause in the connection would show", m.Ticks)
		}
	}
	// Without a harness Java flies it.
	v.equipment = nil
	a.move(java.EntityMove{EntityID: 42, Position: java.Position{Pos: model.Vec3{Z: 7}}})
	if v.motion.Position[2] != 7 {
		t.Fatal("ignored a mount that flies by itself")
	}
}
