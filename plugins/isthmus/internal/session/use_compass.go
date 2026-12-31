package session

import (
	"fmt"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

type lodestones struct {
	netherRoof bool
	ids        map[items.Lodestone]int32
	targets    []items.Lodestone
}

func (l *lodestones) track(t items.Lodestone) int32 {
	if id := l.ids[t]; id != 0 {
		return id
	}
	if len(l.targets) >= 4096 || len(t.Dimension) > 256 {
		return 0
	}
	if l.ids == nil {
		l.ids = make(map[items.Lodestone]int32)
	}
	l.targets = append(l.targets, t)
	id := int32(len(l.targets))
	l.ids[t] = id
	return id
}

func (l *lodestones) lookup(id int32) *packet.PositionTrackingDBServerBroadcast {
	pk := &packet.PositionTrackingDBServerBroadcast{TrackingID: id, BroadcastAction: packet.PositionTrackingDBBroadcastActionNotFound, Payload: map[string]any{}}
	if id > 0 && int(id) <= len(l.targets) {
		t := l.targets[id-1]
		pk.BroadcastAction = packet.PositionTrackingDBBroadcastActionUpdate
		pk.Payload = map[string]any{"id": fmt.Sprintf("0x%08X", id), "dim": world.DimensionID(model.Dimension{Name: t.Dimension, NetherRoof: l.netherRoof}), "version": byte(1), "status": byte(0), "pos": []int32{t.X, t.Y, t.Z}}
	}
	return pk
}

func init() {
	register(func(s *session) {
		var l lodestones
		limit := rate.NewLimiter(32, 128)
		on(s, func(e java.Joined) {
			l = lodestones{netherRoof: s.config.NetherRoofWorkaround}
			s.itemContext().TrackLodestone = l.track
		})
		on(s, func(e *packet.PositionTrackingDBClientRequest) {
			if e.RequestAction == packet.PositionTrackingDBRequestActionQuery && limit.Allow() {
				s.send(l.lookup(e.TrackingID))
			}
		})
		on(s, func(e java.Respawn) { s.joined.LastDeath = e.LastDeath })
		on(s, func(spawned) {
			m := p.EntityMetadata{p.EntityDataKeyPlayerHasDied: byte(0)}
			if d := s.joined.LastDeath; d != nil {
				dim := s.terrain.dimension
				if d.Dimension != s.joined.Dimension.Name {
					dim = (dim + 1) % 3
				}
				m[p.EntityDataKeyPlayerHasDied] = byte(1)
				m[p.EntityDataKeyPlayerLastDeathDimension] = dim
				m[p.EntityDataKeyPlayerLastDeathPosition] = bedPos(d.Pos)
			}
			s.send(&packet.SetActorData{EntityRuntimeID: self, EntityMetadata: m})
		})
	})
}
