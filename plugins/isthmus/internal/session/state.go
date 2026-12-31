package session

import (
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func bedrockMode(v int32) int32 {
	if v == 3 {
		return packet.GameTypeSpectator
	}
	return v
}

type survival struct {
	*session
	respawning bool
}

func init() {
	register(func(s *session) {
		h := &survival{session: s}
		on(s, func(e java.GameMode) {
			s.joined.GameMode = e.Mode
			s.send(&packet.SetPlayerGameType{GameType: bedrockMode(e.Mode)})
		})
		on(s, func(e java.Abilities) {
			s.send(&packet.UpdateAbilities{AbilityData: abilities(self, e, s.joined.GameMode)})
		})
		on(s, func(e java.Health) {
			maximum := float32(20)
			if s.local != nil {
				s.local.health = e.Health
				maximum = s.local.maxHealth
			}
			s.send(&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: []protocol.Attribute{
				healthAttribute(e.Health, maximum, true), attr("player.hunger", float32(e.Food), 20, 20), attr("player.saturation", e.Saturation, 20, 5),
			}})
		})
		on(s, func(e java.Experience) {
			s.send(&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: []protocol.Attribute{
				attr("player.level", float32(e.Level), 24791, 0), attr("player.experience", e.Progress, 1, 0),
			}})
		})
		var day dayClock
		on(s, func(java.Joined) { day = dayClock{} })
		on(s, func(e java.Time) { s.send(&packet.SetTime{Time: day.update(e)}) })
		on(s, func(e java.Weather) {
			rain, storm := int32(packet.LevelEventStopRaining), int32(packet.LevelEventStopThunderstorm)
			if e.Raining || e.Rain > 0 {
				rain = packet.LevelEventStartRaining
			}
			if e.Thunder > 0 {
				storm = packet.LevelEventStartThunderstorm
			}
			s.send(&packet.LevelEvent{EventType: rain, EventData: int32(e.Rain * 65535)}, &packet.LevelEvent{EventType: storm, EventData: int32(e.Thunder * 65535)})
		})
		on(s, func(e java.Death) {
			if e.EntityID != s.joined.EntityID {
				return
			}
			s.dead = true
			s.send(&packet.DeathInfo{Cause: e.Message}, &packet.ActorEvent{EntityRuntimeID: self, EventType: packet.ActorEventDeath}, &packet.Respawn{EntityRuntimeID: self, State: packet.RespawnStateSearchingForSpawn})
		})
		on(s, func(p *packet.Respawn) {
			if p.State == packet.RespawnStateClientReadyToSpawn {
				h.respawn()
			}
		})
		on(s, func(p *packet.PlayerAction) {
			if p.ActionType == protocol.PlayerActionRespawn {
				h.respawn()
			}
		})
		on(s, func(spawned) { h.respawning = false })
	})
}

func (h *survival) respawn() {
	if h.dead && !h.respawning {
		h.respawning = true
		h.forward(h.java.Respawn())
	}
}

func attr(name string, value, maximum, def float32) protocol.Attribute {
	return protocol.Attribute{AttributeValue: protocol.AttributeValue{Name: "minecraft:" + name, Value: max(0, min(maximum, value)), Max: maximum}, DefaultMax: maximum, Default: def}
}

func abilities(id int64, a java.Abilities, mode int32) protocol.AbilityData {
	flags := uint32(protocol.AbilityWalkSpeed | protocol.AbilityFlySpeed | protocol.AbilityVerticalFlySpeed)
	if mode != 3 {
		flags |= protocol.AbilityAttackPlayers | protocol.AbilityAttackMobs
	}
	if mode == 0 || mode == 1 {
		flags |= protocol.AbilityBuild | protocol.AbilityMine | protocol.AbilityDoorsAndSwitches | protocol.AbilityOpenContainers
	}
	if mode == 3 {
		flags |= protocol.AbilityNoClip
	}
	if a.Invulnerable {
		flags |= protocol.AbilityInvulnerable
	}
	if a.MayFly {
		flags |= protocol.AbilityMayFly
	}
	if a.Flying {
		flags |= protocol.AbilityFlying
	}
	if a.InstantBuild {
		flags |= protocol.AbilityInstantBuild
	}
	return protocol.AbilityData{EntityUniqueID: id, PlayerPermissions: packet.PermissionLevelMember, Layers: []protocol.AbilityLayer{{Type: protocol.AbilityLayerTypeBase, Abilities: protocol.AbilityCount - 1, Values: flags, FlySpeed: a.FlyingSpeed, WalkSpeed: a.WalkingSpeed, VerticalFlySpeed: 1}}}
}

// dayClock follows the overworld's clock. Java sends a clock only when it changes, and just the
// world's age in between.
type dayClock struct {
	age, ticks int64
	rate       float64
	known      bool
}

func (c *dayClock) update(e java.Time) int32 {
	for i, clock := range e.Clocks {
		if clock.Name == "minecraft:overworld" || clock.Name == "" && i == 0 {
			*c = dayClock{e.GameTime, clock.Ticks, float64(clock.Rate), true}
			break
		}
	}
	ticks := e.GameTime
	if c.known {
		ticks = c.ticks + int64(float64(e.GameTime-c.age)*c.rate)
	}
	return int32((ticks%24000 + 24000) % 24000)
}

func healthAttribute(health, maximum float32, player bool) protocol.Attribute {
	if player {
		maximum = 2 * float32(math.Ceil(float64(maximum)/2))
	}
	return attr("health", float32(math.Ceil(float64(health))), maximum, maximum)
}

// Attached rockets can overlap. End client prediction only when the last one leaves.
func (a *actors) boost(v *actor, active bool) {
	if active == v.boosting {
		return
	}
	v.boosting = active
	var duration int32
	if active {
		a.rockets++
		duration = 1000000
	} else {
		a.rockets--
		if a.rockets > 0 {
			return
		}
	}
	a.send(&packet.MovementEffect{EntityRuntimeID: self, Type: packet.MovementEffectTypeGlideBoost, Duration: duration, Tick: a.clientTick})
}
