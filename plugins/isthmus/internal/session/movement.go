package session

import (
	"math"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func vector(v model.Vec3) mgl32.Vec3 { return mgl32.Vec3{float32(v.X), float32(v.Y), float32(v.Z)} }

// Bedrock uses a fixed network origin even while sneaking and swimming.
func eyes(v model.Vec3) mgl32.Vec3 { p := vector(v); p[1] += 1.62; return p }

type movement struct {
	border                 java.Border
	borderStart            time.Time
	flying, crawl, gliding bool
	fall                   float64
	*session
	input                  java.PlayerInput
	teleport, swim, mayFly bool
	respawnPending         bool
	inputMode              uint32
	lastTick               uint64
	rejected               int
	lift                   float64
	insideScaffold         bool
}

func init() {
	register(func(s *session) {
		m := &movement{session: s}
		on(s, func(r rawInput) { m.accept(r.packet) })
		on(s, func(q *borderQuery) { q.bounds = m.bounds(q.now) })
		on(s, m.updateBorder)
		on(s, func(a java.Abilities) { m.mayFly, m.flying = a.MayFly, a.Flying })
		on(s, func(e java.EntityFlags) {
			if e.EntityID == s.joined.EntityID {
				m.gliding = e.Flags&128 != 0 || e.Pose == 1
			}
		})
		on(s, m.usedBlock)
		on(s, m.correctPosition)
		on(s, m.pushed)
		on(s, func(v java.Velocity) {
			if v.EntityID == s.joined.EntityID {
				s.send(&packet.SetActorMotion{EntityRuntimeID: self, Velocity: vector(v.Velocity)})
			}
		})
		on(s, func(r worldReset) {
			*m = movement{session: s, respawnPending: r.RespawnInPlace}
			s.playerState.scaffold = 0
		})
	})
}

func movePlayer(id uint64, p java.Position, head float32, teleport, ground bool) *packet.MovePlayer {
	pk := &packet.MovePlayer{EntityRuntimeID: id, Position: eyes(p.Pos), Pitch: p.Rotation.Pitch, Yaw: p.Rotation.Yaw, HeadYaw: head, OnGround: ground}
	if teleport {
		pk.Mode = packet.MoveModeTeleport
		pk.TeleportData = protocol.Option(protocol.TeleportData{})
	}
	return pk
}

func (m *movement) position(p *packet.PlayerAuthInput) (java.Position, bool) {
	if m.local != nil {
		if _, sleeping := m.local.state.BedPosition(); sleeping {
			return java.Position{}, false
		}
	}
	if m.dead || p.Tick != 0 && p.Tick <= m.lastTick || p.InputMode >= packet.InputModeCount {
		return java.Position{}, false
	}
	v := model.Vec3{X: float64(p.Position[0]), Y: float64(p.Position[1] - 1.62), Z: float64(p.Position[2])}
	if !(math.Abs(v.X) <= 3.2e7 && math.Abs(v.Y) <= 2e7 && math.Abs(v.Z) <= 3.2e7 && math.Abs(float64(p.Pitch)) <= 90 && math.Abs(float64(p.Yaw)) <= 1e9) {
		return java.Position{}, false
	}
	f := p.InputData.Load
	if m.teleport && !m.riding {
		d := p.Position.Sub(eyes(m.destination().Pos))
		if !f(packet.InputFlagHandledTeleport) && (math.Abs(float64(d[0])) >= .1 || math.Abs(float64(d[1])) >= .1 || math.Abs(float64(d[2])) >= .1) {
			m.rejected++
			if m.rejected >= 20 {
				m.sendTeleport()
			}
			return java.Position{}, false
		}
		if m.lift > 0 && math.Abs(float64(d[1])) < .1 {
			v.Y = m.pos.Pos.Y
			m.grounded = true
		}
	}
	m.teleport = false
	m.lastTick = p.Tick
	m.inputMode = p.InputMode
	return java.Position{Sequence: m.pos.Sequence, Pos: v, Rotation: model.Rotation{Pitch: p.Pitch, Yaw: p.Yaw}}, true
}

func (m *movement) sneak(p *packet.PlayerAuthInput) bool {
	f := p.InputData.Load
	if m.flying {
		return f(packet.InputFlagDescend) || f(packet.InputFlagSneakDown)
	}
	// Touch clients send PersistSneak while standing. The plain Sneaking bit can stick after closing a chest.
	if m.insideScaffold && p.InputMode == packet.InputModeTouch && f(packet.InputFlagPersistSneak) {
		return f(packet.InputFlagDescendBlock) && f(packet.InputFlagSneakCurrentRaw)
	}
	return (m.input.Sneak || f(packet.InputFlagStartSneaking)) && !f(packet.InputFlagStopSneaking)
}

func (m *movement) accept(p *packet.PlayerAuthInput) {
	target, ok := m.position(p)
	if !ok {
		return
	}
	f := p.InputData.Load
	wall := f(packet.InputFlagHorizontalCollision)
	if f(packet.InputFlagStartCrawling) {
		m.crawl = true
	}
	if f(packet.InputFlagStopCrawling) {
		m.crawl = false
	}
	if f(packet.InputFlagStartSwimming) {
		m.swim = true
	}
	if f(packet.InputFlagStopSwimming) {
		m.swim = false
	}
	feet := model.BlockPos{X: int32(math.Floor(m.pos.Pos.X)), Y: int32(math.Floor(m.pos.Pos.Y)), Z: int32(math.Floor(m.pos.Pos.Z))}
	id, _ := m.block(feet)
	standingIn := world.Info(id).Name
	m.insideScaffold = standingIn == "minecraft:scaffolding"
	m.flight(p, standingIn)
	x, z := p.MoveVector[0], p.MoveVector[1]
	input := java.PlayerInput{
		Forward: f(packet.InputFlagUp) || z > 0.01, Backward: f(packet.InputFlagDown) || z < -0.01,
		Left: f(packet.InputFlagLeft) || x > 0.01, Right: f(packet.InputFlagRight) || x < -0.01,
		Sneak:  m.sneak(p),
		Sprint: (m.swim || f(packet.InputFlagSprintDown) || f(packet.InputFlagSprinting) || f(packet.InputFlagStartSprinting)) && !f(packet.InputFlagStopSprinting),
		Jump:   f(packet.InputFlagJumpDown) || f(packet.InputFlagAutoJumpingInWater) || f(packet.InputFlagJumping) || f(packet.InputFlagStartJumping) || f(packet.InputFlagJumpCurrentRaw) || f(packet.InputFlagAscend),
	}
	if input != m.input {
		m.forward(m.java.Input(input))
		m.input = input
	}
	m.scaffolding(feet)
	m.dispatch(p)
	m.dispatch(blockInput{p, input})
	if m.err != nil {
		return
	}

	pos := &target.Pos
	if m.riding {
		target.Pos = m.pos.Pos
		pos = nil
	} else {
		resolved := m.resolve(target.Pos, climbable(standingIn))
		target.Pos, m.grounded = resolved.Pos, resolved.OnGround
		if resolved.Correct {
			m.pos = target
			m.sendTeleport()
		}
		wall = wall || resolved.Horizontal
	}
	m.forward(m.java.MoveAndEndTick(target.Sequence, pos, &target.Rotation, m.grounded, wall))
	m.pos = target
	if m.gliding && f(packet.InputFlagStartGliding) && !f(packet.InputFlagStopGliding) {
		m.forward(m.java.StartGliding())
	}
}

func climbable(name string) bool {
	switch name {
	case "minecraft:ladder", "minecraft:vine", "minecraft:scaffolding", "minecraft:twisting_vines", "minecraft:twisting_vines_plant", "minecraft:weeping_vines", "minecraft:weeping_vines_plant", "minecraft:cave_vines", "minecraft:cave_vines_plant":
		return true
	}
	return false
}

func (m *movement) resolve(reported model.Vec3, climb bool) collision.Result {
	var dynamic dynamicCollisions
	m.dispatch(&dynamic)
	last := m.pos.Pos
	in := collision.Input{
		Border: m.bounds(time.Now()), Ground: m.grounded, Fly: m.flying, NoClip: m.joined.GameMode == 3,
		Sneak: m.input.Sneak, Jump: m.input.Jump, Climb: climb, Crawl: m.crawl, Swim: m.swim, Glide: m.gliding,
		Dynamic: dynamic.boxes, FallDistance: m.fall,
		LeatherBoots: items.JavaName(m.inventory.player[8].stack.ID) == "minecraft:leather_boots",
	}
	r := collision.Resolve(last, reported, in, m.block)
	if r.OnGround || climb || in.Fly || in.Swim || in.Glide {
		m.fall = 0
	} else if r.Pos.Y < last.Y {
		m.fall += last.Y - r.Pos.Y
	}
	return r
}

func (m *movement) updateBorder(e java.Border) {
	switch e.Action {
	case "initialize":
		m.border = e
	case "center":
		m.border.X, m.border.Z = e.X, e.Z
		return
	case "size", "lerp":
		m.border.OldSize, m.border.Size, m.border.Millis = e.OldSize, e.Size, e.Millis
	default:
		return
	}
	m.borderStart = time.Now()
}

func (m *movement) bounds(now time.Time) *collision.Border {
	b := m.border
	if b.Size <= 0 {
		return nil
	}
	size := b.Size
	if elapsed := now.Sub(m.borderStart).Milliseconds(); elapsed < b.Millis && b.Millis > 0 {
		size = b.OldSize + (size-b.OldSize)*float64(elapsed)/float64(b.Millis)
	}
	half := size / 2
	return &collision.Border{MinX: b.X - half, MinZ: b.Z - half, MaxX: b.X + half, MaxZ: b.Z + half}
}
