package java

import (
	"reflect"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func expectPacket(t *testing.T, s *session, id int32, data packet, want Event) {
	t.Helper()
	err := s.handle(id, &reader{b: data})
	if err != nil {
		t.Fatalf("packet %d: %v", id, err)
	}
	select {
	case got := <-s.events:
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("packet %d: got %#v want %#v", id, got, want)
		}
	default:
		t.Fatalf("packet %d produced no event", id)
	}
}

func TestTracking(t *testing.T) {
	s, _ := testSession()
	check := func(id int32, data packet, want Event) { t.Helper(); expectPacket(t, s, id, data, want) }
	spawn := make(packet, 18+24+5)
	spawn[0] = 1
	spawn[17] = 10
	check(1, spawn, EntitySpawn{EntityID: 1, Type: 10})
	check(102, packet{1, 0, 0, 1, 255}, EntityMetadata{1, []byte{0, 0, 1, 255}})
	move := EntityMove{EntityID: 1, OnGround: true}
	move.Pos.X = 1
	check(55, packet{1, 1, 16, 0, 0, 0, 0, 0}, move)
	move.Pos.Z = 1
	move.Rotation.Yaw = 90
	check(56, packet{1, 3, 1, 1, 0, 0, 0, 0, 16, 0, 64, 0}, move)
	move.Rotation.Pitch = 45
	check(58, packet{1, 1, 64, 32}, move)
	move.HeadYaw = 45
	check(86, packet{1, 32}, move)
	check(36, append(packet{1}, make(packet, 38)...), EntityMove{EntityID: 1, Teleport: true})
	check(129, append(packet{1}, make(packet, 61)...), EntityMove{EntityID: 1, Teleport: true, Forced: true})
	check(105, packet{1, 128, 0, 1, 1, 1, 0, 0}, Equipment{1, []EquipmentSlot{{0, items.Stack{}}, {1, items.Stack{ID: 1, Count: 1}}}})
	check(135, packet{1, 1, 2, 63, 240, 0, 0, 0, 0, 0, 0, 1, 1, 'x', 0, 0, 0, 0, 0, 0, 0, 0, 1}, Attributes{1, []Attribute{{2, 1, []Modifier{{"x", 0, 1}}}}})
	check(136, packet{1, 2, 3, 4, 5}, MobEffect{1, 2, 3, 4, 5, false})
	check(80, packet{1, 2}, MobEffect{EntityID: 1, Effect: 2, Remove: true})
	check(110, packet{1, 2, 3, 4}, Passengers{1, []int32{3, 4}})
	check(103, packet{0, 0, 0, 1, 0, 0, 0, 2}, Leash{1, 2})
	check(3, packet{1, 2}, Animation{1, 2})
	check(124, packet{1, 2, 3, 4}, SwingAnimation{1, 2, 3, 4})
	check(35, packet{0, 0, 0, 1, 2}, EntityEvent{1, 2})
	check(26, append(packet{1, 2, 3, 0, 1}, make(packet, 24)...), Damage{1, 2, 2, -1, &model.Vec3{}})
	check(44, packet{1, 63, 128, 0, 0}, Hurt{1, 1})
	check(128, packet{1, 2, 3}, Pickup{1, 2, 3})
	check(139, packet{1, 63, 240, 0, 0, 0, 0, 0, 0}, ProjectilePower{1, 1})
	check(59, make(packet, 32), VehicleMove{})
	check(57, append(packet{1, 1}, make(packet, 54)...), MinecartMove{1, []MinecartStep{{}}})
	check(79, packet{1, 1}, EntityRemove{1})
}
