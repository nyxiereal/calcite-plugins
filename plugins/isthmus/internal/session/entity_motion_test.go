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
