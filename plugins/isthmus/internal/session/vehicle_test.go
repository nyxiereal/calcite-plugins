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
	pos, _ := moveMount(a.all[42], mgl32.Vec3{0, 0, 2}, block, true)
	if pos[2] != 1 {
		t.Fatal("four-block-wide ghast crossed wall", pos)
	}
}
