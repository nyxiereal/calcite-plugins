package session

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type dimensionReady struct{}

// Bedrock forgets attributes and hitbox size when it finishes respawning.
type playerState struct {
	flags, flagsTwo, scaffold int64
	attrs                     map[string]protocol.Attribute
	attributes                []java.Attribute
	width, height             float32
	dimension, respawn        bool
	loading, acknowledged     bool
	rotation                  model.Rotation
	firstScreen               uint32
}

func (c *playerState) remember(pk packet.Packet) {
	switch v := pk.(type) {
	case *packet.UpdateAttributes:
		if v.EntityRuntimeID != self {
			return
		}
		if c.attrs == nil {
			c.attrs = make(map[string]protocol.Attribute)
		}
		for _, a := range v.Attributes {
			c.attrs[a.Name] = a
		}
	case *packet.SetActorData:
		if v.EntityRuntimeID != self {
			return
		}
		if bits, ok := v.EntityMetadata[protocol.EntityDataKeyFlags].(int64); ok {
			c.flags = bits
		}
		if bits, ok := v.EntityMetadata[protocol.EntityDataKeyFlagsTwo].(int64); ok {
			c.flagsTwo = bits
			v.EntityMetadata[protocol.EntityDataKeyFlagsTwo] = bits | c.scaffold
		}
		if w, ok := v.EntityMetadata[protocol.EntityDataKeyWidth].(float32); ok {
			c.width = w
		}
		if h, ok := v.EntityMetadata[protocol.EntityDataKeyHeight].(float32); ok {
			c.height = h
		}
	case *packet.ChangeDimension:
		if !c.dimension {
			c.firstScreen, _ = v.LoadingScreenID.Value()
		}
		c.dimension, c.loading, c.acknowledged = true, false, false
	case *packet.Respawn:
		if v.State == packet.RespawnStateReadyToSpawn {
			c.respawn = true
		}
	}
}

func init() {
	register(func(s *session) {
		on(s, func(java.Reconfiguring) { s.playerState = playerState{} })
		on(s, func(e java.Position) { s.playerState.rotation = e.Rotation })
		on(s, s.restorePlayer)
		on(s, func(pk *packet.ServerBoundLoadingScreen) {
			c := &s.playerState
			if !c.dimension {
				return
			}
			// A same-dimension reload can report the temporary screen's ID.
			if id, ok := pk.LoadingScreenID.Value(); ok && id != s.terrain.screen && id != c.firstScreen {
				return
			}
			switch pk.Type {
			case packet.LoadingScreenTypeStart:
				c.loading = true
			case packet.LoadingScreenTypeEnd:
				c.loading = false
				s.finishDimension()
			}
		})
	})
}

func (s *session) restorePlayer(p *packet.PlayerAction) {
	c := &s.playerState
	switch p.ActionType {
	case protocol.PlayerActionDimensionChangeDone:
		if !c.dimension || c.acknowledged {
			return
		}
		c.acknowledged = true
		s.send(&packet.PlayStatus{Status: packet.PlayStatusPlayerSpawn})
	case protocol.PlayerActionRespawn:
		if !c.respawn {
			return
		}
		c.respawn = false
		s.send(&packet.ActorEvent{EntityRuntimeID: self, EventType: packet.ActorEventSpawnAlive})
	default:
		return
	}
	if len(c.attrs) > 0 {
		attrs := make([]protocol.Attribute, 0, len(c.attrs))
		for _, a := range c.attrs {
			attrs = append(attrs, a)
		}
		s.send(&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: attrs})
	}
	if p.ActionType == protocol.PlayerActionDimensionChangeDone {
		s.finishDimension()
	} else {
		w, h := c.width, c.height
		if w == 0 || h == 0 {
			w, h = .6, 1.8
		}
		s.send(&packet.SetActorData{EntityRuntimeID: self, EntityMetadata: protocol.EntityMetadata{protocol.EntityDataKeyWidth: w, protocol.EntityDataKeyHeight: h}})
	}
}

// Cache only the effective values for known Java attributes. Modifiers can
// include long identifiers, and Java sends only the attributes that changed.
func (c *playerState) rememberAttribute(id int32, value float32) {
	for i, a := range c.attributes {
		if a.ID == id {
			c.attributes[i].Base = float64(value)
			return
		}
	}
	c.attributes = append(c.attributes, java.Attribute{ID: id, Base: float64(value)})
}

// Bedrock can acknowledge the dimension before closing its loading screen.
// It clears boss bars and camera rotation when that screen closes.
func (s *session) finishDimension() {
	c := &s.playerState
	if !c.dimension || !c.acknowledged || c.loading {
		return
	}
	c.dimension = false
	if s.positioned && !s.dead {
		pos := s.pos
		pos.Rotation = c.rotation
		move := movePlayer(self, pos, pos.Rotation.Yaw, !s.riding, s.grounded)
		if s.riding && s.local != nil && s.local.vehicle != nil {
			move.Mode = packet.MoveModeRotation
			move.RiddenEntityRuntimeID = s.local.vehicle.Runtime
		}
		s.send(move)
	}
	s.dispatch(dimensionReady{})
}
