package session

import (
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

// Configuration can wait for a form before Java sends a dimension or position.
// Start Bedrock once, leaving movement and inventory disabled until real terrain.
func (s *session) waitingWorld() error {
	s.deadline = time.Now().Add(5 * time.Minute)
	if s.started {
		return nil
	}
	dim := model.Dimension{Name: "minecraft:overworld", Skybox: "overworld", MinY: -64, Height: 384}
	s.joined = java.Joined{Dimension: dim, GameMode: 3, ViewDistance: int32(s.config.ViewDistance)}
	s.pos.Pos.Y = 64
	s.enterWorld()
	if s.err != nil {
		return s.err
	}
	for x := int32(-1); x <= 1; x++ {
		for z := int32(-1); z <= 1; z++ {
			s.send(world.Empty(model.ChunkPos{X: x, Z: z}, dim))
		}
	}
	if s.err == nil {
		s.err = s.bed.Spawn()
		s.spawned = s.err == nil
	}
	return s.err
}
