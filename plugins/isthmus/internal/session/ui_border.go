package session

import (
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type borderView struct {
	*session
	warning      float64
	resizeStart  time.Time
	resizeMillis int64
	fog          bool
	ticks        int
	walls        [4]mgl32.Vec3
	active       [4]bool
}

func (v *borderView) update(e java.Border) {
	switch e.Action {
	case "initialize", "warning_distance":
		v.warning = max(0, float64(e.WarningDistance))
	}
	switch e.Action {
	case "initialize", "size", "lerp":
		v.resizeStart, v.resizeMillis = time.Now(), e.Millis
	}
}

func (v *borderView) refresh() {
	q := borderQuery{now: time.Now()}
	v.dispatch(&q)
	v.show(q.bounds, v.resizeMillis > 0 && q.now.Sub(v.resizeStart).Milliseconds() < v.resizeMillis)
	v.ticks++
	if q.bounds != nil && v.ticks%10 == 0 && !v.backlogged() {
		for _, point := range borderPoints(v.pos.Pos, q.bounds) {
			v.send(&packet.LevelEvent{EventType: packet.LevelEventParticleLegacyEvent | packet.ParticleTypeRisingBorderDust, Position: point})
		}
	}
}

func (v *borderView) show(b *collision.Border, resizing bool) {
	pos := v.pos.Pos
	var warning bool
	var walls [4]mgl32.Vec3
	var active [4]bool
	if b != nil {
		dist := [4]float64{pos.X - b.MinX, b.MaxX - pos.X, pos.Z - b.MinZ, b.MaxZ - pos.Z}
		nearest := min(dist[0], dist[1], dist[2], dist[3])
		warning = nearest <= v.warning
		// Leave the return path clear after a teleport outside or a shrinking border.
		if nearest >= 0 && !resizing && v.joined.GameMode != 3 {
			for i, d := range dist {
				if d > 4 {
					continue
				}
				active[i] = true
				walls[i] = vector(pos)
				walls[i][1] -= 10
				axis := i & 2
				walls[i][axis] += float32((d + 5) * float64((i%2)*2-1))
			}
		}
	}
	if warning != v.fog {
		var stack []string
		if v.terrain.netherFog {
			stack = append(stack, "minecraft:fog_hell")
		}
		if warning {
			stack = append(stack, "minecraft:fog_crimson_forest")
		}
		v.send(&packet.PlayerFog{Stack: stack})
		v.fog = warning
	}
	for i, visible := range active {
		id := uint64(1<<49 + i)
		switch {
		case !visible && v.active[i]:
			v.send(&packet.RemoveActor{EntityUniqueID: int64(id)})
		case visible && !v.active[i]:
			m := p.NewEntityMetadata()
			m.SetFlag(p.EntityDataKeyFlags, p.EntityDataFlagInvisible)
			m.SetFlag(p.EntityDataKeyFlagsTwo, p.EntityDataFlagCollidable-64)
			m[p.EntityDataKeyWidth] = float32(10)
			m[p.EntityDataKeyHeight] = float32(25)
			m[p.EntityDataKeyHitBox] = map[string]any{}
			v.send(&packet.AddActor{EntityUniqueID: int64(id), EntityRuntimeID: id, EntityType: "minecraft:armor_stand", Position: walls[i], EntityMetadata: m})
		case visible && walls[i] != v.walls[i]:
			v.send(&packet.MoveActorAbsolute{EntityRuntimeID: id, Flags: packet.MoveFlagTeleport, Position: walls[i]})
		}
	}
	v.active, v.walls = active, walls
}
