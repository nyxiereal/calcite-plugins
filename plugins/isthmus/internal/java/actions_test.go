package java

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func checkWrites(t *testing.T, out *capture, want ...packet) {
	t.Helper()
	stream := bufio.NewReader(&out.data)
	for _, p := range want {
		got, err := readFrame(stream, -1)
		requireOK(t, err)
		if !bytes.Equal(got, p) {
			t.Fatalf("got %x, want %x", got, p)
		}
	}
	if stream.Buffered() != 0 || out.data.Len() != 0 {
		t.Fatal("unexpected extra packet")
	}
}
func TestActions(t *testing.T) {
	c, out := testSession()
	pos := model.BlockPos{X: -1, Y: -1, Z: -1}
	requireOK(t, c.Dig(StopDestroy, pos, 2, 128))
	requireOK(t, c.UseItem(1, 2, model.Rotation{}))
	requireOK(t, c.UseItemOn(0, 3, BlockHit{Inside: true}))
	requireOK(t, c.Attack(8))
	requireOK(t, c.Interact(8, 1, model.Vec3{}, true))
	requireOK(t, c.Swing())
	requireOK(t, c.PickBlock(pos, true))
	requireOK(t, c.PickEntity(8, false))
	requireOK(t, c.MoveVehicle(model.Vec3{}, model.Rotation{}, true))
	requireOK(t, c.Paddle(true, false))
	requireOK(t, c.Spectate(uuid.Nil))
	requireOK(t, c.SpectatorAction(-1))
	checkWrites(t, out, packet{41, 3, 255, 255, 255, 255, 255, 255, 255, 255, 2, 128, 1}, packet{67, 1, 2, 0, 0, 0, 0, 0, 0, 0, 0}, append(append(packet{66}, make(packet, 22)...), 1, 0, 3),
		packet{1, 8}, packet{26, 8, 1, 0, 1}, packet{46}, packet{36, 255, 255, 255, 255, 255, 255, 255, 255, 1}, packet{37, 8, 0}, append(append(packet{34}, make(packet, 32)...), 1), packet{35, 1, 0}, append(packet{64}, make(packet, 16)...), packet{63, 0})
	var p packet
	v := model.Vec3{X: -8, Y: 8}
	if !p.motion(v) {
		t.Fatal(v)
	}
	r := reader{b: p}
	if r.motion() != v || r.done() != nil {
		t.Fatal("motion did not round-trip")
	}
}

func TestRiding(t *testing.T) {
	c, out := testSession()
	requireOK(t, c.StartRidingJump(80))
	requireOK(t, c.StopRidingJump())
	requireOK(t, c.OpenVehicleInventory())
	checkWrites(t, out, packet{42, 0, 3, 80}, packet{42, 0, 4, 0}, packet{42, 0, 5, 0})
}

func TestChangeGameMode(t *testing.T) {
	s, out := testSession()
	for mode := range int32(4) {
		requireOK(t, s.ChangeGameMode(mode))
		checkWrites(t, out, packet{5, byte(mode)})
	}
	if s.ChangeGameMode(-1) == nil || s.ChangeGameMode(4) == nil {
		t.Fatal("invalid game mode")
	}
	checkWrites(t, out)
}
