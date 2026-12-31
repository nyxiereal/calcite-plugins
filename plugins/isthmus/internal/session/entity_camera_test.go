package session

import (
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestSpectatorFollow(t *testing.T) {
	a, sent := recordingActors(t)
	a.installCamera()
	a.add(42, uuid.New(), 103, 0, java.Position{Pos: model.Vec3{Z: 1}}, 0, false)
	a.dispatch(java.Camera{EntityID: 42})
	for i, z := range []float32{1, -3, 5, 1} {
		if i > 0 {
			flags := p.NewInputFlags(packet.InputFlagCount)
			flags.Set(packet.InputFlagJumpPressedRaw)
			a.dispatch(blockInput{p: &packet.PlayerAuthInput{InputData: flags}})
		}
		a.flush()
		e := (*sent)[len(*sent)-1].(*packet.CameraInstruction)
		set, ok := e.Set.Value()
		pos, _ := set.Position.Value()
		if !ok || pos[2] != z || pos[1] <= 0 {
			t.Fatal(i, pos)
		}
	}
	a.remove(a.all[42], true)
	if a.camera.target != nil {
		t.Fatal("stale camera")
	}
	a.flush()
	for _, pk := range *sent {
		if e, ok := pk.(*packet.CameraInstruction); ok {
			if clear, _ := e.Clear.Value(); clear {
				return
			}
		}
	}
	t.Fatal("missing camera reset")
}
