package session

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Bedrock forgets attributes and hitbox size when it finishes respawning.
type playerState struct {
	flags, flagsTwo, scaffold int64
	attrs                     map[string]protocol.Attribute
	width, height             float32
	dimension, respawn        bool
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
		c.dimension = true
	case *packet.Respawn:
		if v.State == packet.RespawnStateReadyToSpawn {
			c.respawn = true
		}
	}
}

func init() {
	register(func(s *session) {
		on(s, func(java.Reconfiguring) { s.playerState = playerState{} })
		on(s, s.restorePlayer)
	})
}

func (s *session) restorePlayer(p *packet.PlayerAction) {
	c := &s.playerState
	switch p.ActionType {
	case protocol.PlayerActionDimensionChangeDone:
		if !c.dimension {
			return
		}
		c.dimension = false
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
	if p.ActionType == protocol.PlayerActionRespawn {
		w, h := c.width, c.height
		if w == 0 || h == 0 {
			w, h = .6, 1.8
		}
		s.send(&packet.SetActorData{EntityRuntimeID: self, EntityMetadata: protocol.EntityMetadata{protocol.EntityDataKeyWidth: w, protocol.EntityDataKeyHeight: h}})
	}
}
