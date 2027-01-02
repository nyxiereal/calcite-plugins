package entity

import (
	"github.com/go-gl/mathgl/mgl32"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"strings"
)

const buoyancy = `{"apply_gravity":true,"base_buoyancy":1.0,"big_wave_probability":0.02999999932944775,"big_wave_speed":10.0,"drag_down_on_buoyancy_removed":0.0,"liquid_blocks":["minecraft:water","minecraft:flowing_water"],"simulate_waves":false}`

func (t Type) PowerMount() bool {
	switch t.name() {
	case "horse", "skeleton_horse", "zombie_horse", "donkey", "mule", "llama", "trader_llama", "camel", "camel_husk", "nautilus", "zombie_nautilus":
		return true
	}
	return false
}

func (s *State) LockJump() bool {
	// Touch players need jump to leave a minecart.
	return !strings.HasSuffix(s.Type.Java, "minecart") && !(s.Saddled && s.Type.PowerMount())
}

func (s *State) mountMetadata(m p.EntityMetadata) {
	if s.Type.PowerMount() {
		flag(m, p.EntityDataFlagKeyboardControlled, true)
		flag(m, p.EntityDataFlagPowerJump, s.Saddled)
		size := int32(2)
		tamed := s.integer("FLAGS")&2 != 0
		switch s.Type.name() {
		case "mule", "donkey", "llama", "trader_llama":
			size = 16
		case "nautilus", "zombie_nautilus":
			tamed = s.integer("FLAGS")&4 != 0
		case "camel", "camel_husk":
			tamed = true
		}
		m[p.EntityDataKeyContainerSize] = size
		m[p.EntityDataKeyContainerType] = bit(tamed) * byte(p.ContainerTypeHorse)
	}
	if s.Type.BoatVariant >= 0 {
		flag(m, p.EntityDataFlagCollidable, true)
		m[p.EntityDataKeyBuoyancyData] = buoyancy
		m[p.EntityDataKeyRowTimeLeft] = s.row[0]
		m[p.EntityDataKeyRowTimeRight] = s.row[1]
	}
	if s.Type.Java == "minecraft:happy_ghast" {
		flag(m, p.EntityDataFlagCollidable, !s.Baby())
	}
	if s.Seat != nil || s.Type.Java == "minecraft:player" || s.wasRider {
		lock := s.Seat != nil && s.BoatSeat
		m[p.EntityDataKeySeatLockPassengerRotation] = bit(lock)
		m[p.EntityDataKeySeatLockPassengerRotationDegrees] = float32(bit(lock)) * 90
		m[p.EntityDataKeySeatRotationOffset] = bit(lock)
		m[p.EntityDataKeySeatRotationOffsetDegrees] = float32(bit(lock)) * -90
		if s.LocalPlayer {
			radius := float32(4)
			if s.GhastSeat {
				radius = 8
				m[p.EntityDataKeySeatLockPassengerRotationDegrees] = float32(181)
			}
			m[p.EntityDataKeySeatThirdPersonCameraRadius] = radius
			m[p.EntityDataKeySeatCameraRelaxDistanceSmoothing] = radius * .75
			m[p.EntityDataKeyControllingSeatIndex] = byte(0)
		}
	}
}

func (s *State) SetSeat(offset *mgl32.Vec3, boat, ghast bool) {
	s.wasRider = true
	s.Seat = offset
	s.BoatSeat = boat
	s.GhastSeat = ghast
}

// Row advances remote paddles every other tick. The local driver animates its own.
func (s *State) Row() bool {
	changed := false
	for i, key := range [...]string{"PADDLE_LEFT", "PADDLE_RIGHT"} {
		if s.boolean(key) {
			s.row[i] += .04
			changed = true
		} else if s.row[i] != 0 {
			s.row[i] = 0
			changed = true
		}
	}
	return changed
}

func (s *State) RowTimes() (float32, float32) { return s.row[0], s.row[1] }

func (s *State) BoostTime() int32 { return min(1200, max(0, s.integer("BOOST_TIME"))) }
func (s *State) Cold() bool       { return s.boolean("SUFFOCATING") }
