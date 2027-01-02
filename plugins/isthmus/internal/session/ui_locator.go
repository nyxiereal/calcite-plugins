package session

import (
	"math"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type borderQuery struct {
	now    time.Time
	bounds *collision.Border
}

func (s *session) insideBorderPoint(x, z float64) bool {
	q := borderQuery{now: time.Now()}
	s.dispatch(&q)
	b := q.bounds
	return b == nil || x > b.MinX && x < b.MaxX && z > b.MinZ && z < b.MaxZ
}

func (s *session) insideBorder(pos model.BlockPos) bool {
	return s.insideBorderPoint(float64(pos.X)+.5, float64(pos.Z)+.5)
}

func init() {
	register(func(s *session) {
		shown := make(map[uuid.UUID]bool)
		changes := make(map[uuid.UUID]p.Waypoint)
		edge := borderView{session: s, warning: 5}
		on(s, edge.update)
		on(s, func(tick) { edge.refresh() })
		on(s, func(worldReset) { edge.show(nil, false); edge = borderView{session: s, warning: 5} })
		on(s, func(e java.Waypoint) {
			id := e.UUID
			if id == uuid.Nil && e.Name != "" {
				id = uuid.NewSHA1(uuid.NameSpaceOID, []byte(e.Name))
			}
			if id == uuid.Nil || id == s.bed.Identity.UUID {
				return
			}
			if _, known := changes[id]; !known && !shown[id] && len(shown)+len(changes) >= 128 {
				return
			}
			if e.Action == 1 || e.Kind == 0 {
				if shown[id] {
					changes[id] = p.Waypoint{}
				} else {
					delete(changes, id)
				}
				return
			}
			if e.Action != 0 && e.Action != 2 {
				return
			}
			changes[id] = locator(e, s.pos.Pos, s.terrain.dimension)
		})
		on(s, func(worldReset) {
			pk := &packet.LocatorBar{}
			for id := range shown {
				pk.Waypoints = append(pk.Waypoints, p.LocatorBarWaypoint{GroupHandle: id, Action: p.WaypointActionRemove})
			}
			if len(pk.Waypoints) > 0 {
				s.send(pk)
			}
			clear(shown)
			clear(changes)
		})
		on(s, func(tick) {
			if len(changes) > 0 && !s.backlogged() {
				pk := &packet.LocatorBar{}
				for id, w := range changes {
					action := byte(p.WaypointActionAdd)
					if w.UpdateFlag == 0 {
						action = p.WaypointActionRemove
						delete(shown, id)
					} else if shown[id] {
						action = p.WaypointActionUpdate
					} else {
						shown[id] = true
					}
					pk.Waypoints = append(pk.Waypoints, p.LocatorBarWaypoint{GroupHandle: id, Action: action, Waypoint: w})
				}
				clear(changes)
				s.send(pk)
			}

		})
	})
}

func locator(e java.Waypoint, player model.Vec3, dimension int32) p.Waypoint {
	pos := mgl32.Vec3{float32(e.Pos.X) + .5, float32(e.Pos.Y) + .5, float32(e.Pos.Z) + .5}
	switch e.Kind {
	case 2:
		pos = mgl32.Vec3{float32(e.Pos.X)*16 + 8, float32(player.Y), float32(e.Pos.Z)*16 + 8}
	case 3:
		// A distant waypoint only discloses a bearing.
		sin, cos := math.Sincos(float64(e.Angle))
		pos = mgl32.Vec3{float32(player.X - 2048*sin), float32(player.Y), float32(player.Z + 2048*cos)}
	}
	rgb := int32(0xffffff)
	if e.Color != nil {
		rgb = int32(*e.Color & 0xffffff)
	}
	return p.Waypoint{
		UpdateFlag: p.WaypointUpdateFlagPosition | p.WaypointUpdateFlagVisible | p.WaypointUpdateFlagColour | p.WaypointUpdateFlagTextureID | p.WaypointUpdateFlagClientPositionAuthority,
		Visible:    p.Option(true), WorldPosition: p.Option(p.WaypointWorldPosition{Position: pos, DimensionID: dimension}), Colour: p.Option(rgb), ClientPositionAuthority: p.Option(false),
		TexturePath: p.Option("textures/ui/locator_bar_dot_0"), IconSize: p.Option(mgl32.Vec2{8, 8}),
	}
}

func borderPoints(pos model.Vec3, b *collision.Border) []mgl32.Vec3 {
	var points []mgl32.Vec3
	for _, x := range [...]float64{b.MinX, b.MaxX} {
		if math.Abs(x-pos.X) <= 6 {
			for i := -3; i <= 3; i++ {
				if z := pos.Z + float64(i); z >= b.MinZ && z <= b.MaxZ {
					points = append(points, mgl32.Vec3{float32(x), float32(pos.Y), float32(z)})
				}
			}
		}
	}
	for _, z := range [...]float64{b.MinZ, b.MaxZ} {
		if math.Abs(z-pos.Z) <= 6 {
			for i := -3; i <= 3; i++ {
				if x := pos.X + float64(i); x >= b.MinX && x <= b.MaxX {
					points = append(points, mgl32.Vec3{float32(x), float32(pos.Y), float32(z)})
				}
			}
		}
	}
	return points
}
