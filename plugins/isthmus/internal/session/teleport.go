package session

import (
	"math"
	"strings"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (m *movement) usedBlock(e blockUsed) {
	m.pendingBed = nil
	name := world.Info(e.state).Name
	if !strings.HasSuffix(name, "_bed") {
		return
	}
	head := e.hit.Pos
	if world.Property(e.state, "part") == "foot" {
		switch world.Property(e.state, "facing") {
		case "north":
			head.Z--
		case "south":
			head.Z++
		case "west":
			head.X--
		case "east":
			head.X++
		}
	}
	y := .6875
	if name == "minecraft:straw_bed" {
		y = .375
	}
	m.pendingBed = &model.Vec3{X: float64(head.X) + .5, Y: float64(head.Y) + y, Z: float64(head.Z) + .5}
}

func (m *movement) correctPosition(p java.Position) {
	bed := m.pendingBed
	m.pendingBed = nil
	m.lastAuth = authSnap{}
	m.setTeleport(false)
	// finishSpawn sends this position in respawn mode when the ground is available.
	if m.respawnPending || m.terrain.respawnInPlace {
		m.respawnPending = false
		m.setTeleport(true)
		return
	}
	// Java has already acknowledged the teleport. Forwarding it wakes or dismounts Bedrock.
	if m.terrain.holdDeath || m.riding || bed != nil && p.Pos == *bed && p.Velocity == (model.Vec3{}) {
		return
	}
	m.grounded = false
	m.fall = 0
	if m.spawned {
		m.sendTeleport()
	} else {
		m.sendVelocity()
	}
}

func (m *movement) sendVelocity() {
	if v := m.pos.Velocity; v != (model.Vec3{}) {
		m.send(&packet.SetActorMotion{EntityRuntimeID: self, Velocity: vector(v)})
	}
}

func (m *movement) destination() java.Position {
	p := m.pos
	p.Pos.Y += m.lift
	return p
}

func (m *movement) sendTeleport() {
	m.setTeleport(true)
	m.teleportAt = time.Now()
	m.rejected = 0
	m.lateAcks = 0
	m.lastAuth = authSnap{}
	m.lift = m.teleportLift(m.pos.Pos)
	m.send(movePlayer(self, m.destination(), m.pos.Rotation.Yaw, true, m.grounded))
	m.sendVelocity()
}

// Bedrock's chest and egg hitboxes extend above the Java surface.
func (s *session) teleportLift(v model.Vec3) float64 {
	var lift float64
	if !(math.Abs(v.X) <= 3.2e7 && math.Abs(v.Z) <= 3.2e7) {
		return 0
	}
	for x := math.Floor(v.X - .3); x <= math.Floor(v.X+.3); x++ {
		for z := math.Floor(v.Z - .3); z <= math.Floor(v.Z+.3); z++ {
			y := math.Floor(v.Y)
			pos := model.BlockPos{X: int32(x), Y: int32(y), Z: int32(z)}
			id, _ := s.block(pos)
			var extra float64
			switch world.Info(id).Name {
			case "minecraft:chest", "minecraft:trapped_chest", "minecraft:ender_chest":
				extra = .075
			case "minecraft:turtle_egg":
				extra = .0125
			default:
				continue
			}
			for _, b := range world.CollisionBoxes(id, pos) {
				if v.X+.3 <= x+b[0] || v.X-.3 >= x+b[3] || v.Z+.3 <= z+b[2] || v.Z-.3 >= z+b[5] {
					continue
				}
				top := y + b[4]
				if v.Y >= top-.05 {
					lift = max(lift, top+extra-v.Y)
				}
			}
		}
	}
	return lift
}
