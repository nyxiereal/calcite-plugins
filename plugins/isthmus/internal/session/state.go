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

type playerPermissions struct {
	level     byte
	abilities java.Abilities
}

func (s *session) resendAbilities() {
	data := abilities(self, s.permissions.abilities, s.joined.GameMode)
	if s.permissions.level >= 2 {
		data.PlayerPermissions = packet.PermissionLevelOperator
		data.CommandPermissions = protocol.CommandPermissionLevelGameDirectors
		data.Layers[0].Values |= protocol.AbilityOperatorCommands
	}
	s.send(&packet.UpdateAbilities{AbilityData: data})
}

func (s *session) permission(e java.EntityEvent) {
	if e.EntityID != s.joined.EntityID || e.Event < 24 || e.Event > 28 {
		return
	}
	s.permissions.level = e.Event - 24
	s.resendAbilities()
}

func (s *session) requestGameMode(p *packet.SetPlayerGameType) {
	// Bedrock applies menu changes before the server replies. Java owns the final mode.
	current := bedrockMode(s.joined.GameMode)
	s.send(&packet.SetPlayerGameType{GameType: current})
	if s.permissions.level < 2 || current == p.GameType {
		return
	}
	mode := p.GameType
	switch mode {
	case packet.GameTypeSurvival, packet.GameTypeCreative, packet.GameTypeAdventure:
	case packet.GameTypeSpectator:
		mode = 3
	case packet.GameTypeDefault:
		mode = 0
	default:
		return
	}
	s.forward(s.java.ChangeGameMode(mode))
}

type survival struct {
	*session
	respawning, resumeDeath, requested bool
	message                            string
}

func init() {
	register(func(s *session) {
		h := &survival{session: s}
		on(s, s.permission)
		on(s, s.requestGameMode)
		on(s, func(java.Reconfiguring) { s.permissions = playerPermissions{} })
		on(s, func(e java.GameMode) {
			s.joined.GameMode = e.Mode
			s.send(&packet.SetPlayerGameType{GameType: bedrockMode(e.Mode)})
		})
		on(s, func(e java.Abilities) {
			s.permissions.abilities = e
			s.resendAbilities()
		})
		on(s, func(e java.Health) {
			s.dead = e.Health <= 0
			if !s.dead {
				h.respawning, h.resumeDeath, h.message = false, false, ""
				if s.terrain.holdDeath {
					s.terrain.holdDeath = false
					s.terrain.respawnInPlace = true
				}
			} else if !s.ready && !s.terrain.respawning {
				// Calcite sends no ground until a dead player asks to respawn.
				h.resumeDeath = !s.terrain.holdDeath
				if !s.spawned {
					s.placeholderTerrain(s.terrain.dimension)
				}
				s.finishSpawn()
			}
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
		on(s, func(e java.Death) {
			if e.EntityID != s.joined.EntityID {
				return
			}
			s.dead = true
			h.message = e.Message
			h.showDeath()
		})
		on(s, func(dimensionReady) { h.restoreDeath() })
		on(s, func(pk *packet.SetLocalPlayerAsInitialised) {
			if pk.EntityRuntimeID == self {
				h.restoreDeath()
			}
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
		on(s, func(spawned) {
			h.respawning = false
			if h.requested {
				h.requested = false
				h.respawn()
			}
		})
	})
}

func (h *survival) showDeath() {
	h.send(&packet.DeathInfo{Cause: h.message}, &packet.ActorEvent{EntityRuntimeID: self, EventType: packet.ActorEventDeath}, &packet.Respawn{EntityRuntimeID: self, State: packet.RespawnStateSearchingForSpawn})
}

func (h *survival) restoreDeath() {
	if !h.resumeDeath || !h.dead || h.respawning {
		return
	}
	h.resumeDeath = false
	// Bedrock enters the death screen on a transition through zero.
	for _, hp := range []float32{1, 0} {
		h.send(&packet.UpdateAttributes{EntityRuntimeID: self, Attributes: []protocol.Attribute{healthAttribute(hp, 20, true)}})
	}
	h.showDeath()
}

func (h *survival) respawn() {
	if h.dead && !h.respawning {
		if !h.ready {
			h.requested = true
			return
		}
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
