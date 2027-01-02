package entity

import (
	"math"
)

func (t Type) PredictMotion() bool {
	switch t.name() {
	case "arrow", "spectral_arrow", "trident", "snowball", "egg", "ender_pearl", "splash_potion", "lingering_potion", "experience_bottle", "llama_spit", "firework_rocket", "fishing_bobber", "item", "experience_orb", "falling_block", "shulker_bullet", "fireball", "small_fireball", "dragon_fireball", "wind_charge", "breeze_wind_charge":
		return true
	}
	return false
}

func (m *Motion) FaceVelocity() {
	d := m.Velocity
	if d.LenSqr() < 1e-8 {
		return
	}
	x, y, z := float64(d[0]), float64(d[1]), float64(d[2])
	m.Yaw = float32(math.Atan2(x, z) * 180 / math.Pi)
	m.HeadYaw = m.Yaw
	m.Pitch = float32(math.Atan2(y, math.Hypot(x, z)) * 180 / math.Pi)
}

// StepMotion advances one visual tick. Java still decides hits, pickups and landings.
func (s *State) StepMotion(m *Motion, ground, water bool, friction float32) bool {
	if !m.valid() || m.Velocity.LenSqr() > 128*128 {
		return false
	}
	d := m.Velocity
	gravity, drag := float32(0), float32(.99)
	before, rotate := false, false
	switch s.Type.name() {
	case "arrow", "spectral_arrow", "trident":
		if s.boolean("IN_GROUND") || ground {
			return false
		}
		gravity = .05
		rotate = true
		if water {
			drag = .6
		}
	case "snowball", "egg", "ender_pearl":
		gravity = .03
	case "lingering_potion", "splash_potion":
		gravity = .05
	case "experience_bottle":
		gravity = .07
	case "llama_spit":
		gravity = .06
	case "shulker_bullet", "wind_charge", "breeze_wind_charge":
		drag = 1
	case "fireball", "small_fireball", "dragon_fireball":
		drag = .95
	case "firework_rocket":
		if _, attached := s.AttachedTarget(); attached {
			return false
		}
		drag = 1
		rotate = true
		if !s.boolean("SHOT_AT_ANGLE") {
			d[0] *= 1.15
			d[1] += .04
			d[2] *= 1.15
		}
	case "fishing_bobber":
		if ground || water || s.integer("HOOKED_ENTITY") != 0 {
			return false
		}
		before = true
		gravity = .03
		drag = .92
	case "item", "experience_orb", "falling_block":
		if water || ground && d[0]*d[0]+d[2]*d[2] < .00001 {
			return false
		}
		before = true
		drag = .98
		gravity = .04
		if s.Type.name() == "experience_orb" {
			gravity = .03
		}
		if ground {
			if !(friction > 0 && friction <= 1) {
				friction = .6
			}
			d[1] = 0
			gravity = 0
		}
	default:
		return false
	}
	if water && !rotate {
		drag = .8
	}
	if s.boolean("NO_GRAVITY") {
		gravity = 0
	}
	if before {
		d[1] -= gravity
	}
	next := m.Position.Add(d)
	if rotate {
		m.Velocity = d
		m.FaceVelocity()
	}
	d = d.Mul(drag)
	if !before {
		d[1] -= gravity
	} else if ground {
		d[0] *= friction
		d[2] *= friction
	}
	m.Velocity = d
	if next == m.Position {
		return false
	}
	m.Position = next
	return true
}

// A happy ghast flies slowly and turns wide, so the client can show it 0.4 s late. That hides the short pauses of a
// phone's connection, which otherwise stop it and then throw it forward.
const ghastTicks = 8

func (t Type) Interpolation(localMount bool) uint64 {
	if localMount && t.name() == "happy_ghast" {
		return ghastTicks
	}
	if localMount || t.PredictMotion() {
		return 1
	}
	if t.Mob() {
		return 3
	}
	return 2
}
