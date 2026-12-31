package session

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestSeatLockAndRemount(t *testing.T) {
	a, sent := recordingActors()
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
