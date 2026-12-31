package session

import (
	"encoding/binary"
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (m *movement) scaffolding(feet model.BlockPos) {
	var bits int64
	if m.insideScaffold {
		bits = 1<<(p.EntityDataFlagInScaffolding-64) | 1<<(p.EntityDataFlagInAscendingBlock-64) | 1<<(p.EntityDataFlagOverDescendingBlock-64)
	} else if math.Abs(m.pos.Pos.Y-float64(feet.Y)) < .003 {
		feet.Y--
		id, _ := m.block(feet)
		if world.Info(id).Name == "minecraft:scaffolding" {
			bits = 1 << (p.EntityDataFlagOverDescendingBlock - 64)
		}
	}
	if bits != 0 && m.input.Sneak {
		bits |= 1 << (p.EntityDataFlagOverScaffolding - 64)
	}
	if m.playerState.scaffold != bits {
		m.playerState.scaffold = bits
		m.resendFlags()
	}
}

// Preserve the whole flag set, including shield and climb flags set by the actor handlers.
func (m *movement) resendFlags() {
	c := &m.playerState
	low := c.flags | 1<<p.EntityDataFlagClimb
	if m.gliding {
		low |= 1 << p.EntityDataFlagGliding
	} else {
		low &^= 1 << p.EntityDataFlagGliding
	}
	m.send(&packet.SetActorData{EntityRuntimeID: self, EntityMetadata: p.EntityMetadata{
		p.EntityDataKeyFlags: low, p.EntityDataKeyFlagsTwo: c.flagsTwo | 1<<(p.EntityDataFlagHiddenWhenInvisible-64) | 1<<(p.EntityDataFlagPushTowardsClosestSpace-64),
	}})
}

func (m *movement) flight(pk *packet.PlayerAuthInput, standingIn string) {
	f := pk.InputData.Load
	if f(packet.InputFlagStartFlying) || f(packet.InputFlagStopFlying) {
		if !m.mayFly || m.joined.GameMode == 3 || m.swim && f(packet.InputFlagStartFlying) {
			m.resendAbilities()
		} else {
			m.flying = f(packet.InputFlagStartFlying) && !f(packet.InputFlagStopFlying)
			m.forward(m.java.SetFlying(m.flying))
		}
	}
	if f(packet.InputFlagStopGliding) {
		// Java can keep a player gliding after the client predicts a stop.
		m.gliding = m.gliding && m.canGlide(standingIn)
		m.resendFlags()
	} else if f(packet.InputFlagStartGliding) {
		m.gliding = m.canGlide(standingIn)
		if !m.gliding {
			m.resendFlags()
			if m.flying {
				m.resendAbilities()
			}
		} else if m.flying {
			m.flying = false
			m.forward(m.java.SetFlying(false))
		}
	}
}

func (m *movement) canGlide(standingIn string) bool {
	const levitation = 24
	if m.grounded || m.swim || m.riding || m.local != nil && m.local.effects&(1<<levitation) != 0 {
		return false
	}
	if standingIn == "minecraft:water" || climbable(standingIn) {
		return false
	}
	chest := m.inventory.player[6].stack
	if items.JavaName(chest.ID) != "minecraft:elytra" {
		return false
	}
	for _, id := range chest.Removed {
		if items.ComponentName(id) == "minecraft:glider" {
			return false
		}
	}
	var damage uint64
	maximum := uint64(432)
	for _, c := range chest.Added {
		switch items.ComponentName(c.Type) {
		case "minecraft:damage":
			damage, _ = binary.Uvarint(c.Data)
		case "minecraft:max_damage":
			maximum, _ = binary.Uvarint(c.Data)
		}
	}
	return maximum > 1 && damage < maximum-1
}
